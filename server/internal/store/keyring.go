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
