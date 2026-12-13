// The write half of PGP: making a keyring, opening it, and importing a key.
//
// The read half is verify.go, which checks a signature against the public keys
// the database holds. This half is the reference's Keyring service as far as the
// minimum surface (#137) goes: a keypair generated for the account's address, the
// keyring hung off the person's encryption passphrase, and a key the person
// brings with them. The reference does the cryptography in the browser and the
// server holds wrapped blobs; a Go server has no reason to, so it does the
// work itself and stores the result sealed, the same way internal/enc stores
// every other secret in the database.
package mailcrypto

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"golang.org/x/crypto/pbkdf2"

	"github.com/ProtonMail/go-crypto/openpgp"
	"github.com/ProtonMail/go-crypto/openpgp/armor"
	"github.com/ProtonMail/go-crypto/openpgp/packet"
)

// KDFIterations is the stretch count a new passphrase root uses. The reference
// stretches its roots with the same number of PBKDF2 rounds as passwords
// (config/services.yaml app.password_kdf_iterations), so a keyring and a login
// cost the same to guess.
const KDFIterations = 600000

// ErrNoPassphrase means the keyring's root is not set up yet: there is no
// passphrase to open anything with. The caller must set one up first.
var ErrNoPassphrase = errors.New("the keyring has no passphrase")

// PassphraseSalt makes the random salt a passphrase root is stretched with, in
// the form the frozen column holds it (user.passphrase_salt is varchar(64)):
// hex, so it is printable and fits.
func PassphraseSalt() (string, error) {
	var raw [16]byte
	if _, err := readRandomForSalt(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// KDFKey stretches one passphrase the way the root it belongs to was set up:
// PBKDF2-HMAC-SHA256, the reference's construction, at the salt and count the
// row holds. A salt that is not hex is refused rather than stretched, because a
// half-correct salt opens nothing and says nothing.
func KDFKey(passphrase, salt string, iterations int) ([32]byte, error) {
	decoded, err := hex.DecodeString(salt)
	if err != nil {
		var out [32]byte
		return out, fmt.Errorf("the keyring's salt is not readable: %w", err)
	}
	if iterations <= 0 {
		iterations = KDFIterations
	}
	var out [32]byte
	copy(out[:], pbkdf2.Key([]byte(passphrase), decoded, iterations, 32, sha256.New))
	return out, nil
}

// GeneratedKey is a keypair plMail made for an address, ready to be stored.
// The private half is armored and locked with its own passphrase, which is the
// token the reference keeps wrapped under the user key; the public half is what
// may be shown to anyone.
type GeneratedKey struct {
	// Fingerprint is the primary key's, lower-case hex, the form the schema holds.
	Fingerprint string
	// PublicKey is armored. It is public; nothing here protects it.
	PublicKey string
	// PrivateKey is armored and locked with KeyPassphrase.
	PrivateKey string
	// KeyPassphrase is the random passphrase that locks PrivateKey.
	KeyPassphrase string
}

// GenerateKeyPair makes a keypair for one address, in the shape the reference
// makes one: an Ed25519 primary key that signs and an X25519 subkey that
// encrypts, so GnuPG, Thunderbird and Proton read what plMail exports. The
// private half is locked with a fresh random passphrase, so the bytes stored
// open nothing the passphrase does not give.
//
// The caller stores the pieces and, when it wants the key again, hands
// PrivateKey and KeyPassphrase to ImportKey, which is the one path every key
// reaches the keyring through.
func GenerateKeyPair(address string) (*GeneratedKey, error) {
	name, email, comment := splitUserID(address)

	config := &packet.Config{
		Algorithm: packet.PubKeyAlgoEdDSA, // Ed25519 primary, the reference's choice
		Curve:     packet.Curve25519,      // its X25519 subkey, "Ed25519/Cv25519"
	}
	entity, err := openpgp.NewEntity(name, comment, email, config)
	if err != nil {
		return nil, fmt.Errorf("make the key: %w", err)
	}
	if err := entity.AddEncryptionSubkey(config); err != nil {
		return nil, fmt.Errorf("add the encryption subkey: %w", err)
	}

	keyPassphrase, err := randomToken()
	if err != nil {
		return nil, err
	}
	if err := entity.EncryptPrivateKeys([]byte(keyPassphrase), config); err != nil {
		return nil, fmt.Errorf("lock the key: %w", err)
	}

	private, err := serializeArmoredPrivate(entity)
	if err != nil {
		return nil, err
	}
	public, err := serializeArmoredPublic(entity)
	if err != nil {
		return nil, err
	}

	return &GeneratedKey{
		Fingerprint:   hex.EncodeToString(entity.PrimaryKey.Fingerprint),
		PublicKey:     public,
		PrivateKey:    private,
		KeyPassphrase: keyPassphrase,
	}, nil
}

// FingerprintOf answers the primary key's fingerprint, lower-case hex, of one
// armored key: the form the row files it under. It is the public half's
// fingerprint, which is the one a person compares by hand.
func FingerprintOf(armored string) (string, error) {
	entities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil {
		return "", fmt.Errorf("that is not a key this server reads: %w", err)
	}
	if len(entities) == 0 {
		return "", errors.New("that text holds no key")
	}
	return hex.EncodeToString(entities[0].PrimaryKey.Fingerprint), nil
}

// PublicArmorOf answers the public half of one key, armored: the form the
// public_key column holds, and the one anything may be shown. A key that came
// with its private half keeps the public half only, because the column is the
// public one, and a private half in it would be a key the holder does not own.
func PublicArmorOf(armored string) (string, error) {
	entities, err := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if err != nil {
		return "", fmt.Errorf("that is not a key this server reads: %w", err)
	}
	if len(entities) == 0 {
		return "", errors.New("that text holds no key")
	}
	out := make([]string, 0, len(entities))
	for _, entity := range entities {
		armor, err := serializeArmoredPublic(entity)
		if err != nil {
			return "", err
		}
		out = append(out, armor)
	}
	return strings.Join(out, "\n"), nil
}

// RandomToken is the lock a key's private half is stored under, exported for
// the store, which makes the lock and seals it: the store is the one that
// decides a key is stored, and the lock is the half it keeps beside it.
func RandomToken() (string, error) { return randomToken() }

// randomToken is the passphrase a generated key's private half is locked with:
// long enough that guessing it is not the attack, hex so it is printable.
func randomToken() (string, error) {
	var raw [24]byte
	if _, err := readRandomForSalt(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// ImportKey reads one armored key, private or public, the way a person brings a
// key to the keyring. A private half needs its passphrase, and one that does
// not open is refused: storing a locked key the person cannot open is the
// failure the reference's import dialog guards against.
//
// It answers the key's addresses and, when it is a private key, the armor the
// private half is stored under and the lock that guards it: a key the person
// handed over unlocked is re-locked under a fresh lock, and the lock is the
// answer, not the passphrase that opened it, because the stored key and the
// stored lock must always agree. A public-only key answers empty for both: it
// can be shown and encrypted to, and signing with it is not possible.
func ImportKey(armored, keyPassphrase string) (fingerprint string, addresses []string, privateArmor, lock string, err error) {
	entities, rerr := openpgp.ReadArmoredKeyRing(strings.NewReader(armored))
	if rerr != nil {
		return "", nil, "", "", fmt.Errorf("that is not a key this server reads: %w", rerr)
	}
	if len(entities) == 0 {
		return "", nil, "", "", errors.New("that text holds no key")
	}

	var all []string
	for _, entity := range entities {
		for _, identity := range entity.Identities {
			if email := strings.TrimSpace(identity.UserId.Email); email != "" {
				all = append(all, email)
			}
		}
	}
	// The addresses the key serves: the user IDs it names, lower-cased.
	for _, email := range all {
		if strings.Contains(email, "@") {
			addresses = append(addresses, strings.ToLower(email))
		}
	}

	entity := entities[0]
	for _, candidate := range entities {
		if candidate.PrivateKey != nil {
			entity = candidate
			break
		}
	}
	if entity.PrivateKey == nil {
		return hex.EncodeToString(entity.PrimaryKey.Fingerprint), addresses, "", "", nil
	}

	// The private half is locked; the passphrase must open it, and the key the
	// person hands back is re-armed under the lock that will keep it, so the
	// stored row and the stored lock always agree.
	if entity.PrivateKey.Encrypted {
		if keyPassphrase == "" {
			return "", nil, "", "", errors.New("the key's private half is locked and no passphrase was given")
		}
		if err := entity.DecryptPrivateKeys([]byte(keyPassphrase)); err != nil {
			return "", nil, "", "", fmt.Errorf("the passphrase does not open that key: %w", err)
		}
	}

	// The lock the key is stored under: the one that opened it when it had
	// one, and a fresh one when it did not: an unlocked key is not stored
	// unlocked. The stored half is always a locked one, and the lock is the
	// answer.
	lock = keyPassphrase
	if lock == "" {
		lock, err = randomToken()
		if err != nil {
			return "", nil, "", "", err
		}
	}
	if err := entity.EncryptPrivateKeys([]byte(lock), &packet.Config{}); err != nil {
		return "", nil, "", "", fmt.Errorf("lock the key under its stored lock: %w", err)
	}
	privateArmor, err = serializeArmoredPrivate(entity)
	if err != nil {
		return "", nil, "", "", err
	}
	return hex.EncodeToString(entity.PrimaryKey.Fingerprint), addresses, privateArmor, lock, nil
}

// serializeArmoredPrivate writes the key's private half, armored, the form the
// schema's private_key column holds. The write is without re-signing: the
// key's self-signatures stand as the key made them, and the half is the one
// the key holds, encrypted and all, so the write is the key as it is.
func serializeArmoredPrivate(entity *openpgp.Entity) (string, error) {
	var b strings.Builder
	w, err := armor.Encode(&b, openpgp.PrivateKeyType, nil)
	if err != nil {
		return "", err
	}
	if err := entity.SerializePrivateWithoutSigning(w, &packet.Config{}); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return b.String(), nil
}

// serializeArmoredPublic writes the public half, armored. This is the only
// form of the key anything may be shown.
func serializeArmoredPublic(entity *openpgp.Entity) (string, error) {
	var b strings.Builder
	w, err := armor.Encode(&b, openpgp.PublicKeyType, nil)
	if err != nil {
		return "", err
	}
	if err := entity.Serialize(w); err != nil {
		return "", err
	}
	if err := w.Close(); err != nil {
		return "", err
	}
	return b.String(), nil
}

// splitUserID makes the user ID a generated key carries: the address, with the
// name the person set beside it when they have one. The address is the only
// part that matters; the name is the human half of the user ID. The email is
// the full address, because that is what the key serves and what a recipient
// address is, and a user ID that named @example.org would serve nothing.
func splitUserID(address string) (name, email, comment string) {
	trimmed := strings.TrimSpace(address)
	if at := strings.LastIndex(trimmed, "@"); at > 0 {
		name = trimmed[:at]
	}
	return name, strings.ToLower(trimmed), ""
}
