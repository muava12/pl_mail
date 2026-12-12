package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// Reset is what one reset wrote: the row's address and how many credentials the
// old password had minted.
//
// There is no session count. A browser session is a sealed cookie with no row
// behind it, so a reset cannot count the ones it ended; it ends all of them by
// making the password hash they were minted for no longer current (see
// Sessions.Match).
type Reset struct {
	UserID  int32
	Email   string
	Revoked int64
}

// ResetPassword gives one user a new password without asking for the old one,
// the way first-run setup writes the first, and ends every credential that was
// minted with the password being replaced.
//
// It is the operator's way back into an installation whose password is lost. The
// stored hash is one-way, so a forgotten password is replaced, never recovered.
// Both writes share one transaction: there is no moment where the new password
// works while the old app passwords still do, or the other way round.
//
// This is not a route. Nothing reachable from the browser calls it, because a
// form that sets a password without the old one would hand out the mailbox to
// whoever reached it first. It is reached from `plmail set-password`.
func (s *Service) ResetPassword(ctx context.Context, email, password string) (Reset, error) {
	email = strings.TrimSpace(email)
	if email == "" || !strings.Contains(email, "@") {
		return Reset{}, &BadInput{"Pass the address of the user whose password is reset."}
	}
	if len(password) < MinPasswordLen {
		return Reset{}, &BadInput{fmt.Sprintf("Use a password of at least %d characters.", MinPasswordLen)}
	}

	// Hashed before the transaction opens: argon2id is deliberately slow, and a
	// row lock held for its duration would block the login it is about to end.
	hash, err := HashPassword(password)
	if err != nil {
		return Reset{}, err
	}

	tx, err := s.db.Begin(ctx)
	if err != nil {
		return Reset{}, fmt.Errorf("begin reset: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var out Reset
	err = tx.QueryRow(ctx, `
		SELECT id, email FROM "user"
		WHERE lower(email) = lower($1) AND deleted_at IS NULL
		LIMIT 1
		FOR UPDATE`, email).Scan(&out.UserID, &out.Email)
	if errors.Is(err, pgx.ErrNoRows) {
		return Reset{}, ErrNoUser
	}
	if err != nil {
		return Reset{}, fmt.Errorf("find user: %w", err)
	}

	if _, err := tx.Exec(ctx,
		`UPDATE "user" SET password = $2, updated_at = now() WHERE id = $1`,
		out.UserID, hash); err != nil {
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
