package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// This file is the "user" row and the api_token rows: the queries behind sign-in,
// first-run setup, a password change and the operator's reset. The rules that
// decide what a caller may do with these rows live in internal/auth; here are only
// the statements, so a schema change lands in one package.

// Sentinel errors a caller maps to its own refusal.
var (
	// ErrNoUser is a lookup that named no row: an unknown address, a deleted
	// user, a column that is gone.
	ErrNoUser = errors.New("no such user")
	// ErrNoSuchToken is a revocation of a credential this person does not have,
	// or one already revoked.
	ErrNoSuchToken = errors.New("no such app password")
	// ErrAlreadySetUp is a second attempt at first-run setup: the installation
	// already has an owner.
	ErrAlreadySetUp = errors.New("setup is already done")
)

// setupLockClass is the advisory-lock class that serialises first-run setup. Two
// operators who submit the form at the same moment must not both win.
const setupLockClass int32 = 8302

// UserRow is one row of "user" as sign-in reads it. PasswordHash is the stored PHC
// string, and it is the value a session cookie is bound to; it is empty only where
// the caller asked for no hash.
type UserRow struct {
	ID           int32
	Email        string
	NameFirst    string
	NameLast     string
	PasswordHash string
}

// OwnerInput is the first-run form after the password and the mail password have
// been hashed and sealed: this package stores, it does not hash and it does not
// seal.
type OwnerInput struct {
	Email        string
	PasswordHash string
	NameFirst    string
	NameLast     string
	IMAPEmail    string
	IMAPUser     string
	IMAPHost     string
	IMAPPort     *int
	// SealedIMAPPassword is the account's mail password, already sealed with
	// APP_ENCRYPTION_KEY. Empty stores NULL: a server that wants no password is
	// legitimate.
	SealedIMAPPassword string
}

// Owner creates the first user and their primary account, then answers the user
// so the caller can sign them in. A second call refuses: the installation has an
// owner, and a public form that can add another one would hand out the mailbox.
//
// The whole thing runs under one advisory lock and one transaction, so the check
// and the two inserts cannot be separated by a second request.
func (s *Store) Owner(ctx context.Context, in OwnerInput) (UserRow, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return UserRow{}, fmt.Errorf("begin setup: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, 0)`, setupLockClass); err != nil {
		return UserRow{}, fmt.Errorf("setup lock: %w", err)
	}
	var exists bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "user")`).Scan(&exists); err != nil {
		return UserRow{}, fmt.Errorf("setup status: %w", err)
	}
	if exists {
		return UserRow{}, ErrAlreadySetUp
	}

	var user UserRow
	err = tx.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, $2, $3, $4, now(), now())
		RETURNING id, email, name_first, name_last`,
		in.Email, in.PasswordHash, in.NameFirst, in.NameLast).
		Scan(&user.ID, &user.Email, &user.NameFirst, &user.NameLast)
	if err != nil {
		return UserRow{}, fmt.Errorf("insert user: %w", err)
	}
	// The hash that was just written travels with the user, so the session setup
	// mints is bound to it exactly as a login's is.
	user.PasswordHash = in.PasswordHash

	_, err = tx.Exec(ctx, `
		INSERT INTO account (username, email, auth_type, password, imap_host, imap_port,
		                     created_at, updated_at, usr_id, is_primary, graph_delta_links,
		                     incoming_protocol)
		VALUES ($1, $2, 'password', NULLIF($3, ''), NULLIF($4, ''), $5, now(), now(), $6, true, '{}'::json, 'imap')`,
		in.IMAPUser, in.IMAPEmail, in.SealedIMAPPassword, in.IMAPHost, in.IMAPPort, user.ID)
	if err != nil {
		return UserRow{}, fmt.Errorf("insert account: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return UserRow{}, fmt.Errorf("commit setup: %w", err)
	}
	return user, nil
}

// HasUser reports whether this installation has an owner yet, which is what makes
// the web app offer the setup form.
func (s *Store) HasUser(ctx context.Context) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, `SELECT EXISTS (SELECT 1 FROM "user" WHERE deleted_at IS NULL)`).Scan(&exists)
	if err != nil {
		return false, fmt.Errorf("setup status: %w", err)
	}
	return exists, nil
}

// UserByEmail reads the row a sign-in names. The address is compared
// case-insensitively, because that is the address a person types.
func (s *Store) UserByEmail(ctx context.Context, email string) (UserRow, error) {
	var user UserRow
	err := s.pool.QueryRow(ctx, `
		SELECT id, email, name_first, name_last, password
		FROM "user"
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		LIMIT 1`, strings.TrimSpace(email)).
		Scan(&user.ID, &user.Email, &user.NameFirst, &user.NameLast, &user.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserRow{}, ErrNoUser
	}
	if err != nil {
		return UserRow{}, fmt.Errorf("find user by address: %w", err)
	}
	return user, nil
}

// UserByID reads the row a session names, so a deleted row or a renamed address is
// noticed on the next request instead of at the next login. The hash comes with
// it, because the cookie is only a session while that hash is the one it was
// minted for.
func (s *Store) UserByID(ctx context.Context, id int32) (UserRow, error) {
	var user UserRow
	err := s.pool.QueryRow(ctx, `
		SELECT id, email, name_first, name_last, password FROM "user"
		WHERE id = $1 AND deleted_at IS NULL`, id).
		Scan(&user.ID, &user.Email, &user.NameFirst, &user.NameLast, &user.PasswordHash)
	if errors.Is(err, pgx.ErrNoRows) {
		return UserRow{}, ErrNoUser
	}
	if err != nil {
		return UserRow{}, fmt.Errorf("load user: %w", err)
	}
	return user, nil
}

// StampLogin records that this user signed in.
func (s *Store) StampLogin(ctx context.Context, userID int32) error {
	if _, err := s.pool.Exec(ctx, `UPDATE "user" SET last_login = now() WHERE id = $1`, userID); err != nil {
		return fmt.Errorf("stamp last_login: %w", err)
	}
	return nil
}

// ChangeUserPassword writes a new hash for one user, but only while the row still
// carries the hash the caller verified. It answers false when it did not: two
// changes racing on one session cannot both land, and the second reads as a wrong
// current password rather than as a silent overwrite.
func (s *Store) ChangeUserPassword(ctx context.Context, userID int32, oldHash, newHash string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE "user" SET password = $2, updated_at = now()
		WHERE id = $1 AND password = $3 AND deleted_at IS NULL`,
		userID, newHash, oldHash)
	if err != nil {
		return false, fmt.Errorf("write the password of user %d: %w", userID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// Reset is what one reset wrote: the row's address and how many credentials the old
// password had minted.
type Reset struct {
	UserID  int32
	Email   string
	Revoked int64
}

// ResetPassword gives one user a new password without asking for the old one, and
// ends every credential the old one had minted.
//
// Both writes share one transaction: there is no moment where the new password
// works while the old app passwords still do, or the other way round. The row is
// locked for the duration, so a reset and a sign-in cannot interleave.
func (s *Store) ResetPassword(ctx context.Context, email, newHash string) (Reset, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return Reset{}, fmt.Errorf("begin reset: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out Reset
	err = tx.QueryRow(ctx, `
		SELECT id, email FROM "user"
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		LIMIT 1
		FOR UPDATE`, strings.TrimSpace(email)).Scan(&out.UserID, &out.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reset{}, ErrNoUser
	}
	if err != nil {
		return Reset{}, fmt.Errorf("find user: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE "user" SET password = $2, updated_at = now() WHERE id = $1`,
		out.UserID, newHash); err != nil {
		return Reset{}, fmt.Errorf("write password: %w", err)
	}

	// Every app password of this user, revoked ones left as they were: the row
	// stays with revoked_at set, which is history the Settings screen shows rather
	// than a row that disappears.
	tag, err := tx.Exec(ctx, `
		UPDATE api_token SET revoked_at = now(), updated_at = now()
		WHERE usr_id = $1 AND revoked_at IS NULL`, out.UserID)
	if err != nil {
		return Reset{}, fmt.Errorf("revoke app passwords: %w", err)
	}
	out.Revoked = tag.RowsAffected()

	if err := tx.Commit(ctx); err != nil {
		return Reset{}, fmt.Errorf("commit reset: %w", err)
	}
	return out, nil
}

// AppPasswordRow is one credential of a user as the Settings list reads it. The
// secret is never a row: only its digest and a hint are stored.
type AppPasswordRow struct {
	ID         int32
	Name       string
	Hint       string
	CreatedAt  time.Time
	LastUsedAt *time.Time
	RevokedAt  *time.Time
}

// AppPasswordRows lists every credential of the user, revoked ones included: a
// revocation is history the screen shows, not a row that disappears.
func (s *Store) AppPasswordRows(ctx context.Context, userID int32) ([]AppPasswordRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, hint, created_at, last_used_at, revoked_at
		FROM api_token WHERE usr_id = $1 ORDER BY created_at DESC, id DESC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list app passwords: %w", err)
	}
	defer rows.Close()

	var out []AppPasswordRow
	for rows.Next() {
		var t AppPasswordRow
		if err := rows.Scan(&t.ID, &t.Name, &t.Hint, &t.CreatedAt, &t.LastUsedAt, &t.RevokedAt); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// NewAppPassword is one credential to store: the row's name, the hint the screen
// masks with, and the SHA-256 digest of the secret. The secret itself is never
// passed here, because nothing stores it.
type NewAppPassword struct {
	Name      string
	Hint      string
	TokenHash string
}

// AddAppPassword creates a credential and answers the row, without its secret.
func (s *Store) AddAppPassword(ctx context.Context, userID int32, in NewAppPassword) (AppPasswordRow, error) {
	out := AppPasswordRow{Name: in.Name, Hint: in.Hint}
	err := s.pool.QueryRow(ctx, `
		INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
		VALUES ($1, $2, $3, now(), now(), $4)
		RETURNING id, created_at`, in.Name, in.TokenHash, in.Hint, userID).
		Scan(&out.ID, &out.CreatedAt)
	if err != nil {
		return AppPasswordRow{}, fmt.Errorf("insert app password: %w", err)
	}
	return out, nil
}

// RevokeAppPassword ends one credential of one user. The row stays, with
// revoked_at set: AuthAppPassword refuses a revoked token, and the screen still
// shows what was ended and when. It answers false when the id names no live
// credential of this user.
func (s *Store) RevokeAppPassword(ctx context.Context, userID, id int32) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE api_token SET revoked_at = now(), updated_at = now()
		WHERE id = $1 AND usr_id = $2 AND revoked_at IS NULL`, id, userID)
	if err != nil {
		return false, fmt.Errorf("revoke app password: %w", err)
	}
	return tag.RowsAffected() > 0, nil
}
