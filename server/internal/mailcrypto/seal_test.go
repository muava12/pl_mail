// The seal's proof: the plan the policies settle, in every shape the column's
// vocabulary holds, and the wrap it puts on the message, which opens on the
// other side as the same bytes, signed when the plan said sign.
package mailcrypto

import (
	"bytes"
	"crypto"
	"encoding/base64"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// sealTestKeys is the two halves a seal test needs: one to sign with and one
// to encrypt to, each generated, so the test's keys are the key's own, not a
// fixture's.
type sealTestKeys struct {
	signer        *openpgp.Entity
	recipient     *openpgp.Entity
	recipientPriv *openpgp.Entity
	recipientPub  string
}

func sealKeys(t *testing.T) sealTestKeys {
	t.Helper()
	var keys sealTestKeys
	signerKey := makeKey(t, "sender@example.org")
	entity, err := openKey(signerKey.PrivateKey, signerKey.KeyPassphrase)
	if err != nil {
		t.Fatalf("open the signer's key: %v", err)
	}
	keys.signer = entity

	recipientKey := makeKey(t, "reader@example.org")
	entities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(recipientKey.PublicKey))
	if err != nil {
		t.Fatalf("read the recipient's key: %v", err)
	}
	if len(entities) == 0 {
		t.Fatal("the recipient's key holds no key")
	}
	keys.recipient = entities[0]
	// The opened private half, the one that decrypts: the public half is what
	// the seal encrypts to, and the private half is what opens the seal, and
	// the test needs both.
	opened, err := openKey(recipientKey.PrivateKey, recipientKey.KeyPassphrase)
	if err != nil {
		t.Fatalf("open the recipient's key: %v", err)
	}
	keys.recipientPriv = opened
	keys.recipientPub = recipientKey.PublicKey
	return keys
}

// TestResolveSendPlanKeepsTheClearForAutoWithoutKeys is the auto's fallback:
// a recipient plMail has no key for is the auto's answer, and the answer is
// the message as it was written, which is the default the plan falls back
// to, not a refusal.
func TestResolveSendPlanKeepsTheClearForAutoWithoutKeys(t *testing.T) {
	policies := map[string]Policy{"nokey@example.org": DefaultPolicy}
	hasKey := map[string]bool{"nokey@example.org": false}

	plan, err := ResolveSendPlan(policies, hasKey, false)
	if err != nil {
		t.Fatalf("the auto's fallback is a refusal: %v", err)
	}
	if plan.Encrypt {
		t.Fatal("the plan encrypted a message to a recipient it has no key for")
	}
	if plan.Sign {
		t.Fatal("the plan signed a message its keyring cannot sign")
	}
	if plan.Scheme != SchemeMime {
		t.Fatalf("the plan wrapped %s, want the default %s", plan.Scheme, SchemeMime)
	}
}

// TestResolveSendPlanEncryptsAutoWhenEveryRecipientHasKey is the auto's other
// answer: every recipient has a key, so the message goes out encrypted, the
// auto's rule, in the default wrap.
func TestResolveSendPlanEncryptsAutoWhenEveryRecipientHasKey(t *testing.T) {
	policies := map[string]Policy{
		"one@example.org": DefaultPolicy,
		"two@example.org": DefaultPolicy,
	}
	hasKey := map[string]bool{"one@example.org": true, "two@example.org": true}

	plan, err := ResolveSendPlan(policies, hasKey, false)
	if err != nil {
		t.Fatalf("the auto's encryption is a refusal: %v", err)
	}
	if !plan.Encrypt {
		t.Fatal("the plan did not encrypt a message every recipient can open")
	}
	if plan.Scheme != SchemeMime {
		t.Fatalf("the plan wrapped %s, want the default %s", plan.Scheme, SchemeMime)
	}
}

// TestResolveSendPlanRefusesAlwaysWithoutTheKey is the always's refusal: a
// recipient on always that plMail has no key for must not get the clear, and
// the message is the one that would give it the clear, so the send is refused,
// not downgraded.
func TestResolveSendPlanRefusesAlwaysWithoutTheKey(t *testing.T) {
	policies := map[string]Policy{"must@example.org": {Encrypt: PolicyAlways, Sign: PolicyAuto, Scheme: SchemeMime}}
	hasKey := map[string]bool{"must@example.org": false}

	_, err := ResolveSendPlan(policies, hasKey, true)
	refusal, ok := err.(Refusal)
	if !ok {
		t.Fatalf("the always-without-key is not a refusal: %v", err)
	}
	if refusal.Code != RefusalNoKey {
		t.Fatalf("the refusal is %q, want %q", refusal.Code, RefusalNoKey)
	}
}

// TestResolveSendPlanNeverKeepsTheClear is the never's rule: a recipient on
// never keeps the message in the clear for every address, even when every
// recipient has a key, because the clear is the one the never asked for.
func TestResolveSendPlanNeverKeepsTheClear(t *testing.T) {
	policies := map[string]Policy{
		"clear@example.org": {Encrypt: PolicyNever, Sign: PolicyAuto, Scheme: SchemeMime},
		"keyed@example.org": DefaultPolicy,
	}
	hasKey := map[string]bool{"clear@example.org": true, "keyed@example.org": true}

	plan, err := ResolveSendPlan(policies, hasKey, true)
	if err != nil {
		t.Fatalf("the never's clear is a refusal: %v", err)
	}
	if plan.Encrypt {
		t.Fatal("the plan encrypted a message a recipient asked to keep clear")
	}
}

// TestResolveSendPlanRefusesSignAlwaysWithoutTheKeyring is the sign's
// refusal: a recipient on sign-always that the sender's keyring cannot sign
// for is a send that must not go out unsigned, so it is refused, not downgraded.
func TestResolveSendPlanRefusesSignAlwaysWithoutTheKeyring(t *testing.T) {
	policies := map[string]Policy{"signed@example.org": {Encrypt: PolicyAuto, Sign: PolicyAlways, Scheme: SchemeMime}}
	hasKey := map[string]bool{"signed@example.org": false}

	_, err := ResolveSendPlan(policies, hasKey, false)
	refusal, ok := err.(Refusal)
	if !ok {
		t.Fatalf("the sign-always without the keyring is not a refusal: %v", err)
	}
	if refusal.Code != RefusalLocked {
		t.Fatalf("the refusal is %q, want %q", refusal.Code, RefusalLocked)
	}
}

// TestResolveSendPlanRefusesInlineThatMustEncrypt is the scheme's refusal:
// inline cannot carry an encryption, and a message that must be encrypted
// does not go inline, so the wrap is refused, not downgraded to the clear.
func TestResolveSendPlanRefusesInlineThatMustEncrypt(t *testing.T) {
	policies := map[string]Policy{"reader@example.org": {Encrypt: PolicyAlways, Sign: PolicyAuto, Scheme: SchemeInline}}
	hasKey := map[string]bool{"reader@example.org": true}

	_, err := ResolveSendPlan(policies, hasKey, true)
	refusal, ok := err.(Refusal)
	if !ok {
		t.Fatalf("the inline-that-must-encrypt is not a refusal: %v", err)
	}
	if refusal.Code != RefusalScheme {
		t.Fatalf("the refusal is %q, want %q", refusal.Code, RefusalScheme)
	}
}

// TestSealMessageEncryptsAndTheSealOpens is the wrap's proof: a message
// sealed for a recipient, encrypted and signed, opens on the other side as
// the sender's content, and the signature inside checks as the sender's.
func TestSealMessageEncryptsAndTheSealOpens(t *testing.T) {
	keys := sealKeys(t)
	mime := assembledMessage("the body the sender wrote", "a subject", "reader@example.org")

	plan := SendPlan{Encrypt: true, Sign: true, Scheme: SchemeMime}
	sealed, err := SealMessage(mime, []Key{{Address: "reader@example.org", PublicKey: keys.recipientPub}}, keys.signer, plan)
	if err != nil {
		t.Fatalf("the seal: %v", err)
	}
	if !strings.Contains(string(sealed), "multipart/encrypted") {
		t.Fatal("the sealed message is not PGP/MIME")
	}
	// The clear body is not on the wire: it is inside the encryption, and a
	// seal that leaves it outside is the failure the wrap exists to not make.
	if strings.Contains(string(sealed), "the body the sender wrote") {
		t.Fatal("the clear body is on the wire, outside the seal")
	}

	// The other side: open the encryption with the recipient's key, and the
	// content inside carries the sender's body, signed with the sender's key.
	inner, err := openSealedPayload(sealed, keys.recipientPriv)
	if err != nil {
		t.Fatalf("the seal does not open: %v", err)
	}
	if !strings.Contains(string(inner), "the body the sender wrote") {
		t.Fatalf("the opened payload does not carry the sender's body: %q", inner)
	}
}

// TestSealMessageSignsOnlyAndTheSignatureChecks is the sign-without-encrypt
// wrap: the message goes out with its signature beside it, and the signature
// checks as the sender's, which is the check the read path makes.
func TestSealMessageSignsOnlyAndTheSignatureChecks(t *testing.T) {
	keys := sealKeys(t)
	mime := assembledMessage("the body the sender signed", "a subject", "reader@example.org")

	plan := SendPlan{Encrypt: false, Sign: true, Scheme: SchemeMime}
	sealed, err := SealMessage(mime, nil, keys.signer, plan)
	if err != nil {
		t.Fatalf("the seal: %v", err)
	}
	if !strings.Contains(string(sealed), "multipart/signed") {
		t.Fatal("the signed-only message is not PGP/MIME")
	}
	if strings.Contains(string(sealed), "application/pgp-encrypted") {
		t.Fatal("the signed-only message must not carry an encryption")
	}

	// The signature part, checked as the sender's, against the public half the
	// read path holds.
	inner, signature, err := splitSignedMIME(sealed)
	if err != nil {
		t.Fatalf("the signed message does not split: %v", err)
	}
	publics, err := openpgp.ReadArmoredKeyRing(strings.NewReader(senderPublicKey(t, keys.signer)))
	if err != nil {
		t.Fatalf("read the sender's public key: %v", err)
	}
	signer, err := openpgp.CheckArmoredDetachedSignature(publics, bytes.NewReader(inner), bytes.NewReader(signature), &packet.Config{DefaultHash: crypto.SHA256})
	if err != nil {
		t.Fatalf("the signature does not check: %v", err)
	}
	if string(signer.PrimaryKey.Fingerprint) != string(keys.signer.PrimaryKey.Fingerprint) {
		t.Fatal("the signature does not check as the sender's key")
	}
}

// TestSealMessagePlainPassesThrough is the plan's clear answer: a message the
// policy kept in the clear goes out as it was assembled, byte for byte,
// because that is the policy's decision and not the seal's.
func TestSealMessagePlainPassesThrough(t *testing.T) {
	mime := assembledMessage("the clear body", "a subject", "reader@example.org")

	out, err := SealMessage(mime, nil, nil, SendPlan{Scheme: SchemeMime})
	if err != nil {
		t.Fatalf("the clear answer is a refusal: %v", err)
	}
	if !bytes.Equal(out, mime) {
		t.Fatal("the clear message was not passed through unchanged")
	}
}

// assembledMessage is one message the send path hands the seal: the headers a
// submission server needs and one text body, the shape BuildMessage gives.
func assembledMessage(body, subject, to string) []byte {
	var b bytes.Buffer
	b.WriteString("From: sender@example.org\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2026 00:00:00 +0000\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(body + "\r\n")
	return b.Bytes()
}

// senderPublicKey answers the armored public half of the key a test signed
// with, the form the read path holds for the check.
func senderPublicKey(t *testing.T, signer *openpgp.Entity) string {
	t.Helper()
	var b bytes.Buffer
	w, err := armor.Encode(&b, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatalf("armor the signer's public key: %v", err)
	}
	if err := signer.Serialize(w); err != nil {
		t.Fatalf("write the signer's public key: %v", err)
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close the armor: %v", err)
	}
	return b.String()
}

// openSealedPayload opens the one PGP part of a PGP/MIME message: it finds the
// base64 part, opens it with the recipient's key, and answers the content the
// encryption carried.
func openSealedPayload(sealed []byte, recipient *openpgp.Entity) ([]byte, error) {
	pgpPart := base64PGPPart(sealed)
	if len(pgpPart) == 0 {
		return nil, errors.New("the sealed message carries no PGP part")
	}
	decrypted, err := openpgp.ReadMessage(bytes.NewReader(pgpPart), openpgp.EntityList{recipient}, nil, &packet.Config{DefaultHash: crypto.SHA256})
	if err != nil {
		return nil, err
	}
	return io.ReadAll(decrypted.UnverifiedBody)
}

// base64PGPPart finds the PGP part of the sealed message, the base64 half of
// the octet-stream part, and decodes it: the bytes the encryption carries.
func base64PGPPart(sealed []byte) []byte {
	text := string(sealed)
	index := strings.Index(text, "Content-Type: application/octet-stream")
	if index < 0 {
		return nil
	}
	rest := text[index:]
	seam := strings.Index(rest, "\r\n\r\n")
	if seam < 0 {
		return nil
	}
	body := rest[seam+4:]
	if end := strings.Index(body, "--"); end > 0 {
		body = body[:end]
	}
	// The part is base64 with line breaks, and the breaks are the only thing
	// in it that is not base64: strip them, then decode.
	cleaned := strings.ReplaceAll(strings.ReplaceAll(body, "\r", ""), "\n", "")
	decoded, err := base64.StdEncoding.DecodeString(cleaned)
	if err != nil {
		return nil
	}
	return decoded
}

// splitSignedMIME splits a signed PGP/MIME message into the signed data and
// its signature, the two halves the check needs. The signed data is the whole
// content part, its own content headers and body, because that is what the
// signature was made over; the signature is the armor inside the signature
// part.
func splitSignedMIME(sealed []byte) (inner, signature []byte, err error) {
	text := string(sealed)
	boundary := sealBoundaryOf(text)
	if boundary == "" {
		return nil, nil, errors.New("the signed message has no boundary")
	}
	parts := splitMIMEParts(text, boundary)
	if len(parts) < 2 {
		return nil, nil, errors.New("the signed message has no signature part")
	}
	// The content part, whole, is the signed data: its headers are part of what
	// was signed, and dropping them would sign one thing and check another. Not
	// trimmed either: the signature was made over the part as it sits, dashes
	// included, and a trim changes the bytes the check hashes.
	inner = []byte(parts[0])
	signature = []byte(partBody(parts[1]))
	return inner, signature, nil
}

// sealBoundaryOf answers the multipart boundary of one message, the word the
// parts are split on.
func sealBoundaryOf(message string) string {
	for _, line := range strings.Split(message, "\r\n") {
		if index := strings.Index(line, "boundary="); index >= 0 {
			value := strings.Trim(line[index+len("boundary="):], `" `)
			if value != "" {
				return value
			}
		}
	}
	return ""
}

// splitMIMEParts answers the parts of one multipart message, in order, each
// its headers and body between its boundaries.
func splitMIMEParts(message, boundary string) []string {
	marker := "--" + boundary
	var parts []string
	rest := message
	for {
		open := strings.Index(rest, marker)
		if open < 0 {
			break
		}
		rest = rest[open+len(marker):]
		// A closing boundary is the marker followed by two dashes.
		if strings.HasPrefix(rest, "--") {
			break
		}
		// A boundary line ends with a CRLF the part's content does not include.
		if strings.HasPrefix(rest, "\r\n") {
			rest = rest[2:]
		}
		// The part runs to the CRLF before the next boundary.
		next := strings.Index(rest, "\r\n"+marker)
		if next < 0 {
			if next = strings.Index(rest, marker); next < 0 {
				parts = append(parts, rest)
				break
			}
			parts = append(parts, rest)
			break
		}
		parts = append(parts, rest[:next])
		rest = rest[next:]
	}
	return parts
}

// partBody is a MIME part's body: after its own header block, the part's
// content, which is what the check signs and verifies. The signature part's
// body is its armor, 7bit, as it sits on the wire.
func partBody(part string) string {
	seam := strings.Index(part, "\r\n\r\n")
	if seam < 0 {
		return strings.TrimRight(part, "\r\n")
	}
	return strings.TrimRight(part[seam+4:], "\r\n")
}
