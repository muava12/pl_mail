package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/mailcrypto"
)

// ErrNoContactKey is the policy write's answer when the recipient has no key
// row yet: a policy with no key on it is a setting for nothing.
var ErrNoContactKey = errors.New("no key for that contact yet")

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
	email = normalizeAddress(email)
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
	email = normalizeAddress(email)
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
	email = normalizeAddress(email)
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
