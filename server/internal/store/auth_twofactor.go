package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// This file is the second factor's column on the "user" row: the sealed secret, the
// confirmation, the recovery codes and the last time step a code was spent on. The
// code arithmetic, the sealing and the rules live in internal/auth.

// totpLastStepKey is the settings key that holds the last time step a code from
// the account's secret was spent on.
//
// The frozen schema has totp_secret, totp_confirmed_at and backup_codes, but no
// column for this, and it is what makes a code single use. It goes in the settings
// bag, which is the column for "worth remembering, no column of its own" (User.php,
// $settings); the reference writes that bag one key at a time (setSetting), so this
// key survives a write from the PHP side.
const totpLastStepKey = "totp.last_step"

// TwoFactorRow is the second-factor state one account carries. Secret is sealed
// with APP_ENCRYPTION_KEY and nil means no enrolment; Codes are digests, never the
// codes themselves.
type TwoFactorRow struct {
	Email       string
	Secret      *string
	ConfirmedAt *time.Time
	Codes       []string
	LastStep    int64
}

// twoFactorSelect reads that state. The step is read as a number only when it is
// one: a settings bag edited by hand must not turn every login into a 500.
const twoFactorSelect = `
	SELECT email, totp_secret, totp_confirmed_at, COALESCE(backup_codes, '[]'::jsonb),
	       CASE WHEN (settings->>'` + totpLastStepKey + `') ~ '^[0-9]+$'
	            THEN (settings->>'` + totpLastStepKey + `')::bigint ELSE 0 END
	FROM "user"
	WHERE id = $1 AND deleted_at IS NULL`

// TwoFactorState reads one account's second factor. A row that is gone is
// ErrNoUser.
func (s *Store) TwoFactorState(ctx context.Context, userID int32) (TwoFactorRow, error) {
	var row TwoFactorRow
	err := s.pool.QueryRow(ctx, twoFactorSelect, userID).
		Scan(&row.Email, &row.Secret, &row.ConfirmedAt, &row.Codes, &row.LastStep)
	if errors.Is(err, pgx.ErrNoRows) {
		return TwoFactorRow{}, ErrNoUser
	}
	if err != nil {
		return TwoFactorRow{}, fmt.Errorf("read the second factor of user %d: %w", userID, err)
	}
	return row, nil
}

// StageTwoFactor stores a new secret and clears the confirmation, so the factor is
// off until a code proves the secret. The step counter goes back to zero with the
// secret it counts.
func (s *Store) StageTwoFactor(ctx context.Context, userID int32, sealedSecret string) error {
	if _, err := s.pool.Exec(ctx, `
		UPDATE "user"
		SET totp_secret = $2,
		    totp_confirmed_at = NULL,
		    settings = jsonb_set(COALESCE(settings, '{}'::jsonb), ARRAY['`+totpLastStepKey+`'], to_jsonb(0::bigint), true)
		WHERE id = $1`, userID, sealedSecret); err != nil {
		return fmt.Errorf("stage a second factor for user %d: %w", userID, err)
	}
	return nil
}

// ConfirmTwoFactor switches the staged secret on and writes the recovery codes. The
// sealed secret is in the WHERE, so a second panel that got as far as staging
// another secret is not confirmed by a code minted from the first one. It answers
// false when the row no longer carries that secret.
func (s *Store) ConfirmTwoFactor(ctx context.Context, userID int32, sealedSecret, codesJSON string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE "user"
		SET totp_confirmed_at = now(), backup_codes = $3::jsonb
		WHERE id = $1 AND totp_secret = $2`, userID, sealedSecret, codesJSON)
	if err != nil {
		return false, fmt.Errorf("confirm the second factor of user %d: %w", userID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// ClearTwoFactor turns the second step off: the secret, its confirmation, its
// recovery codes and its step counter all go together. It answers false when the
// account had no confirmed factor to remove.
func (s *Store) ClearTwoFactor(ctx context.Context, userID int32) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE "user"
		SET totp_secret = NULL,
		    totp_confirmed_at = NULL,
		    backup_codes = '[]'::jsonb,
		    settings = COALESCE(settings, '{}'::jsonb) - '`+totpLastStepKey+`',
		    updated_at = now()
		WHERE id = $1 AND totp_confirmed_at IS NOT NULL`, userID)
	if err != nil {
		return false, fmt.Errorf("disable the second factor of user %d: %w", userID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// SpendTOTPStep records that a code for this step has been used, and answers false
// when it already was.
//
// One statement, so two logins racing on the same code cannot both win: the UPDATE
// matches only a row whose recorded step is lower, and a second request finds it
// equal and changes nothing.
func (s *Store) SpendTOTPStep(ctx context.Context, userID int32, step int64) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE "user"
		SET settings = jsonb_set(settings, ARRAY['`+totpLastStepKey+`'], to_jsonb($2::bigint), true)
		WHERE id = $1
		  AND CASE WHEN (settings->>'`+totpLastStepKey+`') ~ '^[0-9]+$'
		           THEN (settings->>'`+totpLastStepKey+`')::bigint ELSE 0 END < $2::bigint`,
		userID, step)
	if err != nil {
		return false, fmt.Errorf("record the used code of user %d: %w", userID, err)
	}
	return tag.RowsAffected() == 1, nil
}

// SpendRecoveryCode removes one digest from the row, and answers false when it is
// already gone. The removal is the whole of "works once", and doing it in the
// UPDATE's WHERE means a code presented twice at the same moment is accepted once.
func (s *Store) SpendRecoveryCode(ctx context.Context, userID int32, digest string) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE "user"
		SET backup_codes = COALESCE(backup_codes, '[]'::jsonb) - $2
		WHERE id = $1 AND COALESCE(backup_codes, '[]'::jsonb) ? $2`, userID, digest)
	if err != nil {
		return false, fmt.Errorf("spend a recovery code of user %d: %w", userID, err)
	}
	return tag.RowsAffected() == 1, nil
}
