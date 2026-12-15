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
