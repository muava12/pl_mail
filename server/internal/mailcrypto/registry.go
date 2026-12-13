// The opened keyring, in one process's memory, and the cache that keeps a
// person's open keyring for the session so the send path can sign with it.
//
// An opened keyring is the private half out of the database: what a passphrase
// opened, held here for the length of the session rather than re-asked for on
// every send. It is never written back to the database, and when it goes out of
// the cache the keyring is locked again, which is the state the database has.
package mailcrypto

import (
	"errors"
	"sync"
	"time"

	"github.com/ProtonMail/go-crypto/openpgp"
)

// KeyringTTL is how long an opened keyring stays open in the process, the
// session's length the reference asks for when it unlocks: once, until it is
// dropped or this much time passes.
const KeyringTTL = 30 * time.Minute

// UnlockedKey is one key the database handed over, as the store reads it: the
// armored halves and the passphrase that opens the private one. It carries no
// parsed key, so the store can build it and this package can open it.
type UnlockedKey struct {
	// Fingerprint is the primary key's, the row's own.
	Fingerprint string
	// PublicKey is armored; the public half, open to anyone.
	PublicKey string
	// PrivateKey is armored and locked with KeyPassphrase; empty when the row
	// holds a public-only key, which can be shown and encrypted to and not
	// signed with.
	PrivateKey string
	// KeyPassphrase opens PrivateKey. Empty when there is nothing to open.
	KeyPassphrase string
	// Addresses are the bindings the key serves, lower-case.
	Addresses []string
}

// UnlockedKeyring is one person's keyring with its private halves open.
type UnlockedKeyring struct {
	UserID int32
	// Expires is when the cache drops the keyring; the lock it goes back to.
	Expires time.Time

	byFingerprint map[string]*openpgp.Entity
	byAddress     map[string]*openpgp.Entity
	publics       map[string]string // address -> armored public key
}

// BuildKeyring opens one person's keys into an in-memory keyring. A key whose
// private half will not open under its passphrase costs only that key; the
// rest still open, and a public-only key keeps its public half, which is the
// one that encrypting and showing a key need.
//
// It reports how many of the keys handed over opened, so the caller can tell
// an all-open keyring from a half-open one and say so.
func BuildKeyring(userID int32, keys []UnlockedKey) (*UnlockedKeyring, int, error) {
	out := &UnlockedKeyring{
		UserID:        userID,
		Expires:       time.Now().Add(KeyringTTL),
		byFingerprint: map[string]*openpgp.Entity{},
		byAddress:     map[string]*openpgp.Entity{},
		publics:       map[string]string{},
	}

	// The public halves open first: they are what a keyring without a single
	// open private key still gives, and they are what the address map starts
	// from even when the private half of that address is a different key's.
	openedPublic := 0
	for _, key := range keys {
		if key.PublicKey == "" {
			continue
		}
		for _, address := range key.Addresses {
			out.publics[address] = key.PublicKey
		}
		if key.PublicKey != "" {
			openedPublic++
		}
	}

	// Then the private halves, and the address map they improve: a key that
	// opens is the one that signs for its addresses.
	opened := 0
	for _, key := range keys {
		if key.PrivateKey == "" {
			continue
		}
		entity, err := openPrivateHalf(key.PrivateKey, key.KeyPassphrase)
		if err != nil {
			// A key that will not open does not close the keyring: the reference
			// keeps the ones that open, and the one that does not is the one the
			// person is told, not the whole ring.
			continue
		}
		out.byFingerprint[key.Fingerprint] = entity
		for _, address := range key.Addresses {
			if out.byAddress[address] == nil {
				out.byAddress[address] = entity
			}
		}
		opened++
	}

	if openedPublic == 0 && opened == 0 {
		return nil, 0, ErrNoKeyring // the keyring holds nothing it can give
	}
	return out, opened, nil
}

// openPrivateHalf reads one armored private key and opens it with its
// passphrase, the way the reference's keyring.js does in the browser.
func openPrivateHalf(armored, passphrase string) (*openpgp.Entity, error) {
	entities, err := readKeyRing(armored)
	if err != nil {
		return nil, err
	}
	for _, entity := range entities {
		if entity.PrivateKey != nil && entity.PrivateKey.Encrypted {
			if err := entity.DecryptPrivateKeys([]byte(passphrase)); err != nil {
				return nil, err
			}
		}
	}
	if len(entities) == 0 {
		return nil, errors.New("the key's private half holds no key")
	}
	return entities[0], nil
}

// SignerFor answers the signing key for one address: the open key that serves
// it, when there is one. A keyring that opened nothing for the address is not
// the answer; the caller fails closed, which is the point of the cache.
func (k *UnlockedKeyring) SignerFor(address string) (*openpgp.Entity, bool) {
	if entity, ok := k.byAddress[address]; ok {
		return entity, true
	}
	return nil, false
}

// PublicFor answers the armored public key one address is stored under.
func (k *UnlockedKeyring) PublicFor(address string) (string, bool) {
	public, ok := k.publics[address]
	return public, ok
}

// HasSigner reports whether the keyring opened a key that can sign at all, the
// question the send path asks before it decides a message can carry a
// signature.
func (k *UnlockedKeyring) HasSigner() bool {
	for address, entity := range k.byAddress {
		if address == "" {
			continue
		}
		if entity != nil {
			return true
		}
	}
	return false
}

// ErrNoKeyring is one with no key in it: nothing to open, nothing to sign.
var ErrNoKeyring = errors.New("the keyring holds no key")

// KeyringCache is the process's table of opened keyrings, one row a person.
type KeyringCache struct {
	mu     sync.Mutex
	byUser map[int32]*UnlockedKeyring
}

// NewKeyringCache is the empty table a server process starts with.
func NewKeyringCache() *KeyringCache {
	return &KeyringCache{byUser: map[int32]*UnlockedKeyring{}}
}

// Put opens one person's keyring in the cache, replacing any row the person
// had: a fresh unlock is a fresh keyring, and the one it replaces is the one
// whose keys the person just re-opened.
func (c *KeyringCache) Put(keyring *UnlockedKeyring) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.byUser[keyring.UserID] = keyring
}

// Get answers one person's open keyring, and drops it when it has outlived
// its session: a row that is expired is a lock the cache must not answer with
// an open keyring, the send path failing closed on the next unlock.
func (c *KeyringCache) Get(userID int32) (*UnlockedKeyring, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	keyring, ok := c.byUser[userID]
	if ok && time.Now().After(keyring.Expires) {
		delete(c.byUser, userID)
		return nil, false
	}
	return keyring, ok
}

// Drop locks one person's keyring in the cache, the "lock it again" half of
// an unlock that the person asked for.
func (c *KeyringCache) Drop(userID int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.byUser, userID)
}
