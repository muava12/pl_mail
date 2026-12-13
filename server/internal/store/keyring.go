// The keyring and the contact keys, the write half of PGP against the frozen
// schema.
//
// The reference keeps these rows and does its cryptography in the browser;
// this port keeps the same rows and does the cryptography itself, which is
// what the sealed columns are for. What a column holds:
//
//	user_key.wrapped        the keyring's top row, sealed under the passphrase root
//	address_key.private_key the armored key, its private half locked by its token
//	address_key.token       that lock, sealed under the passphrase root
//	contact_key.*           one recipient's public key and its encrypt, sign and
//	                        scheme, the per-recipient policy the send path settles
//
// Every write is one transaction, the reference's "one flush": a keyring that
// is half written is a keyring that opens nothing, and nothing opens nothing.
package store

import (
	"context"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/mailcrypto"
)

// ErrNoKeyring means the person has not set the keyring up yet: there is
// nothing to open, nothing to import under. The screen answers it with its
// setup, not with an error.
var ErrNoKeyring = errors.New("no keyring to open; set it up first")

// ErrWrongPassphrase is the unlock's answer when the passphrase does not open
// the root. It says the passphrase is wrong, and nothing else: the stored
// material is the reference's, and a passphrase that does not open it is a
// wrong one, not a broken one.
var ErrWrongPassphrase = errors.New("the passphrase does not open the keyring")

// ErrKeyringExists is the create's answer when a keyring already stands: two
// browsers signing in at the same moment would each make one, and the second
// would orphan the first.
var ErrKeyringExists = errors.New("this account already has a keyring")

// ErrNoContactKey is the policy write's answer when the recipient has no key
// row yet: a policy with no key on it is a setting for nothing.
var ErrNoContactKey = errors.New("no key for that contact yet")

// KeyringKey is one key of the keyring, as the screen draws it: the public
// half, open to anyone, and the state a person manages.
type KeyringKey struct {
	ID          int32
	Fingerprint string
	Origin      string
	Status      string
	Addresses   []string
	// PublicKey is armored. It is the half anything may be shown.
	PublicKey string
	// HasPrivateKey is whether the row's private half is in the database, which
	// is what "export the private key" can offer.
	HasPrivateKey bool
	ExpiresAt     sql.NullTime
	FirstUsedAt   sql.NullTime
}

// KeyringState is the keyring row's view: whether one stands, what root it
// hangs off, and the keys under it.
type KeyringState struct {
	HasKeyring bool
	// Root is the user row's keyring_root, 'passphrase' or 'password'.
	Root string
	// Keys are the address keys, the generated and the imported, in the order
	// the screen wants them.
	Keys []KeyringKey
}

// KeyringState reads one person's keyring as the screen draws it. No keyring
// is not an error: it is the answer the setup card shows.
func (s *Store) KeyringState(ctx context.Context, userID int32) (KeyringState, error) {
	var state KeyringState

	var root sql.NullString
	err := s.pool.QueryRow(ctx, `SELECT keyring_root FROM "user" WHERE id = $1`, userID).Scan(&root)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return state, nil
		}
		return state, fmt.Errorf("read the keyring root: %w", err)
	}
	state.Root = root.String

	var count int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM user_key WHERE usr_id = $1 AND status = 'active'`, userID).Scan(&count); err != nil {
		return state, fmt.Errorf("count the keyring: %w", err)
	}
	state.HasKeyring = count > 0

	rows, err := s.pool.Query(ctx, `
		SELECT ak.id, ak.fingerprint, ak.origin, ak.status, ak.public_key,
		       (ak.private_key <> ''), ak.expires_at, ak.first_used_at,
		       COALESCE(array_agg(akb.email) FILTER (WHERE akb.email IS NOT NULL), '{}')
		FROM address_key ak
		LEFT JOIN address_key_binding akb ON akb.address_key_id = ak.id
		WHERE ak.usr_id = $1
		GROUP BY ak.id
		ORDER BY ak.created_at, ak.id`, userID)
	if err != nil {
		return state, fmt.Errorf("read the keys: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var key KeyringKey
		if err := rows.Scan(&key.ID, &key.Fingerprint, &key.Origin, &key.Status,
			&key.PublicKey, &key.HasPrivateKey, &key.ExpiresAt, &key.FirstUsedAt, &key.Addresses); err != nil {
			return state, fmt.Errorf("read a key: %w", err)
		}
		state.Keys = append(state.Keys, key)
	}
	return state, rows.Err()
}

// OwnedAddresses is where a key may be bound: every address of every account,
// lower-cased, that is an address at all. An IMAP login name is not, the
// reference's rule, so a username that is not shaped like an address stays
// out.
func (s *Store) OwnedAddresses(ctx context.Context, userID int32) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT lower(email) FROM account WHERE usr_id = $1 AND email IS NOT NULL AND email <> ''`, userID)
	if err != nil {
		return nil, fmt.Errorf("list the addresses: %w", err)
	}
	defer rows.Close()

	var out []string
	seen := map[string]bool{}
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return nil, err
		}
		if !seen[address] {
			seen[address] = true
			out = append(out, address)
		}
	}
	return out, rows.Err()
}

// CreateKeyring generates the keyring for one person: a keypair for their
// primary address, its keys under their passphrase, and the passphrase root
// itself, all in one transaction. The passphrase is the root the keyring
// hangs off (KeyringRoot, the frozen user column), and it is stretched with
// the salt and count stored on the user row, so an unlock later knows how to
// open the same root.
//
// It answers the generated key's fingerprint and public half, the two a screen
// may show. The private half is not an answer: it is sealed in the database
// and opens only with the passphrase.
func (s *Store) CreateKeyring(ctx context.Context, userID int32, passphrase string) (string, string, error) {
	if passphrase == "" {
		return "", "", errors.New("the keyring needs a passphrase")
	}
	addresses, err := s.OwnedAddresses(ctx, userID)
	if err != nil {
		return "", "", err
	}
	if len(addresses) == 0 {
		return "", "", errors.New("no address to make a key for")
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return "", "", fmt.Errorf("start the keyring: %w", err)
	}
	// The transaction is committed or rolled back, and the flag is what the
	// deferred rollback reads: an early return leaves it unset, and the
	// rollback is the one that answers it. A transaction left open is the
	// connection the pool waits on forever, which is the hang this fixes.
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()

	var active int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM user_key WHERE usr_id = $1 AND status = 'active'`, userID).Scan(&active); err != nil {
		return "", "", fmt.Errorf("check the keyring: %w", err)
	}
	if active > 0 {
		return "", "", ErrKeyringExists
	}

	var salt string
	salt, err = mailcrypto.PassphraseSalt()
	if err != nil {
		return "", "", err
	}
	var rootKey [32]byte
	rootKey, err = mailcrypto.KDFKey(passphrase, salt, mailcrypto.KDFIterations)
	if err != nil {
		return "", "", err
	}

	var generated *mailcrypto.GeneratedKey
	generated, err = mailcrypto.GenerateKeyPair(addresses[0])
	if err != nil {
		return "", "", err
	}
	// The one seal the keyring stands on: the key's lock, sealed under the
	// passphrase root, the same construction every secret in this database is
	// stored under (internal/enc). The private half is locked with that same
	// lock, so the database holds two things that each need the other, and the
	// passphrase is the only key that opens the pair.
	var seal string
	seal, err = enc.Seal(hex.EncodeToString([]byte(generated.KeyPassphrase)), rootKey)
	if err != nil {
		return "", "", fmt.Errorf("seal the keyring: %w", err)
	}

	var userKeyID int32
	if err := tx.QueryRow(ctx, `
		INSERT INTO user_key (usr_id, wrapped, status, created_at, updated_at)
		VALUES ($1, $2, 'active', now(), now()) RETURNING id`,
		userID, seal).Scan(&userKeyID); err != nil {
		return "", "", fmt.Errorf("write the user key: %w", err)
	}

	var keyID int32
	if err := tx.QueryRow(ctx, `
		INSERT INTO address_key (usr_id, user_key_id, fingerprint, public_key, private_key,
		                         token, origin, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'generated', 'active', now(), now())
		RETURNING id`,
		userID, userKeyID, generated.Fingerprint, generated.PublicKey,
		generated.PrivateKey, seal).Scan(&keyID); err != nil {
		return "", "", fmt.Errorf("write the address key: %w", err)
	}

	for i, address := range addresses {
		primary := i == 0
		if _, err := tx.Exec(ctx, `
			INSERT INTO address_key_binding (address_key_id, email, is_primary)
			VALUES ($1, $2, $3)`, keyID, address, primary); err != nil {
			return "", "", fmt.Errorf("bind the key to %s: %w", address, err)
		}
	}

	if _, err := tx.Exec(ctx, `
		UPDATE "user" SET keyring_root = 'passphrase', passphrase_salt = $2,
		                   passphrase_iterations = $3, updated_at = now()
		WHERE id = $1`, userID, salt, mailcrypto.KDFIterations); err != nil {
		return "", "", fmt.Errorf("set the passphrase root: %w", err)
	}

	if err = tx.Commit(ctx); err != nil {
		return "", "", fmt.Errorf("commit the keyring: %w", err)
	}
	committed = true
	return generated.Fingerprint, generated.PublicKey, nil
}

// ImportedKey is what ImportKey answers: the key it brought in, its public
// half and its fingerprint, the two a screen may show.
type ImportedKey struct {
	Fingerprint string
	PublicKey   string
	Addresses   []string
}

// ImportKey brings a key the person has into the keyring, under the keyring
// that must already stand. The key's addresses are the ones it names, bound
// beside whatever the keyring holds, and a key that takes the primary binding
// of an address demotes the one it replaces, the reference's rule: one
// primary key per address.
//
// keyringPassphrase is the keyring's own passphrase, the one that governs the
// seals the import makes: the import is a write to the keyring, and a write
// to the keyring needs the keyring's root, which is what the passphrase opens.
// keyPassphrase is the lock that opens the imported key's private half when it
// came locked; it is not the keyring's, and it is not what the import seals
// under.
//
// A private half that came locked is re-locked under a lock the keyring makes
// for it, sealed under the keyring's root, so the stored key and the stored
// lock always agree, and the lock that opened it is not the one that keeps
// it. A public-only key stores an empty private half and an empty lock: it
// can be shown and encrypted to, and it is the answer the import gives when
// the person had only the public half.
func (s *Store) ImportKey(ctx context.Context, userID int32, armored, keyPassphrase, keyringPassphrase string) (ImportedKey, error) {
	fingerprint, addresses, privateArmor, lock, err := mailcrypto.ImportKey(armored, keyPassphrase)
	if err != nil {
		return ImportedKey{}, err
	}
	publicKey, err := mailcrypto.PublicArmorOf(armored)
	if err != nil {
		return ImportedKey{}, err
	}

	// The root the import seals under: the keyring's, read from the user row,
	// and opened with the keyring's passphrase, which is the root, not the key's
	// lock.
	var salt sql.NullString
	var iterations sql.NullInt64
	err = s.pool.QueryRow(ctx, `
		SELECT passphrase_salt, passphrase_iterations FROM "user" WHERE id = $1`, userID).
		Scan(&salt, &iterations)
	if err != nil {
		return ImportedKey{}, fmt.Errorf("read the keyring root: %w", err)
	}
	if !salt.Valid {
		return ImportedKey{}, ErrNoKeyring
	}
	rootKey, err := mailcrypto.KDFKey(keyringPassphrase, salt.String, int(iterations.Int64))
	if err != nil {
		return ImportedKey{}, ErrWrongPassphrase
	}

	// The seal the import's lock is stored under: the keyring's root, the same
	// construction CreateKeyring used, so an unlock that opens one opens the
	// other. A public-only key has no lock to seal, and an empty seal is an
	// empty column, which is the row's way of saying "public only".
	token := ""
	if privateArmor != "" {
		seal, err := enc.Seal(hex.EncodeToString([]byte(lock)), rootKey)
		if err != nil {
			return ImportedKey{}, fmt.Errorf("seal the import's lock: %w", err)
		}
		token = seal
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ImportedKey{}, fmt.Errorf("start the import: %w", err)
	}
	// The transaction is committed or rolled back, and the flag is what the
	// deferred rollback reads: an early return leaves it unset, and the
	// rollback is the one that answers it. A transaction that is left open is
	// the connection the pool waits on forever, which is the hang this fixes.
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()

	// A fingerprint the keyring already holds is the key the reference refuses:
	// one key per fingerprint, a second would be two keys claiming one address.
	var held int
	err = tx.QueryRow(ctx, `
		SELECT count(*) FROM address_key WHERE usr_id = $1 AND fingerprint = $2`,
		userID, fingerprint).Scan(&held)
	if err != nil {
		return ImportedKey{}, fmt.Errorf("check the fingerprint: %w", err)
	}
	if held > 0 {
		err = fmt.Errorf("a key with that fingerprint is already on this keyring")
		return ImportedKey{}, err
	}

	var userKeyID int32
	err = tx.QueryRow(ctx, `
		SELECT id FROM user_key WHERE usr_id = $1 AND status = 'active' ORDER BY id LIMIT 1`,
		userID).Scan(&userKeyID)
	if errors.Is(err, pgx.ErrNoRows) {
		err = ErrNoKeyring
		return ImportedKey{}, err
	}
	if err != nil {
		return ImportedKey{}, fmt.Errorf("find the active user key: %w", err)
	}

	var keyID int32
	err = tx.QueryRow(ctx, `
		INSERT INTO address_key (usr_id, user_key_id, fingerprint, public_key, private_key,
		                         token, origin, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, 'imported', 'active', now(), now())
		RETURNING id`,
		userID, userKeyID, fingerprint, publicKey,
		privateArmor, token).Scan(&keyID)
	if err != nil {
		return ImportedKey{}, fmt.Errorf("write the imported key: %w", err)
	}

	// The bindings: the addresses the key names that the person owns, and the
	// one they own when it names none they do: the key is theirs to use, and
	// the primary binding is where the keyring points it.
	bound, err := s.bindImportedKey(ctx, tx, userID, keyID, addresses)
	if err != nil {
		return ImportedKey{}, err
	}
	if !bound {
		var owned []string
		owned, err = s.OwnedAddresses(ctx, userID)
		if err != nil {
			return ImportedKey{}, err
		}
		if len(owned) == 0 {
			err = errors.New("no address to bind the key to")
			return ImportedKey{}, err
		}
		err = s.bindAddress(ctx, tx, keyID, owned[0], true)
		if err != nil {
			return ImportedKey{}, err
		}
	}

	err = tx.Commit(ctx)
	if err != nil {
		return ImportedKey{}, fmt.Errorf("commit the import: %w", err)
	}
	committed = true
	return ImportedKey{Fingerprint: fingerprint, PublicKey: publicKey, Addresses: addresses}, nil
}

// bindImportedKey binds the addresses the key names that the person owns, and
// answers whether any of them bound: the fallback to an owned address is the
// caller's, and it needs to know the key did not bind to one it named.
func (s *Store) bindImportedKey(ctx context.Context, tx pgx.Tx, userID, keyID int32, named []string) (bool, error) {
	bound := false
	for _, address := range named {
		owned, err := s.addressOwned(ctx, tx, userID, address)
		if err != nil {
			return false, err
		}
		if !owned {
			continue
		}
		primary := !bound
		if err := s.bindAddress(ctx, tx, keyID, address, primary); err != nil {
			return false, err
		}
		bound = true
	}
	return bound, nil
}

// addressOwned reports whether one address is one of the person's, the check a
// binding must pass: a key bound to an address the person does not own is a
// key that signs mail that is not theirs.
func (s *Store) addressOwned(ctx context.Context, tx pgx.Tx, userID int32, address string) (bool, error) {
	var n int
	err := tx.QueryRow(ctx, `
		SELECT count(*) FROM account WHERE usr_id = $1 AND lower(email) = lower($2)`,
		userID, address).Scan(&n)
	if err != nil {
		return false, err
	}
	return n > 0, nil
}

// bindAddress sets one binding and, when it is the primary, demotes the one it
// takes the place of: two primaries for one address is the state the reference
// refuses.
func (s *Store) bindAddress(ctx context.Context, tx pgx.Tx, keyID int32, address string, primary bool) error {
	if primary {
		if _, err := tx.Exec(ctx, `
			UPDATE address_key_binding SET is_primary = false
			WHERE address_key_id <> $1 AND email = lower($2)`, keyID, address); err != nil {
			return fmt.Errorf("demote the old primary: %w", err)
		}
	}
	var id int32
	err := tx.QueryRow(ctx, `
		SELECT id FROM address_key_binding WHERE address_key_id = $1 AND email = lower($2)`,
		keyID, address).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		if _, err := tx.Exec(ctx, `
			INSERT INTO address_key_binding (address_key_id, email, is_primary)
			VALUES ($1, lower($2), $3)`, keyID, address, primary); err != nil {
			return fmt.Errorf("bind %s: %w", address, err)
		}
		return nil
	}
	if err != nil {
		return fmt.Errorf("find the binding for %s: %w", address, err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE address_key_binding SET is_primary = $2 WHERE id = $1`, id, primary); err != nil {
		return fmt.Errorf("set the binding for %s: %w", address, err)
	}
	return nil
}

// UnlockKeyring opens one person's keyring with their passphrase, the
// reference's unlock: the passphrase stretches to the root, the root opens the
// seals, and the seals open the keys. It answers the opened keys, their
// private halves out of the database and open, so the keyring can hold them in
// the session. A passphrase that does not open the root is the refusal, and
// the keyring stays shut, which is the state it was in.
func (s *Store) UnlockKeyring(ctx context.Context, userID int32, passphrase string) ([]mailcrypto.UnlockedKey, error) {
	var salt sql.NullString
	var iterations sql.NullInt64
	err := s.pool.QueryRow(ctx, `
		SELECT passphrase_salt, passphrase_iterations FROM "user" WHERE id = $1`, userID).
		Scan(&salt, &iterations)
	if err != nil {
		return nil, fmt.Errorf("read the keyring root: %w", err)
	}
	if !salt.Valid {
		return nil, ErrNoKeyring
	}

	rootKey, err := mailcrypto.KDFKey(passphrase, salt.String, int(iterations.Int64))
	if err != nil {
		return nil, ErrWrongPassphrase
	}

	rows, err := s.pool.Query(ctx, `
		SELECT ak.fingerprint, ak.public_key, ak.private_key, ak.token,
		       COALESCE(array_agg(akb.email) FILTER (WHERE akb.email IS NOT NULL), '{}')
		FROM address_key ak
		JOIN user_key uk ON uk.id = ak.user_key_id
		LEFT JOIN address_key_binding akb ON akb.address_key_id = ak.id
		WHERE ak.usr_id = $1 AND uk.status = 'active' AND ak.status = 'active'
		GROUP BY ak.id
		ORDER BY ak.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("read the keys: %w", err)
	}
	defer rows.Close()

	var out []mailcrypto.UnlockedKey
	for rows.Next() {
		var key mailcrypto.UnlockedKey
		var token string
		if err := rows.Scan(&key.Fingerprint, &key.PublicKey, &key.PrivateKey, &token, &key.Addresses); err != nil {
			return nil, fmt.Errorf("read a key: %w", err)
		}
		if key.PrivateKey != "" {
			// The lock is the seal the keyring made under its root, and the root
			// is the passphrase just stretched: one that does not open it is the
			// passphrase the refusal is built for.
			if token == "" {
				// A key with no lock and a private half is the state the keyring
				// never writes: the refusal is the store's, not the open's.
				return nil, fmt.Errorf("the key %s has no lock to open it", key.Fingerprint)
			}
			lock, err := enc.OpenWithKey(token, rootKey)
			if err != nil {
				return nil, ErrWrongPassphrase
			}
			decoded, err := hex.DecodeString(lock)
			if err != nil {
				return nil, fmt.Errorf("read the key's lock: %w", err)
			}
			key.KeyPassphrase = string(decoded)
		}
		out = append(out, key)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, ErrNoKeyring
	}
	return out, nil
}

// The contact keys: one recipient's public key and the policy that goes with
// it, the per-recipient half of the write path.

// ContactKey is one recipient's row, as the screen draws it: the key, its
// state, and the three policy fields the send path settles against.
type ContactKey struct {
	ID          int32
	Email       string
	Fingerprint string
	Origin      string
	Status      string
	Pinned      bool
	// Encrypt and Sign are the per-recipient policy, each 'auto', 'always' or
	// 'never'. Scheme is how the wrap goes, 'pgp-mime' or 'pgp-inline'.
	Encrypt   string
	Sign      string
	Scheme    string
	ExpiresAt sql.NullTime
	FirstSeen sql.NullTime
}

// contactKeyRow reads one contact key row into the view the screen draws.
func (s *Store) contactKeyRow(ctx context.Context, q string, args ...interface{}) (ContactKey, error) {
	var key ContactKey
	err := s.pool.QueryRow(ctx, q, args...).
		Scan(&key.ID, &key.Email, &key.Fingerprint, &key.Origin, &key.Status, &key.Pinned,
			&key.Encrypt, &key.Sign, &key.Scheme, &key.ExpiresAt, &key.FirstSeen)
	return key, err
}

// ContactKeys lists one person's recipients' keys, the contact-keys card and
// the send path's source, in the order the screen wants.
func (s *Store) ContactKeys(ctx context.Context, userID int32) ([]ContactKey, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, email, fingerprint, origin, status, pinned, encrypt, sign, scheme,
		       expires_at, first_seen_at
		FROM contact_key WHERE usr_id = $1 ORDER BY email, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list the contact keys: %w", err)
	}
	defer rows.Close()

	var out []ContactKey
	for rows.Next() {
		var key ContactKey
		if err := rows.Scan(&key.ID, &key.Email, &key.Fingerprint, &key.Origin, &key.Status,
			&key.Pinned, &key.Encrypt, &key.Sign, &key.Scheme, &key.ExpiresAt, &key.FirstSeen); err != nil {
			return nil, fmt.Errorf("read a contact key: %w", err)
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// ImportContactKey brings one recipient's public key in, the contact-keys card
// import: a row the person adds by hand, which is the 'manual' origin. A key
// the person already holds for the address is refreshed, not doubled, and its
// policy fields keep whatever the person set: an import is a key, not a
// policy.
func (s *Store) ImportContactKey(ctx context.Context, userID int32, email, publicKey string) (ContactKey, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	if email == "" {
		return ContactKey{}, errors.New("the key needs an address")
	}
	fingerprint, err := mailcrypto.FingerprintOf(publicKey)
	if err != nil {
		return ContactKey{}, err
	}
	// The public half is what the row keeps, the form the column wants: a
	// private half in a contact row would be a key the person does not own, the
	// import's refusal.
	publicOnly, err := mailcrypto.PublicArmorOf(publicKey)
	if err != nil {
		return ContactKey{}, err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return ContactKey{}, fmt.Errorf("start the import: %w", err)
	}
	// The transaction is committed or rolled back, and the flag is what the
	// deferred rollback reads: an early return leaves it unset, and the
	// rollback is the one that answers it. A transaction that is left open is
	// the connection the pool waits on forever, which is the hang this fixes.
	committed := false
	defer func() {
		if !committed {
			_ = tx.Rollback(ctx)
		}
	}()

	var id int32
	err = tx.QueryRow(ctx, `
		SELECT id FROM contact_key WHERE usr_id = $1 AND lower(email) = lower($2)`,
		userID, email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.QueryRow(ctx, `
			INSERT INTO contact_key (usr_id, email, fingerprint, public_key, origin, status,
			                         pinned, first_seen_at, last_seen_at,
			                         encrypt, sign, scheme, created_at, updated_at)
			VALUES ($1, lower($2), $3, $4, 'manual', 'current', false, now(), now(),
			                       'auto', 'auto', 'pgp-mime', now(), now())
		RETURNING id`,
			userID, email, fingerprint, publicOnly).Scan(&id); err != nil {
			err = fmt.Errorf("write the contact key: %w", err)
			return ContactKey{}, err
		}
		err = nil
	} else if err != nil {
		return ContactKey{}, fmt.Errorf("find the contact key: %w", err)
	}
	if id > 0 {
		_, err = tx.Exec(ctx, `
			UPDATE contact_key SET public_key = $3, fingerprint = $4, status = 'current',
			                       last_seen_at = now(), updated_at = now()
			WHERE id = $1 AND usr_id = $2`, id, userID, publicOnly, fingerprint)
		if err != nil {
			return ContactKey{}, fmt.Errorf("refresh the contact key: %w", err)
		}
	}

	err = tx.Commit(ctx)
	if err != nil {
		return ContactKey{}, fmt.Errorf("commit the import: %w", err)
	}
	committed = true

	key, err := s.contactKeyRow(ctx, `
		SELECT id, email, fingerprint, origin, status, pinned, encrypt, sign, scheme,
		       expires_at, first_seen_at
		FROM contact_key WHERE id = $1`, id)
	if err != nil {
		return ContactKey{}, fmt.Errorf("read the contact key: %w", err)
	}
	return key, nil
}

// SetContactPolicy writes the per-recipient policy: what to do about
// encrypting and signing mail to one recipient, and how to wrap it. The three
// fields are the frozen columns' vocabulary, and a value outside it is the
// screen's error, not a row's.
func (s *Store) SetContactPolicy(ctx context.Context, userID int32, email, encrypt, sign, scheme string) (ContactKey, error) {
	email = strings.ToLower(strings.TrimSpace(email))
	pol, err := validatePolicy(encrypt, sign, scheme)
	if err != nil {
		return ContactKey{}, err
	}

	var id int32
	err = s.pool.QueryRow(ctx, `
		SELECT id FROM contact_key WHERE usr_id = $1 AND lower(email) = lower($2)`,
		userID, email).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return ContactKey{}, ErrNoContactKey
	}
	if err != nil {
		return ContactKey{}, fmt.Errorf("find the contact key: %w", err)
	}

	if _, err := s.pool.Exec(ctx, `
		UPDATE contact_key SET encrypt = $3, sign = $4, scheme = $5, updated_at = now()
		WHERE id = $1 AND usr_id = $2`, id, userID, pol.Encrypt, pol.Sign, string(pol.Scheme)); err != nil {
		return ContactKey{}, fmt.Errorf("write the policy: %w", err)
	}

	key, err := s.contactKeyRow(ctx, `
		SELECT id, email, fingerprint, origin, status, pinned, encrypt, sign, scheme,
		       expires_at, first_seen_at
		FROM contact_key WHERE id = $1`, id)
	if err != nil {
		return ContactKey{}, fmt.Errorf("read the contact key: %w", err)
	}
	return key, nil
}

// RemoveContactKey takes one recipient's key and its policy with it: the row
// is the only place the policy lives, and a policy with no key is a setting
// for nothing.
func (s *Store) RemoveContactKey(ctx context.Context, userID int32, email string) error {
	email = strings.ToLower(strings.TrimSpace(email))
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM contact_key WHERE usr_id = $1 AND lower(email) = lower($2)`,
		userID, email)
	if err != nil {
		return fmt.Errorf("remove the contact key: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoContactKey
	}
	return nil
}

// SendKeyPolicies settles the send path's question for one batch of
// recipients: each one's policy, and whether the person has a key to encrypt
// to. The policy and the key are two different things, and the split is the
// reference's: the policy is what the person set, which lives on the
// recipient's key row whatever state the key is in, and the key is the one
// plMail may actually use, which is the current contact key or the recipient's
// own active key. A recipient whose key is changed, waiting to be accepted, is
// a policy that stands and a key that is not usable yet, and that is the send
// the always's refusal is built for, not a clear it slips through.
func (s *Store) SendKeyPolicies(ctx context.Context, userID int32, recipients []string) (map[string]mailcrypto.Policy, map[string]bool, error) {
	clean := uniqueAddresses(recipients)
	if len(clean) == 0 {
		return map[string]mailcrypto.Policy{}, map[string]bool{}, nil
	}

	policies := make(map[string]mailcrypto.Policy, len(clean))
	hasKey := make(map[string]bool, len(clean))

	// The policy: the newest row the recipient has, whatever its state, because
	// the policy is the setting the person made and outlives one key's state.
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT ON (lower(email)) lower(email), encrypt, sign, scheme
		FROM contact_key
		WHERE usr_id = $1 AND lower(email) = ANY($2)
		ORDER BY lower(email), updated_at DESC, id DESC`,
		userID, clean)
	if err != nil {
		return nil, nil, fmt.Errorf("read the policies: %w", err)
	}
	for rows.Next() {
		var email, enc, sign, scheme string
		if err := rows.Scan(&email, &enc, &sign, &scheme); err != nil {
			return nil, nil, fmt.Errorf("read a policy: %w", err)
		}
		policies[email] = mailcrypto.Policy{
			Encrypt: enc,
			Sign:    sign,
			Scheme:  mailcrypto.PgpScheme(scheme),
		}
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	rows.Close()

	// The key: the usable half, the current contact keys, and the recipients'
	// own active keys, the two places a key for an address may stand.
	usable, err := s.pool.Query(ctx, `
		SELECT lower(email) FROM contact_key
		WHERE usr_id = $1 AND status = 'current' AND lower(email) = ANY($2)
		UNION
		SELECT lower(akb.email) FROM address_key ak
		JOIN address_key_binding akb ON akb.address_key_id = ak.id
		WHERE ak.usr_id = $1 AND ak.status = 'active' AND lower(akb.email) = ANY($2)`,
		userID, clean)
	if err != nil {
		return nil, nil, fmt.Errorf("read the usable keys: %w", err)
	}
	for usable.Next() {
		var address string
		if err := usable.Scan(&address); err != nil {
			return nil, nil, fmt.Errorf("read a usable key: %w", err)
		}
		hasKey[address] = true
	}
	if err := usable.Err(); err != nil {
		return nil, nil, err
	}
	usable.Close()

	// A recipient with no policy of their own gets the default, which is the
	// frozen column's default: auto over auto in PGP/MIME. The default is the
	// answer for a recipient plMail has no key for, and the auto's fallback is
	// the clear, which is what the recipient gets.
	for _, email := range clean {
		if _, ok := policies[email]; !ok {
			policies[email] = mailcrypto.DefaultPolicy
		}
	}
	return policies, hasKey, nil
}

// RecipientKeys answers the public keys the send path encrypts to, for one
// batch of recipients: the current contact keys and the recipients' own active
// keys, the two places a key for an address lives.
func (s *Store) RecipientKeys(ctx context.Context, userID int32, recipients []string) ([]mailcrypto.Key, error) {
	clean := uniqueAddresses(recipients)
	if len(clean) == 0 {
		return nil, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT email, public_key FROM contact_key
		WHERE usr_id = $1 AND status = 'current' AND lower(email) = ANY($2)
		UNION ALL
		SELECT lower(akb.email), ak.public_key
		FROM address_key ak
		JOIN address_key_binding akb ON akb.address_key_id = ak.id
		WHERE ak.usr_id = $1 AND ak.status = 'active' AND lower(akb.email) = ANY($2)`,
		userID, clean)
	if err != nil {
		return nil, fmt.Errorf("read the recipient keys: %w", err)
	}
	defer rows.Close()

	var out []mailcrypto.Key
	for rows.Next() {
		var key mailcrypto.Key
		if err := rows.Scan(&key.Address, &key.PublicKey); err != nil {
			return nil, fmt.Errorf("read a recipient key: %w", err)
		}
		out = append(out, key)
	}
	return out, rows.Err()
}

// UserIDForAccount is the account's owner, the row the keyring and the
// contact keys hang on. A send path that seals mail needs the owner, not the
// account, because the keyring is the person's.
func (s *Store) UserIDForAccount(ctx context.Context, accountID int32) (int32, error) {
	var userID int32
	err := s.pool.QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, accountID).Scan(&userID)
	if err != nil {
		return 0, fmt.Errorf("read the account's owner: %w", err)
	}
	return userID, nil
}

// uniqueAddresses is the recipients, deduplicated and lower-cased, the form
// the policy and key maps are keyed on.
func uniqueAddresses(recipients []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(recipients))
	for _, raw := range recipients {
		email := strings.ToLower(strings.TrimSpace(raw))
		if email == "" || seen[email] {
			continue
		}
		seen[email] = true
		out = append(out, email)
	}
	return out
}

// validatePolicy keeps a policy write to the column's vocabulary: an empty
// field is the default, and a value outside the three is the screen's error,
// which is answered before it reaches a row.
func validatePolicy(encrypt, sign, scheme string) (mailcrypto.Policy, error) {
	pol := mailcrypto.Policy{
		Encrypt: encrypt,
		Sign:    sign,
		Scheme:  mailcrypto.PgpScheme(scheme),
	}
	if pol.Encrypt == "" {
		pol.Encrypt = mailcrypto.PolicyAuto
	}
	if pol.Sign == "" {
		pol.Sign = mailcrypto.PolicyAuto
	}
	if pol.Scheme == "" {
		pol.Scheme = mailcrypto.DefaultPolicy.Scheme
	}
	if !validPolicyValue(pol.Encrypt) || !validPolicyValue(pol.Sign) {
		return pol, fmt.Errorf("the policy must be %q, %q or %q",
			mailcrypto.PolicyAuto, mailcrypto.PolicyAlways, mailcrypto.PolicyNever)
	}
	if pol.Scheme != mailcrypto.SchemeMime && pol.Scheme != mailcrypto.SchemeInline {
		return pol, fmt.Errorf("the scheme must be %q or %q", mailcrypto.SchemeMime, mailcrypto.SchemeInline)
	}
	return pol, nil
}

// validPolicyValue is one of the three policy values, nothing else.
func validPolicyValue(v string) bool {
	return v == mailcrypto.PolicyAuto || v == mailcrypto.PolicyAlways || v == mailcrypto.PolicyNever
}
