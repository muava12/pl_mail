// Sealing an outgoing message: the PGP/MIME or inline PGP wrap the send path
// puts on it, and the rule that decides whether the wrap happens at all.
//
// The rule is the reference's recipient policy (src/Domain/Enum/Crypto/
// RecipientPolicy.php and PgpScheme.php), applied at the moment of sending, the
// way the reference's SealGuard asks it a second time just before the wire: the
// keys and recipients it settles are the ones the message actually carries.
//
// The half that never happens: sending the plaintext. When the policy needs a
// seal and the seal cannot be made, the answer is a Refusal, and the send path
// fails the row with it. A message the policy kept in the clear goes out as it
// was assembled; that is the policy's decision, not the seal's.
package mailcrypto

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// PgpScheme is how a sealed message is wrapped, the frozen column's two values
// (contact_key.scheme, default 'pgp-mime').
type PgpScheme string

const (
	// SchemeMime is PGP/MIME (RFC 3156): the form that carries attachments and
	// HTML intact, and the default.
	SchemeMime PgpScheme = "pgp-mime"
	// SchemeInline is PGP/inline: the few clients that read only the one part.
	// It can sign; it cannot encrypt, for the reason ResolveSendPlan states.
	SchemeInline PgpScheme = "pgp-inline"
)

// The recipient policy values, the frozen column's vocabulary
// (contact_key.encrypt, contact_key.sign, both default 'auto').
const (
	PolicyAuto   = "auto"
	PolicyAlways = "always"
	PolicyNever  = "never"
)

// Policy is one recipient's: what to do about encrypting and signing mail to
// them, and how to wrap it. A recipient with no row of their own gets
// DefaultPolicy, which is the column's default.
type Policy struct {
	// Encrypt: auto, always or never.
	Encrypt string
	// Sign: auto, always or never.
	Sign string
	// Scheme: pgp-mime or pgp-inline.
	Scheme PgpScheme
}

// DefaultPolicy is what a recipient with no policy of their own gets: the
// frozen column's defaults, auto over auto in PGP/MIME. The "PGP/MIME default"
// the ticket names is this, not a second stored value.
var DefaultPolicy = Policy{Encrypt: PolicyAuto, Sign: PolicyAuto, Scheme: SchemeMime}

// SendPlan is what one message goes out as, settled.
type SendPlan struct {
	// Encrypt is whether the message is wrapped for the recipients.
	Encrypt bool
	// Sign is whether the sender's key signs it.
	Sign bool
	// Scheme is how the wrap goes, when there is one.
	Scheme PgpScheme
}

// Refusal is why a message may not be sent as it stands. The send path stores
// its Code in the message's send_failure column, so a refused send is a row an
// operator reads, not a silent plaintext.
type Refusal struct {
	// Code is the stored word: short, stable, one of the column's vocabulary.
	Code string
	// Detail is the log half: what, to which recipients, and why.
	Detail string
}

// Error answers the question a send loop asks: why not.
func (r Refusal) Error() string { return r.Code + ": " + r.Detail }

// The refusal codes, in the column's twenty characters. The word is the stage,
// not the sentence (#49).
const (
	// RefusalNoKey: the policy asked for encryption, and a recipient plMail has
	// no key for is one it cannot encrypt to.
	RefusalNoKey = "no_key"
	// RefusalLocked: the policy asked for a signature, and the sender's
	// keyring is not open in this process.
	RefusalLocked = "locked"
	// RefusalScheme: the recipient's scheme and the message's contents cannot be
	// wrapped together.
	RefusalScheme = "scheme"
	// RefusalSeal: the seal itself failed, the bytes would not come out.
	RefusalSeal = "seal_failed"
	// RefusalUsableKey: a recipient's stored key no longer serves the address
	// or cannot encrypt. The row said the key existed; the key says otherwise.
	RefusalUsableKey = "key_unusable"
)

// ResolveSendPlan settles the encrypt-and-sign question for one message from
// the policy each recipient carries and the keys that exist.
//
// The rules, in the order the reference settles them:
//
//   - "Never" keeps the message in the clear for every address: one plaintext
//     for one reader is the plaintext the others get too. A recipient on
//     never and one on always are the one contradiction the plan refuses, for
//     the always recipient must not get the clear the never recipient asked
//     for.
//   - "Always" is the refusal: a recipient on always that plMail has no key
//     for is a send that must not go out unencrypted, so the whole message is
//     refused rather than sent to the others in the clear.
//   - "Auto" follows the rule the reference's compose applies: every recipient
//     has a key, so the message goes out encrypted; one is missing, and it
//     goes out as it was written.
//
// Signing settles the same way against the sender's keyring: "always" needs
// it open, and refuses when it is not; "auto" signs when it is open and does
// not argue when it is not; "never" does not sign.
//
// The scheme is a recipient's choice of wrap. Inline can sign, it cannot
// encrypt, so a message that must be encrypted does not go inline: the wrap
// it would need is the one that carries attachments, and that is PGP/MIME.
func ResolveSendPlan(policies map[string]Policy, hasKey map[string]bool, signerAvailable bool) (SendPlan, error) {
	plan := SendPlan{Scheme: SchemeMime}
	normalised := make(map[string]Policy, len(policies))

	anyNever, anyAlways, anySignNever, anySignAlways := false, false, false, false
	anyInline := false

	for email, pol := range policies {
		normalised[email] = normalisePolicy(pol)

		switch normalisePolicy(pol).Encrypt {
		case PolicyNever:
			anyNever = true
		case PolicyAlways:
			anyAlways = true
		}

		switch normalisePolicy(pol).Sign {
		case PolicyNever:
			anySignNever = true
		case PolicyAlways:
			anySignAlways = true
		}

		if normalisePolicy(pol).Scheme == SchemeInline {
			anyInline = true
		}
	}

	// Encryption, in the order the rules above settle it.
	switch {
	case anyNever && anyAlways:
		return plan, refusal(RefusalNoKey, "one recipient must not get the clear and one must; the two cannot be met at once")
	case anyAlways:
		plan.Encrypt = true
		for email := range policies {
			if !hasKey[email] {
				return plan, refusal(RefusalNoKey, "no key for "+email+", which must not get the message in the clear")
			}
		}
	case anyNever:
		plan.Encrypt = false
	default:
		// Every recipient on auto: the message goes out encrypted when every
		// recipient has a key, and as it was written when one is missing. The
		// answer is not a refusal, because auto is the default the person kept,
		// and the clear is the default's answer to a recipient it has no key for.
		plan.Encrypt = true
		for email := range policies {
			if !hasKey[email] {
				plan.Encrypt = false
			}
		}
	}

	// Signing, the same shape against the sender's keyring.
	switch {
	case anySignNever:
		plan.Sign = false
	case anySignAlways:
		plan.Sign = true
		if !signerAvailable {
			return plan, refusal(RefusalLocked, "the policy asks for a signature and the keyring is not open")
		}
	default:
		plan.Sign = signerAvailable
	}

	// The wrap an encrypted message must wear is PGP/MIME; inline cannot carry
	// it, so the choice is a refusal, not a downgrade.
	if plan.Encrypt && anyInline {
		return plan, refusal(RefusalScheme, "inline PGP cannot carry the encryption this message must go with")
	}
	if anyInline && plan.Sign {
		plan.Scheme = SchemeInline
	}

	return plan, nil
}

// normalisePolicy maps a half-set policy onto the one the columns hold: an
// empty field is the default, and an unknown value is the default, not a
// refusal. The column's default is the law a row without one obeys.
func normalisePolicy(p Policy) Policy {
	if p.Encrypt == "" {
		p.Encrypt = DefaultPolicy.Encrypt
	}
	if p.Sign == "" {
		p.Sign = DefaultPolicy.Sign
	}
	if p.Scheme == "" {
		p.Scheme = DefaultPolicy.Scheme
	}
	return p
}

// refusal builds one with its detail, for the log half.
func refusal(code, detail string) error { return Refusal{Code: code, Detail: detail} }

// SealMessage wraps one assembled message per the plan it settled. The message
// arrives as its final bytes, headers and all: what is kept is the envelope,
// and what changes is the body's wrap.
//
// A plan that keeps the clear is the message unchanged, which is the policy's
// call and not a failure. Everything else returns the wrapped form, and a wrap
// that cannot be made is a Refusal, never the plaintext underneath.
func SealMessage(message []byte, recipients []Key, signer *openpgp.Entity, plan SendPlan) ([]byte, error) {
	if !plan.Encrypt && !plan.Sign {
		return message, nil
	}

	if plan.Encrypt {
		if len(recipients) == 0 {
			return nil, refusal(RefusalNoKey, "the message must be encrypted but no recipient key was handed over")
		}
		return sealPgpMime(message, recipients, signer, plan)
	}

	if plan.Scheme == SchemeInline {
		return sealInline(message, signer)
	}
	return sealPgpMimeSigned(message, signer)
}

// splitMessage takes the assembled message apart at its one seam: the headers,
// and the body whatever the wrap replaces them over.
func splitMessage(message []byte) (headers, body []byte, err error) {
	seam := bytes.Index(message, []byte("\r\n\r\n"))
	if seam < 0 {
		return nil, nil, fmt.Errorf("the message has no body to wrap")
	}
	return message[:seam+4], message[seam+4:], nil
}

// keptHeaders is the envelope the wrap keeps: every header but the three the
// wrap rewrites, MIME-Version, Content-Type and Content-Transfer-Encoding. A
// message that named a content the wrap no longer carries must not carry the
// name, or the reader is told a lie about its own part.
func keptHeaders(headers []byte) []byte {
	lines := strings.Split(strings.TrimRight(string(headers), "\r\n"), "\r\n")
	kept := make([]string, 0, len(lines))
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "mime-version:") ||
			strings.HasPrefix(lower, "content-type:") ||
			strings.HasPrefix(lower, "content-transfer-encoding:") {
			continue
		}
		kept = append(kept, line)
	}
	out := strings.Join(kept, "\r\n")
	if out != "" {
		out += "\r\n"
	}
	return []byte(out)
}

// sealPgpMime wraps the message in PGP/MIME: multipart/encrypted, the marker
// part, and the PGP payload base64 in its part. What the encryption carries is
// the inner content entity, the message's own content headers and body, the
// RFC's entity, so the reader decrypts to a message, not to a bare body.
// When the plan signs too, the signature goes inside the encryption, the
// reference's order, so a reader decrypts first and finds the signature the
// sender's key made.
func sealPgpMime(message []byte, recipients []Key, signer *openpgp.Entity, plan SendPlan) ([]byte, error) {
	headers, body, err := splitMessage(message)
	if err != nil {
		return nil, err
	}

	payload, err := pgpPayload(contentBlock(headers, body), recipients, signer)
	if err != nil {
		return nil, err
	}

	boundary, err := newSealBoundary()
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	out.Write(keptHeaders(headers))
	fmt.Fprintf(&out, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&out, "Content-Type: multipart/encrypted; protocol=\"application/pgp-encrypted\"; boundary=%q\r\n\r\n", boundary)
	fmt.Fprintf(&out, "--%s\r\nContent-Type: application/pgp-encrypted\r\n\r\nVersion: 1\r\n", boundary)
	fmt.Fprintf(&out, "--%s\r\nContent-Type: application/octet-stream\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: inline; filename=\"msg.pgp\"\r\n\r\n", boundary)
	out.WriteString(wrapBase64Payload(payload))
	fmt.Fprintf(&out, "\r\n--%s--\r\n", boundary)

	return out.Bytes(), nil
}

// contentBlock is the inner MIME entity the wrap carries: the message's own
// content headers and its body, the part a reader gets back when it opens the
// wrap, and the bytes a detached signature signs over. Everything else, the
// envelope, stays outside, where the wrap keeps it.
// pgpPayload is the bytes the encryption carries: the inner content entity,
// signed with the sender's key when the plan says so, the signature the reader
// verifies after it opens.
func pgpPayload(inner []byte, recipients []Key, signer *openpgp.Entity) ([]byte, error) {
	entities, err := recipientEntities(recipients)
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	plain, err := openpgp.Encrypt(&out, entities, signer, nil, &packet.Config{
		DefaultHash:   crypto.SHA256,
		DefaultCipher: packet.CipherAES256,
	})
	if err != nil {
		return nil, fmt.Errorf("start the seal: %w", err)
	}
	if _, err := plain.Write(inner); err != nil {
		return nil, fmt.Errorf("write the seal: %w", err)
	}
	if err := plain.Close(); err != nil {
		return nil, fmt.Errorf("close the seal: %w", err)
	}
	return out.Bytes(), nil
}

// recipientEntities reads the recipients' public keys and checks each one is a
// key that can be encrypted to now. A row the database holds and a key that no
// longer serves its address are different things, and the second is the one
// that must not send a plaintext in its place.
func recipientEntities(recipients []Key) ([]*openpgp.Entity, error) {
	now := time.Now()
	out := make([]*openpgp.Entity, 0, len(recipients))
	for _, key := range recipients {
		entities, err := readKeyRing(key.PublicKey)
		if err != nil {
			return nil, refusal(RefusalUsableKey, "the key for "+key.Address+" will not read: "+err.Error())
		}
		var picked *openpgp.Entity
		for _, entity := range entities {
			if _, ok := entity.EncryptionKey(now); !ok {
				continue
			}
			if !entityNames(entity, key.Address) {
				continue
			}
			picked = entity
			break
		}
		if picked == nil {
			return nil, refusal(RefusalUsableKey, "the key for "+key.Address+" no longer serves the address or cannot encrypt")
		}
		out = append(out, picked)
	}
	if len(out) == 0 {
		return nil, refusal(RefusalNoKey, "no recipient key to encrypt to")
	}
	return out, nil
}

// entityNames reports whether the key carries a user ID for the address, the
// check verify.go makes for a signature, kept here so an encrypted payload
// never goes to a key that names nobody.
func entityNames(entity *openpgp.Entity, address string) bool {
	for _, identity := range entity.Identities {
		if strings.EqualFold(strings.TrimSpace(identity.UserId.Email), address) {
			return true
		}
	}
	return false
}

// sealPgpMimeSigned signs the message and wraps it as PGP/MIME without the
// encryption: multipart/signed, the content entity in its part, and the
// sender's signature in its armored part. This is the wrap for "sign, do not
// encrypt", and the signature is over the content entity, the part it sits
// beside, which is what a reader reassembles and checks.
func sealPgpMimeSigned(message []byte, signer *openpgp.Entity) ([]byte, error) {
	if signer == nil {
		return nil, refusal(RefusalLocked, "the message must be signed and no key was handed over")
	}
	headers, body, err := splitMessage(message)
	if err != nil {
		return nil, err
	}

	// The content entity: the message's own content headers and body, the part
	// the wrap carries, and the bytes the signature signs. The envelope stays
	// outside, where the wrap keeps it.
	inner := contentBlock(headers, body)
	sig, err := detachedSignature(inner, signer)
	if err != nil {
		return nil, err
	}

	boundary, err := newSealBoundary()
	if err != nil {
		return nil, err
	}

	var out bytes.Buffer
	out.Write(keptHeaders(headers))
	fmt.Fprintf(&out, "MIME-Version: 1.0\r\n")
	fmt.Fprintf(&out, "Content-Type: multipart/signed; protocol=\"application/pgp-signature\"; micalt=relaxed; name=\"signed-message.pgp\"; boundary=%q\r\n\r\n", boundary)
	// The signed part is the content entity as it was: its own content headers
	// and body, unrewritten, because rewriting them would sign one message and
	// send another.
	fmt.Fprintf(&out, "--%s\r\n", boundary)
	out.Write(inner)
	fmt.Fprintf(&out, "\r\n--%s\r\nContent-Type: application/pgp-signature\r\nContent-Transfer-Encoding: 7bit\r\n\r\n%s", boundary, sig)
	fmt.Fprintf(&out, "\r\n--%s--\r\n", boundary)

	return out.Bytes(), nil
}

// contentBlock is the inner MIME entity the wrap carries: the message's own
// content headers and its body, the part a reader gets back when it opens the
// wrap, and the bytes a detached signature signs over. Everything else, the
// envelope, stays outside, where the wrap keeps it.
func contentBlock(headers, body []byte) []byte {
	lines := strings.Split(strings.TrimRight(string(headers), "\r\n"), "\r\n")
	var content []string
	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "content-type:") || strings.HasPrefix(lower, "content-transfer-encoding:") {
			content = append(content, line)
		}
	}
	var b bytes.Buffer
	for _, line := range content {
		b.WriteString(line + "\r\n")
	}
	b.WriteString("\r\n")
	b.Write(body)
	return b.Bytes()
}

// detachedSignature makes the armored signature over one payload, the part a
// PGP/MIME signed message carries beside the body.
func detachedSignature(payload []byte, signer *openpgp.Entity) (string, error) {
	key, ok := signer.SigningKey(time.Now())
	if !ok || key.PrivateKey == nil {
		return "", refusal(RefusalLocked, "the signing key has no private half open")
	}

	sig := &packet.Signature{
		SigType:      packet.SigTypeBinary,
		PubKeyAlgo:   key.PublicKey.PubKeyAlgo,
		Hash:         crypto.SHA256,
		CreationTime: time.Now(),
	}
	hash := sha256.New()
	hash.Write(payload)
	if err := sig.Sign(hash, key.PrivateKey, &packet.Config{}); err != nil {
		return "", fmt.Errorf("sign the payload: %w", err)
	}

	var armored bytes.Buffer
	w, err := armor.Encode(&armored, openpgp.SignatureType, nil)
	if err != nil {
		return "", err
	}
	if err := sig.Serialize(w); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return armored.String(), nil
}

// sealInline clear-signs a message with no wrap at all: the body the reader
// reads and the signature beside it, one part. It is the form the few clients
// that read only inline PGP need, and it can sign and nothing else.
func sealInline(message []byte, signer *openpgp.Entity) ([]byte, error) {
	if signer == nil {
		return nil, refusal(RefusalLocked, "the message must be signed and no key was handed over")
	}

	entity, err := signerKeyForInline(signer)
	if err != nil {
		return nil, err
	}

	// The inline form signs the text the reader sees. A message with more than a
	// text part has no such text, so it cannot be inline-signed, and the refusal
	// is the wrap's, not the send path's.
	headers, body, err := splitMessage(message)
	if err != nil {
		return nil, err
	}
	if !isPlainSinglePart(headers) {
		return nil, refusal(RefusalScheme, "an inline signature needs a plain-text message, and this one carries parts")
	}

	var out bytes.Buffer
	plain, err := openpgp.Sign(&out, entity, nil, &packet.Config{})
	if err != nil {
		return nil, fmt.Errorf("start the inline signature: %w", err)
	}
	if _, err := plain.Write(body); err != nil {
		return nil, fmt.Errorf("write the inline signature: %w", err)
	}
	if err := plain.Close(); err != nil {
		return nil, fmt.Errorf("close the inline signature: %w", err)
	}

	return out.Bytes(), nil
}

// signerKeyForInline keeps the entity: openpgp.Sign signs with the entity's
// signing key, and there is nothing to choose between here.
func signerKeyForInline(signer *openpgp.Entity) (*openpgp.Entity, error) {
	if _, ok := signer.SigningKey(time.Now()); !ok {
		return nil, refusal(RefusalLocked, "the signing key has no key open now")
	}
	return signer, nil
}

// isPlainSinglePart reports whether the message is one text part: the shape
// only an inline signature can carry.
func isPlainSinglePart(headers []byte) bool {
	h := strings.ToLower(string(headers))
	return strings.Contains(h, "content-type: text/plain") && !strings.Contains(h, "multipart/")
}

// wrapBase64Payload wraps a PGP payload at the 76 columns the format wants,
// the same wrap sendqueue uses for a part, so the two never disagree about
// line length.
func wrapBase64Payload(payload []byte) string {
	encoded := base64.StdEncoding.EncodeToString(payload)
	var b strings.Builder
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	if encoded != "" {
		b.WriteString(encoded)
	}
	return b.String()
}

// newSealBoundary makes a boundary no part can contain by accident, in the
// shape the send path's boundary takes.
func newSealBoundary() (string, error) {
	var raw [8]byte
	if _, err := readRandomForSalt(raw[:]); err != nil {
		return "", err
	}
	return "plmail-seal-" + base64.RawURLEncoding.EncodeToString(raw[:]), nil
}
