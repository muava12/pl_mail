// Settings → Security (#133): a password change from the screen, for the person
// who is already signed in.
//
// ResetPassword is the operator's way back into an installation whose password is
// lost, and it asks for nothing. This one is the signed-in person's own change,
// so it asks for the password it is replacing first: a browser left open on a desk
// must not be able to hand the account to whoever walks past it.
//
// The same design as set-password ends the sessions. A cookie carries a print of
// the password hash it was minted for (Session.Password, see Sessions.Match), so a
// new hash stops every cookie minted for the old one from answering, with no
// session table and nothing to remember. The route re-signs the browser that asked,
// which is what leaves every *other* session ended.
//
// Nothing else is re-sealed. The IMAP and SMTP passwords and the TOTP secret are
// sealed with APP_ENCRYPTION_KEY, which has nothing to do with the login password,
// so a password change has no reason to touch them: the UPDATE names password and
// updated_at, and a row read for another purpose cannot write a NULL over a sealed
// column it never loaded.

package auth

import (
	"context"
	"errors"
	"fmt"
)

// ChangePassword replaces the password of one signed-in person after proving the
// one it replaces, and answers the user with the new hash so the caller can mint
// the session this browser keeps.
func (s *Service) ChangePassword(ctx context.Context, userID int32, currentPassword, nextPassword string) (User, error) {
	if len(nextPassword) < MinPasswordLen {
		return User{}, &BadInput{fmt.Sprintf("Use a password of at least %d characters.", MinPasswordLen)}
	}

	user, err := s.UserByID(ctx, userID)
	if err != nil {
		return User{}, err
	}
	if err := VerifyPassword(user.PasswordHash, currentPassword); err != nil {
		if errors.Is(err, ErrWrongPassword) {
			return User{}, ErrWrongPassword
		}
		// An unreadable hash is a broken row, not a wrong password, and must not
		// read as one.
		return User{}, fmt.Errorf("change the password of user %d: %w", userID, err)
	}

	// Hashed before the write: argon2id is deliberately slow, and a row lock held
	// for its duration would block the session check that is about to follow.
	hash, err := HashPassword(nextPassword)
	if err != nil {
		return User{}, err
	}

	// The row is matched on the hash that was just proved, so two changes racing
	// on one session cannot both land: the second finds a password that is no
	// longer the one it verified, changes nothing, and reads as a wrong current
	// password rather than as a silent overwrite.
	tag, err := s.db.Exec(ctx, `
		UPDATE "user" SET password = $2, updated_at = now()
		WHERE id = $1 AND password = $3 AND deleted_at IS NULL`,
		userID, hash, user.PasswordHash)
	if err != nil {
		return User{}, fmt.Errorf("write the password of user %d: %w", userID, err)
	}
	if tag.RowsAffected() != 1 {
		return User{}, ErrWrongPassword
	}

	user.PasswordHash = hash
	return user, nil
}
