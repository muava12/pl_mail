package mailcrypto

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/clearsign"
	"github.com/ProtonMail/go-crypto/openpgp/packet"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// The tests generate their own keys and throw them away: no private key is ever
// committed, and every run proves the path against material nobody has seen
// before. EdDSA rather than the RSA default, so the suite stays fast.
func newKey(t *testing.T, email string) (*openpgp.Entity, string) {
	t.Helper()

	entity, err := openpgp.NewEntity("Test Sender", "", email, &packet.Config{Algorithm: packet.PubKeyAlgoEdDSA})
	if err != nil {
		t.Fatalf("generate key for %s: %v", email, err)
	}

	var out bytes.Buffer
	armorWriter, err := armor.Encode(&out, openpgp.PublicKeyType, nil)
	if err != nil {
		t.Fatalf("armor: %v", err)
	}
	if err := entity.Serialize(armorWriter); err != nil {
		t.Fatalf("serialise: %v", err)
	}
	if err := armorWriter.Close(); err != nil {
		t.Fatalf("armor close: %v", err)
	}

	return entity, out.String()
}

// signedMessage builds a PGP/MIME message the way a signing client does: the
// first part is signed byte for byte, armor and all.
func signedMessage(t *testing.T, signer *openpgp.Entity, from, body string) []byte {
	t.Helper()

	part := "Content-Type: text/plain; charset=utf-8\r\n\r\n" + body

	var signature bytes.Buffer
	if err := openpgp.ArmoredDetachSign(&signature, signer, strings.NewReader(part), nil); err != nil {
		t.Fatalf("sign: %v", err)
	}

	return []byte("From: <" + from + ">\r\n" +
		"Content-Type: multipart/signed; micalg=pgp-sha256;\r\n" +
		" protocol=\"application/pgp-signature\"; boundary=\"sig\"\r\n" +
		"\r\n" +
		"--sig\r\n" +
		part + "\r\n" +
		"--sig\r\n" +
		"Content-Type: application/pgp-signature\r\n" +
		"\r\n" +
		signature.String() + "\r\n" +
		"--sig--\r\n")
}

// clearsignedBody builds a message whose body is the armored block inline PGP
// uses, which is the shape a sender with a plain client produces.
func clearsignedBody(t *testing.T, signer *openpgp.Entity, from, body string) []byte {
	t.Helper()

	var signed bytes.Buffer
	plaintext, err := clearsign.Encode(&signed, signer.PrivateKey, &packet.Config{})
	if err != nil {
		t.Fatalf("clearsign: %v", err)
	}
	if _, err := plaintext.Write([]byte(body)); err != nil {
		t.Fatalf("write plaintext: %v", err)
	}
	if err := plaintext.Close(); err != nil {
		t.Fatalf("close plaintext: %v", err)
	}

	return []byte("From: <" + from + ">\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		signed.String())
}

func parseSignature(t *testing.T, raw []byte) *mailparse.Signature {
	t.Helper()

	parsed, err := mailparse.Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if parsed.Signature == nil {
		t.Fatalf("no signature found in:\n%s", raw)
	}

	return parsed.Signature
}

func verify(t *testing.T, raw []byte, from string, keys ...Key) Result {
	t.Helper()

	return Verify(parseSignature(t, raw), from, keys)
}

func TestSignedMessageVerifiesAndNamesTheSigner(t *testing.T) {
	sender, publicKey := newKey(t, "ada@nordwerk.test")
	raw := signedMessage(t, sender, "ada@nordwerk.test", "The ledger is attached.")

	result := verify(t, raw, "ada@nordwerk.test", Key{Address: "ada@nordwerk.test", PublicKey: publicKey})

	if result.State != StateValid {
		t.Fatalf("state = %q, want %q", result.State, StateValid)
	}
	if result.Crypto != mailparse.CryptoPGPSigned {
		t.Fatalf("crypto = %q", result.Crypto)
	}
	want := hex.EncodeToString(sender.PrimaryKey.Fingerprint)
	if result.Signer != want {
		t.Fatalf("signer = %q, want the primary fingerprint %q", result.Signer, want)
	}
}

func TestTamperedMessageFails(t *testing.T) {
	sender, publicKey := newKey(t, "ada@nordwerk.test")
	raw := signedMessage(t, sender, "ada@nordwerk.test", "Pay 100 to the ledger.")

	// One byte of the signed part, changed after it was signed: the amount
	// becomes something else while the signature stays.
	tampered := bytes.Replace(raw, []byte("Pay 100"), []byte("Pay 900"), 1)
	if bytes.Equal(tampered, raw) {
		t.Fatal("the tampering did not apply")
	}

	result := verify(t, tampered, "ada@nordwerk.test", Key{Address: "ada@nordwerk.test", PublicKey: publicKey})

	if result.State != StateInvalid {
		t.Fatalf("state = %q, want %q", result.State, StateInvalid)
	}
}

func TestUnknownKeyDoesNotVerify(t *testing.T) {
	sender, _ := newKey(t, "ada@nordwerk.test")
	_, otherPublicKey := newKey(t, "ada@nordwerk.test")

	raw := signedMessage(t, sender, "ada@nordwerk.test", "The ledger is attached.")

	result := verify(t, raw, "ada@nordwerk.test", Key{Address: "ada@nordwerk.test", PublicKey: otherPublicKey})

	if result.State != StateUnknownKey {
		t.Fatalf("state = %q, want %q", result.State, StateUnknownKey)
	}
}

func TestSignatureByAnotherAddressIsNotValid(t *testing.T) {
	sender, publicKey := newKey(t, "mallory@example.test")
	raw := signedMessage(t, sender, "ada@nordwerk.test", "The ledger is attached.")

	// The key verifies the signature, but it is filed under another address:
	// a good signature by the wrong person proves nothing about the sender.
	result := verify(t, raw, "ada@nordwerk.test", Key{Address: "mallory@example.test", PublicKey: publicKey})

	if result.State != StateInvalid {
		t.Fatalf("state = %q, want %q", result.State, StateInvalid)
	}
}

func TestInlineClearsignedMessageVerifies(t *testing.T) {
	sender, publicKey := newKey(t, "ada@nordwerk.test")
	raw := clearsignedBody(t, sender, "ada@nordwerk.test", "Signed off on the pallet.")

	result := verify(t, raw, "ada@nordwerk.test", Key{Address: "ada@nordwerk.test", PublicKey: publicKey})

	if result.State != StateValid {
		t.Fatalf("state = %q, want %q", result.State, StateValid)
	}
	if result.Crypto != mailparse.CryptoPGPInlineSigned {
		t.Fatalf("crypto = %q", result.Crypto)
	}

	tampered := bytes.Replace(raw, []byte("pallet"), []byte("crate"), 1)
	if got := verify(t, tampered, "ada@nordwerk.test", Key{Address: "ada@nordwerk.test", PublicKey: publicKey}); got.State != StateInvalid {
		t.Fatalf("a tampered clearsigned body read as %q", got.State)
	}
}

func TestUnsignedMessageStaysNeutral(t *testing.T) {
	if got := Verify(nil, "ada@nordwerk.test", nil); got != Unsigned {
		t.Fatalf("verify(nil) = %+v, want the empty result", got)
	}

	raw := []byte("From: <ada@nordwerk.test>\r\nContent-Type: text/plain\r\n\r\nHello.\r\n")
	parsed, err := mailparse.Parse(raw)
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if got := Verify(parsed.Signature, "ada@nordwerk.test", nil); got != Unsigned {
		t.Fatalf("an unsigned message read as %+v", got)
	}
}

func TestNoHeldKeyIsUnknownKey(t *testing.T) {
	sender, _ := newKey(t, "ada@nordwerk.test")
	raw := signedMessage(t, sender, "ada@nordwerk.test", "The ledger is attached.")

	if got := verify(t, raw, "ada@nordwerk.test"); got.State != StateUnknownKey {
		t.Fatalf("state = %q, want %q", got.State, StateUnknownKey)
	}
}

// TestTheSignerIsTheFingerprintTheStoreHolds is #191: the signer is the key's
// fingerprint as every other fingerprint plMail holds is spelled, in lower case
// hex. Raw key bytes are not text a column can take, and one of them being 0x00
// stopped a whole import at the row.
func TestTheSignerIsTheFingerprintTheStoreHolds(t *testing.T) {
	sender, publicKey := newKey(t, "ada@nordwerk.test")
	raw := signedMessage(t, sender, "ada@nordwerk.test", "The ledger is attached.")

	result := verify(t, raw, "ada@nordwerk.test", Key{Address: "ada@nordwerk.test", PublicKey: publicKey})

	if want := hex.EncodeToString(sender.PrimaryKey.Fingerprint); result.Signer != want {
		t.Fatalf("signer = %q, want the primary fingerprint %q", result.Signer, want)
	}
}
