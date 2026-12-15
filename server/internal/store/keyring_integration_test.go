//go:build integration

package store

import (
	"context"
	"errors"
	"testing"

	"github.com/muava12/pl_mail/server/internal/mailcrypto"
)

// keyringFixture is one person with an account whose email is the address a
// key may bind to: the OwnedAddresses the keyring's setup and import both
// read. Cleanup removes the user, which cascades the account and the keyring
// rows that hang on it.
func keyringFixture(t *testing.T, s *Store) (userID, accountID int32) {
	t.Helper()
	ctx := context.Background()
	email := fixtureEmail("keyring-test")

	err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Key', 'Ring', now(), now())
		RETURNING id`, email).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)

	err = s.pool.QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID)
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return userID, accountID
}

// TestCreateKeyringStandsAndOpensIs the store's proof of the write path's
// foundation: a keyring that is created stands, its lock is the passphrase
// that made it, and a wrong passphrase is the refusal, not an open.
func TestCreateKeyringStandsAndOpens(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, _ := keyringFixture(t, s)

	const passphrase = "the keyring's passphrase"

	fingerprint, publicKey, err := s.CreateKeyring(ctx, userID, passphrase)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if fingerprint == "" || publicKey == "" {
		t.Fatalf("create answered empty: fingerprint=%q public=%q", fingerprint, publicKey)
	}

	// The keyring stands, and it is the one that can be opened.
	state, err := s.KeyringState(ctx, userID)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if !state.HasKeyring {
		t.Fatal("the keyring does not stand after create")
	}
	if len(state.Keys) != 1 {
		t.Fatalf("the keyring holds %d keys, want 1", len(state.Keys))
	}
	if !state.Keys[0].HasPrivateKey {
		t.Fatal("the keyring's key has no private half stored")
	}

	// The second create is the refusal: one keyring per person, and the second
	// would orphan the first's keys.
	if _, _, err := s.CreateKeyring(ctx, userID, passphrase); !errors.Is(err, ErrKeyringExists) {
		t.Fatalf("the second create is not the refusal: %v", err)
	}

	// The unlock: the passphrase that made the keyring opens it, and the
	// answer is the keys with their private halves out of the database.
	keys, err := s.UnlockKeyring(ctx, userID, passphrase)
	if err != nil {
		t.Fatalf("unlock: %v", err)
	}
	if len(keys) != 1 {
		t.Fatalf("the unlock answered %d keys, want 1", len(keys))
	}
	if keys[0].PrivateKey == "" {
		t.Fatal("the unlock's key has no private half")
	}
	if keys[0].KeyPassphrase == "" {
		t.Fatal("the unlock's key has no lock")
	}

	// A different passphrase is the refusal: it does not open the root, and the
	// keyring stays shut, which is the state it was in.
	if _, err := s.UnlockKeyring(ctx, userID, "a different one"); !errors.Is(err, ErrWrongPassphrase) {
		t.Fatalf("a wrong passphrase is not the refusal: %v", err)
	}
}

// TestImportKeyUnderTheKeyringIs the store's proof that a key a person brings
// lands under the keyring that stands: it stores its public and private halves,
// binds to the person's address, and a duplicate fingerprint is the refusal.
func TestImportKeyUnderTheKeyring(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, _ := keyringFixture(t, s)

	const passphrase = "the keyring's passphrase"
	if _, _, err := s.CreateKeyring(ctx, userID, passphrase); err != nil {
		t.Fatalf("create: %v", err)
	}

	// The key the import brings in: a generated one, its two halves, and the
	// lock that opens its private one. The import seals the lock under the
	// keyring's root, which is what the passphrase opens.
	imported := makeImportedKey(t, "owner@example.org")

	// An import without the keyring standing is the "set it up first" answer.
	other, _ := keyringFixture(t, s)
	if _, err := s.ImportKey(ctx, other, imported.PrivateArmor, imported.Lock, passphrase); !errors.Is(err, ErrNoKeyring) {
		t.Fatalf("an import with no keyring is not the refusal: %v", err)
	}

	result, err := s.ImportKey(ctx, userID, imported.PrivateArmor, imported.Lock, passphrase)
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	if result.Fingerprint == "" {
		t.Fatal("the import answered no fingerprint")
	}

	// The keyring now holds two keys, and the import is the second.
	state, err := s.KeyringState(ctx, userID)
	if err != nil {
		t.Fatalf("state: %v", err)
	}
	if len(state.Keys) != 2 {
		t.Fatalf("the keyring holds %d keys, want 2", len(state.Keys))
	}

	// The import still opens under the keyring's passphrase: the lock it
	// sealed is the one the unlock answers.
	keys, err := s.UnlockKeyring(ctx, userID, passphrase)
	if err != nil {
		t.Fatalf("unlock after import: %v", err)
	}
	if len(keys) != 2 {
		t.Fatalf("the unlock after import answered %d keys, want 2", len(keys))
	}
	// Both keys open under the one passphrase, which is the proof the import
	// sealed its lock under the keyring's root, not under the key's own lock.
	for _, key := range keys {
		if key.PrivateKey == "" {
			t.Fatalf("the unlock's key %s has no private half", key.Fingerprint)
		}
	}

	// A duplicate fingerprint is the refusal: one key per fingerprint.
	if _, err := s.ImportKey(ctx, userID, imported.PrivateArmor, imported.Lock, passphrase); err == nil {
		t.Fatal("a duplicate fingerprint was not refused")
	}
}

// TestContactKeysAreHeldAndTheirPoliciesSetIs the store's proof of the
// recipients' half: a contact key is held, its policy is the three words the
// column's vocabulary holds, and the removal takes the policy with it.
func TestContactKeysAreHeldAndTheirPoliciesSet(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, _ := keyringFixture(t, s)

	imported := makeImportedKey(t, "reader@example.org")
	contact, err := s.ImportContactKey(ctx, userID, "reader@example.org", imported.PublicArmor)
	if err != nil {
		t.Fatalf("import the contact key: %v", err)
	}
	if contact.Encrypt != "auto" || contact.Sign != "auto" || contact.Scheme != "pgp-mime" {
		t.Fatalf("the imported contact key's policy is not the default: %+v", contact)
	}

	// The policy write: the three words, each of the column's vocabulary.
	updated, err := s.SetContactPolicy(ctx, userID, "reader@example.org", "always", "auto", "pgp-mime")
	if err != nil {
		t.Fatalf("set the policy: %v", err)
	}
	if updated.Encrypt != "always" {
		t.Fatalf("the policy is %q, want always", updated.Encrypt)
	}

	// A value outside the vocabulary is the refusal, answered before it
	// reaches a row.
	if _, err := s.SetContactPolicy(ctx, userID, "reader@example.org", "sometimes", "auto", "pgp-mime"); err == nil {
		t.Fatal("a value outside the column's vocabulary was not refused")
	}

	// The send path's read: the policy the recipient carries, and the key the
	// send path encrypts to, which is the contact key's public half.
	policies, hasKey, err := s.SendKeyPolicies(ctx, userID, []string{"reader@example.org"})
	if err != nil {
		t.Fatalf("read the send's policies: %v", err)
	}
	if policies["reader@example.org"].Encrypt != "always" {
		t.Fatalf("the send path reads the policy as %q, want always", policies["reader@example.org"].Encrypt)
	}
	if !hasKey["reader@example.org"] {
		t.Fatal("the send path has no key for the recipient it should")
	}

	keys, err := s.RecipientKeys(ctx, userID, []string{"reader@example.org"})
	if err != nil {
		t.Fatalf("read the recipient keys: %v", err)
	}
	if len(keys) != 1 || keys[0].PublicKey == "" {
		t.Fatalf("the send path reads no recipient key: %+v", keys)
	}

	// The removal takes the policy with it: a policy with no key is a setting
	// for nothing, and the row is the only place it lives.
	if err := s.RemoveContactKey(ctx, userID, "reader@example.org"); err != nil {
		t.Fatalf("remove: %v", err)
	}
	if _, err := s.SetContactPolicy(ctx, userID, "reader@example.org", "auto", "auto", "pgp-mime"); !errors.Is(err, ErrNoContactKey) {
		t.Fatalf("a policy after the removal is not the refusal: %v", err)
	}
}

// importedKeyHalf is the two halves and the lock an import test hands the
// store: the public armor the row keeps, the private armor the keyring stores
// locked, and the lock that opens it.
type importedKeyHalf struct {
	PublicArmor  string
	PrivateArmor string
	Lock         string
}

// makeImportedKey is the import test's fixture key: a generated one, split
// into the halves the import's columns each hold: the public armor the row
// keeps, the private armor the keyring stores, and the lock that opens it.
func makeImportedKey(t *testing.T, address string) importedKeyHalf {
	t.Helper()
	key, err := mailcrypto.GenerateKeyPair(address)
	if err != nil {
		t.Fatalf("make the import key: %v", err)
	}
	return importedKeyHalf{PublicArmor: key.PublicKey, PrivateArmor: key.PrivateKey, Lock: key.KeyPassphrase}
}

// TestContactKeyTakesABytePostgresRefuses is #191 on the key path: an address the
// person typed or a header carried may hold a NUL byte, Postgres refuses 0x00 in
// a text column, and the import answered with a 500 instead of a row. The byte
// becomes U+FFFD, and the lookup that follows takes the same address.
func TestContactKeyTakesABytePostgresRefuses(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID, accountID := keyringFixture(t, s)

	imported := makeImportedKey(t, "reader@example.org")
	key, err := s.ImportContactKey(ctx, userID, "reader\x00@example.org", imported.PublicArmor)
	if err != nil {
		t.Fatalf("import a contact key for an address holding a NUL byte: %v", err)
	}
	if want := "reader\uFFFD@example.org"; key.Email != want {
		t.Fatalf("the imported key's address = %q, want %q", key.Email, want)
	}

	// The read the import makes: a sender address from a header, which no
	// normalisation upstream has touched. No key for it is the ordinary answer,
	// never the encoding error that stops the whole run.
	if _, err := s.KeysForAddress(ctx, accountID, "reader\x00@example.org"); err != nil {
		t.Fatalf("look up the keys for an address holding a NUL byte: %v", err)
	}
}
