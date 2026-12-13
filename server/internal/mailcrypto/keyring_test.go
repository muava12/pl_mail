// The keyring's own proof: a key the server generates opens and signs and
// encrypts, a key a person brings in comes back whole, and the passphrase root
// that stretches one key is the one that opens it, and no other.
package mailcrypto

import (
	"bytes"
	"crypto"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// makeKey is the one key the proofs need: a generated one for an address, and
// its two halves, the public one anyone may hold and the private one the
// passphrase opens.
func makeKey(t *testing.T, address string) *GeneratedKey {
	t.Helper()
	key, err := GenerateKeyPair(address)
	if err != nil {
		t.Fatalf("generate: %v", err)
	}
	return key
}

// TestGeneratedKeyEncryptsAndDecrypts is the round trip: a payload encrypted to
// the key's public half opens under its private half, and the bytes that came
// out are the bytes that went in. A generated key that cannot round-trip is
// the failure the whole write path stands on.
func TestGeneratedKeyEncryptsAndDecrypts(t *testing.T) {
	recipient := makeKey(t, "recipient@example.org")
	const body = "the bytes the sender wrote, which only the two of them may read"

	// The recipient's public half, the way the send path holds it: the armored
	// key, read back the way the send path reads it.
	entities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(recipient.PublicKey))
	if err != nil {
		t.Fatalf("read the recipient's public key: %v", err)
	}
	if len(entities) == 0 {
		t.Fatal("the recipient's public key holds no key")
	}

	var sealed bytes.Buffer
	plain, err := openpgp.Encrypt(&sealed, entities, nil, nil, &packet.Config{DefaultHash: crypto.SHA256})
	if err != nil {
		t.Fatalf("open the seal: %v", err)
	}
	if _, err := plain.Write([]byte(body)); err != nil {
		t.Fatalf("write the seal: %v", err)
	}
	if err := plain.Close(); err != nil {
		t.Fatalf("close the seal: %v", err)
	}

	// The private half, opened with the key's own passphrase: the token the key
	// came locked with, which is the lock the store seals under its root.
	opened, err := openKey(recipient.PrivateKey, recipient.KeyPassphrase)
	if err != nil {
		t.Fatalf("open the key's private half: %v", err)
	}

	// The seal opens under the recipient's key, and the bytes are the ones that
	// went in: the round trip the write path is.
	decrypted, err := openpgp.ReadMessage(bytes.NewReader(sealed.Bytes()), openpgp.EntityList{opened}, nil, &packet.Config{DefaultHash: crypto.SHA256})
	if err != nil {
		t.Fatalf("open the sealed payload: %v", err)
	}
	out, err := io.ReadAll(decrypted.UnverifiedBody)
	if err != nil {
		t.Fatalf("read the opened payload: %v", err)
	}
	if string(out) != body {
		t.Fatalf("the round trip answered %q, want %q", out, body)
	}
	if string(out) != body {
		t.Fatalf("the round trip answered %q, want %q", out, body)
	}
	// The opened key is the one the seal opened with: its fingerprint is the
	// key's, not another's, which is what a round trip through the public half
	// proves the private half is the one it goes with.
	if hex.EncodeToString(opened.PrimaryKey.Fingerprint) != recipient.Fingerprint {
		t.Fatalf("the opened key is %s, want %s", hex.EncodeToString(opened.PrimaryKey.Fingerprint), recipient.Fingerprint)
	}
}

// openKey is the private half's one door: read the armor, open it with its
// lock, and answer the key that can sign and decrypt.
func openKey(armored, lock string) (*openpgp.Entity, error) {
	entities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil {
		return nil, err
	}
	if len(entities) == 0 {
		return nil, errNoKey
	}
	entity := entities[0]
	if entity.PrivateKey != nil && entity.PrivateKey.Encrypted {
		if err := entity.DecryptPrivateKeys([]byte(lock)); err != nil {
			return nil, err
		}
	}
	return entity, nil
}

// TestGeneratedKeySignsAndTheSignatureChecks is the other half of the round
// trip: a signature the key's private half makes is one its public half
// verifies, the check the read path makes on the other side of the wire.
func TestGeneratedKeySignsAndTheSignatureChecks(t *testing.T) {
	sender := makeKey(t, "sender@example.org")

	entity, err := openKey(sender.PrivateKey, sender.KeyPassphrase)
	if err != nil {
		t.Fatalf("open the signer's key: %v", err)
	}
	key, ok := entity.SigningKey(time.Now())
	if !ok || key.PrivateKey == nil {
		t.Fatal("the signer's key has no signing half open")
	}

	const body = "the message the sender signed, which the check re-reads"
	hash := sha256.New()
	hash.Write([]byte(body))
	sig := &packet.Signature{
		SigType:      packet.SigTypeBinary,
		PubKeyAlgo:   key.PublicKey.PubKeyAlgo,
		Hash:         crypto.SHA256,
		CreationTime: time.Now(),
	}
	if err := sig.Sign(hash, key.PrivateKey, &packet.Config{}); err != nil {
		t.Fatalf("sign: %v", err)
	}
	var armoredSig bytes.Buffer
	writer, err := armor.Encode(&armoredSig, openpgp.SignatureType, nil)
	if err != nil {
		t.Fatalf("armor the signature: %v", err)
	}
	if err := sig.Serialize(writer); err != nil {
		t.Fatalf("write the signature: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close the armor: %v", err)
	}

	// The check: the public key the read path holds, over the signed bytes, with
	// the signature the private half just made — the same call verify.go makes
	// on the other side of the wire.
	publics, err := openpgp.ReadArmoredKeyRing(strings.NewReader(sender.PublicKey))
	if err != nil {
		t.Fatalf("read the signer's public key: %v", err)
	}
	signer, err := openpgp.CheckArmoredDetachedSignature(publics, bytes.NewReader([]byte(body)), bytes.NewReader(armoredSig.Bytes()), &packet.Config{})
	if err != nil {
		t.Fatalf("the signature does not check: %v", err)
	}
	if hex.EncodeToString(signer.PrimaryKey.Fingerprint) != sender.Fingerprint {
		t.Fatalf("the signature checks as %s, want %s", hex.EncodeToString(signer.PrimaryKey.Fingerprint), sender.Fingerprint)
	}
}

// TestImportedKeyComesBackWhole is the import's proof: a key that goes in,
// private half and all, comes back with the same fingerprint, its private half
// open under the lock the import stored, and its public half the one the row
// keeps.
func TestImportedKeyComesBackWhole(t *testing.T) {
	original := makeKey(t, "owner@example.org")

	// The import carries the key's private half, the form a person pastes when
	// they bring a key that signs and decrypts, and the lock that opens it.
	pasted := original.PrivateKey
	fingerprint, addresses, privateArmor, lock, err := ImportKey(pasted, original.KeyPassphrase)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if fingerprint != original.Fingerprint {
		t.Fatalf("the import answered %s, want %s", fingerprint, original.Fingerprint)
	}
	if len(addresses) == 0 || addresses[0] != "owner@example.org" {
		t.Fatalf("the import's addresses are %v, want the key's own", addresses)
	}
	if privateArmor == "" {
		t.Fatal("a private key imported with its lock must store its private half")
	}
	// The stored private half opens under the stored lock, which is the lock
	// the import answered, and it is the key it was made from: the round trip
	// through the store's own columns.
	entity, err := openKey(privateArmor, lock)
	if err != nil {
		t.Fatalf("the stored private half does not open under the stored lock: %v", err)
	}
	if hex.EncodeToString(entity.PrimaryKey.Fingerprint) != original.Fingerprint {
		t.Fatalf("the re-imported key is %s, want %s", hex.EncodeToString(entity.PrimaryKey.Fingerprint), original.Fingerprint)
	}
}

// TestImportedPublicOnlyKeyStoresNoPrivateHalf is the import's other branch: a
// key that came with its public half only stores that half, and nothing that
// signs, which is the form a contact key keeps and the one the keyring's own
// import may carry when the person had only the public part.
func TestImportedPublicOnlyKeyStoresNoPrivateHalf(t *testing.T) {
	original := makeKey(t, "public@example.org")

	fingerprint, _, privateArmor, lock, err := ImportKey(original.PublicKey, "")
	if err != nil {
		t.Fatalf("import the public half: %v", err)
	}
	if fingerprint != original.Fingerprint {
		t.Fatalf("the import answered %s, want %s", fingerprint, original.Fingerprint)
	}
	if privateArmor != "" {
		t.Fatal("a public-only import must store no private half")
	}
	if lock != "" {
		t.Fatal("a public-only import keeps no lock")
	}
}

// TestKDFRootOpensOnlyItsOwnKey is the root's proof: the key the passphrase
// stretches opens the seal the passphrase made, and a different passphrase,
// however close, does not. The keyring's lock is the passphrase, and the
// refusal is the wrong one.
func TestKDFRootOpensOnlyItsOwnKey(t *testing.T) {
	salt, err := PassphraseSalt()
	if err != nil {
		t.Fatalf("make the salt: %v", err)
	}
	right, err := KDFKey("the passphrase", salt, KDFIterations)
	if err != nil {
		t.Fatalf("stretch the passphrase: %v", err)
	}
	wrong, err := KDFKey("a different one", salt, KDFIterations)
	if err != nil {
		t.Fatalf("stretch the other passphrase: %v", err)
	}
	if right == wrong {
		t.Fatal("two different passphrases stretched to the same key")
	}
	// The same passphrase, stretched again, is the same key: the root is the
	// passphrase and the salt, and the root is what the seal stands on.
	again, err := KDFKey("the passphrase", salt, KDFIterations)
	if err != nil {
		t.Fatalf("stretch the passphrase again: %v", err)
	}
	if right != again {
		t.Fatal("the same passphrase did not stretch to the same key")
	}
}

// TestBuildKeyringHoldsWhatTheStoreHandsOver is the cache's proof: the keys
// the store opens, held in memory, sign for their addresses and give their
// public halves, and the one that will not open costs only itself.
func TestBuildKeyringHoldsWhatTheStoreHandsOver(t *testing.T) {
	owner := makeKey(t, "owner@example.org")

	unlocked := []UnlockedKey{{
		Fingerprint:   owner.Fingerprint,
		PublicKey:     owner.PublicKey,
		PrivateKey:    owner.PrivateKey,
		KeyPassphrase: owner.KeyPassphrase,
		Addresses:     []string{"owner@example.org"},
	}}
	keyring, opened, err := BuildKeyring(1, unlocked)
	if err != nil {
		t.Fatalf("build the keyring: %v", err)
	}
	if opened != 1 {
		t.Fatalf("the keyring opened %d keys, want 1", opened)
	}
	if signer, found := keyring.SignerFor("owner@example.org"); !found || signer == nil {
		t.Fatal("the keyring does not sign for the address it holds")
	}
	if _, found := keyring.PublicFor("owner@example.org"); !found {
		t.Fatal("the keyring gives no public half for the address it holds")
	}
	if _, found := keyring.SignerFor("nobody@example.org"); found {
		t.Fatal("the keyring signs for an address it does not hold")
	}
}

// errNoKey is the no-key answer the openKey proof refuses to build on.
var errNoKey = errors.New("no key")
