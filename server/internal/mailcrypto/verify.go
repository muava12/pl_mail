// Package mailcrypto checks the PGP signature on a message, from the bytes
// ingestion kept and the public keys the database holds for its sender.
//
// The reference shells out to gpg with a throwaway home directory per check
// (src/Service/Crypto/SignatureVerifier.php). A Go server has no reason to: the
// OpenPGP work is a library call, so nothing needs a binary, a temporary home,
// or a keyring that could remember a key the database no longer holds.
//
// The library is github.com/ProtonMail/go-crypto/openpgp, not
// golang.org/x/crypto/openpgp: the x/ package is frozen at the SHA-1 era and is
// what ProtonMail's fork has since replaced for the modern curves and v6 keys a
// mail client meets in the wild. It is the maintained fork the Go mail world
// verifies with.
//
// What this package does NOT do, and the reference does: S/MIME, which goes
// through OpenSSL; encrypted mail, whose signature is inside the ciphertext and
// is checked by the browser; the Autocrypt header; the key-server and WKD
// lookups; and the Untrusted and KeyChanged states, which need a keyring UI to
// mean anything. A signature by a key plMail holds for the sender is Valid here,
// one by any other key is UnknownKey, and one whose bytes do not check out is
// Invalid.
package mailcrypto

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	pgperrors "github.com/ProtonMail/go-crypto/openpgp/errors"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// What checking a signature found. The strings are the reference's enum values
// (src/Domain/Enum/Crypto/SignatureState.php), so a row written here reads the
// same as one the PHP side wrote. The reference also has untrusted and
// key_changed, which this port does not reach — see the package comment.
const (
	// StateValid: the signature holds, and the key behind it is one the person
	// holds for the sender's address. Nothing stronger is claimed.
	StateValid = "valid"
	// StateInvalid: the message was changed after it was signed, or the
	// signature holds but names somebody other than the sender.
	StateInvalid = "invalid"
	// StateUnknownKey: a signature by a key plMail does not have, so there is
	// nothing to check it against.
	StateUnknownKey = "unknown_key"
)

// Key is one public key plMail holds for an address: a contact's key, or the
// person's own. Only the public half is ever passed in.
type Key struct {
	// Address is the address the key is stored under. A key stored for another
	// address never makes a signature Valid, whatever it verifies.
	Address string
	// PublicKey is the key as it was stored: armored, or binary.
	PublicKey string
}

// Result is what the check concluded, in the three columns the frozen schema
// has for it: message.crypto, message.signature_state and message.signer.
type Result struct {
	Crypto string
	State  string
	Signer string
}

// Unsigned is the answer for a message with no PGP signature at all: every
// field empty, which is the NULL the schema documents as "unsigned, or not
// checked yet" (migrations/Version20261013090000.php).
var Unsigned = Result{}

// Verify checks one message's signature against the keys held for its sender.
//
// It never upgrades: a missing key, a message the parser could not line up and a
// bad signature each come back as what they are. The only path to StateValid is
// a signature that verifies against a key stored under the sender's own
// address.
//
// A signature that verifies but carries no user ID for the sender is Invalid,
// not Valid: a good signature by the wrong person is the forgery worth catching,
// and the reference treats it the same way.
func Verify(signature *mailparse.Signature, fromAddress string, keys []Key) Result {
	if signature == nil {
		return Unsigned
	}

	result := Result{Crypto: signature.Crypto}
	from := strings.ToLower(strings.TrimSpace(fromAddress))
	if from == "" {
		result.State = StateUnknownKey

		return result
	}

	// The fingerprint each key is filed under, by primary key: a signature by a
	// subkey belongs to the entity that holds it.
	addresses := map[string]string{}
	keyring := openpgp.EntityList{}
	for _, key := range keys {
		entities, err := readKeyRing(key.PublicKey)
		if err != nil {
			// A key that cannot be read costs only itself; the others still get
			// their chance, which is how the reference imports them too.
			continue
		}
		for _, entity := range entities {
			addresses[hex.EncodeToString(entity.PrimaryKey.Fingerprint)] = strings.ToLower(strings.TrimSpace(key.Address))
			keyring = append(keyring, entity)
		}
	}

	signer, err := check(signature, keyring)
	if signer == nil || err != nil {
		if err == nil || errors.Is(err, pgperrors.ErrUnknownIssuer) {
			result.State = StateUnknownKey

			return result
		}
		result.State = StateInvalid

		return result
	}

	// The signer as the fingerprint of the key, not of the subkey that may have
	// made the signature: a person compares the primary one by hand. It is spelled
	// the way every other fingerprint plMail holds is, lower case hex: the key
	// bytes themselves are not text, and a 0x00 among them once stopped a whole
	// import at the row (#191).
	fingerprint := hex.EncodeToString(signer.PrimaryKey.Fingerprint)
	result.Signer = fingerprint

	address, held := addresses[fingerprint]
	if !held || address != from || !signerNames(signer, from) {
		// Verified, but not as this sender: the signature is not theirs to
		// give, so the message proves nothing about who wrote it.
		result.State = StateInvalid

		return result
	}

	result.State = StateValid

	return result
}

// check verifies the signature and returns the entity that made it.
func check(signature *mailparse.Signature, keyring openpgp.EntityList) (*openpgp.Entity, error) {
	if len(keyring) == 0 {
		return nil, pgperrors.ErrUnknownIssuer
	}

	config := &packet.Config{}
	switch signature.Crypto {
	case mailparse.CryptoPGPSigned:
		// The armour and the signed part are the two halves the MIME structure
		// kept apart, and neither needs decoding to be checked.
		return openpgp.CheckArmoredDetachedSignature(keyring, bytes.NewReader(signature.Signed), bytes.NewReader(signature.Detached), config)
	case mailparse.CryptoPGPInlineSigned:
		// A clearsigned block keeps its own armour, its "Hash:" headers and its
		// dash-escaped lines; clearsign undoes all three, which is why the block
		// is decoded here rather than split by hand.
		block, _ := clearsign.Decode(signature.Signed)
		if block == nil {
			return nil, fmt.Errorf("no clearsigned block in the message body")
		}

		return block.VerifySignature(keyring, config)
	default:
		return nil, fmt.Errorf("no PGP check for crypto %q", signature.Crypto)
	}
}

// readKeyRing reads one stored key, armored or binary: how a key reached the
// database is not something a verification should depend on.
func readKeyRing(stored string) (openpgp.EntityList, error) {
	if entities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(stored)); err == nil {
		return entities, nil
	}

	return openpgp.ReadKeyRing(strings.NewReader(stored))
}

// signerNames reports whether the key carries a user ID for the sender. A
// signature by a key with no such user ID is a valid signature by somebody else
// (SignatureVerifier::pgp compares the sender against gpg's key listing for the
// same reason).
func signerNames(signer *openpgp.Entity, from string) bool {
	for _, identity := range signer.Identities {
		if strings.EqualFold(strings.TrimSpace(identity.UserId.Email), from) {
			return true
		}
	}

	return false
}
