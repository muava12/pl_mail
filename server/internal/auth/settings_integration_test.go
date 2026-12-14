//go:build integration

package auth

import (
	"context"
	"errors"
	"testing"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Settings → Security (#133), against the frozen schema.
//
// The route tests prove the HTTP answers; these prove the rows. Two claims cannot
// be seen from a fake console at all: that reading the state leaves the confirmation
// alone, and that a password change leaves every sealed column exactly as it was.

// Reading the state must not suspend the factor. BeginTwoFactor clears
// totp_confirmed_at on a confirmed account, so a status route built on it would
// turn the second step off the first time the Settings page opened.
func TestIntegrationStatusLeavesTheFactorOn(t *testing.T) {
	ctx := context.Background()
	svc, _, userID, _, codes := enrolledUser(t)

	status, err := svc.TwoFactorStatus(ctx, userID)
	if err != nil {
		t.Fatalf("read the state: %v", err)
	}
	if !status.Enabled || status.RecoveryCodesRemaining != len(codes) {
		t.Fatalf("status = %+v, want on with %d codes", status, len(codes))
	}

	// The proof that nothing was suspended: a password login still needs its code,
	// which is the answer that reads off totp_confirmed_at.
	email := emailOf(t, svc, userID)
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword}); !errors.Is(err, ErrTwoFactorRequired) {
		t.Fatalf("login after reading the state = %v, want ErrTwoFactorRequired", err)
	}
	again, err := svc.TwoFactorStatus(ctx, userID)
	if err != nil || !again.Enabled || again.RecoveryCodesRemaining != len(codes) {
		t.Fatalf("status after a login attempt = %+v, %v", again, err)
	}
}

// Turning it off needs a current code, the code that opens a login cannot be spent
// twice, and a spent recovery code cannot turn the factor off a second time.
func TestIntegrationDisableNeedsAnUnspentCode(t *testing.T) {
	ctx := context.Background()
	svc, _, userID, secret, codes := enrolledUser(t)
	email := emailOf(t, svc, userID)

	if err := svc.DisableTwoFactor(ctx, userID, ""); err == nil {
		t.Fatal("disable without a code was accepted")
	}
	if err := svc.DisableTwoFactor(ctx, userID, wrongCode(t, secret)); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("disable with a wrong code = %v, want ErrWrongCode", err)
	}
	if status, err := svc.TwoFactorStatus(ctx, userID); err != nil || !status.Enabled {
		t.Fatalf("a refused disable changed the state: %+v, %v", status, err)
	}

	// A code spent on a login is spent, so the same six digits must not disable the
	// factor either.
	spent := stepCode(t, secret, 1)
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: spent}); err != nil {
		t.Fatalf("login with the next code: %v", err)
	}
	if err := svc.DisableTwoFactor(ctx, userID, spent); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("disable with a code the login spent = %v, want ErrWrongCode", err)
	}

	// A recovery code proves the same factor, and the one it spends is gone.
	if err := svc.DisableTwoFactor(ctx, userID, codes[0]); err != nil {
		t.Fatalf("disable with a recovery code: %v", err)
	}
	status, err := svc.TwoFactorStatus(ctx, userID)
	if err != nil || status.Enabled || status.RecoveryCodesRemaining != 0 {
		t.Fatalf("status after disable = %+v, %v", status, err)
	}
	if err := svc.DisableTwoFactor(ctx, userID, codes[1]); !errors.Is(err, ErrNoSecondFactor) {
		t.Fatalf("a second disable = %v, want ErrNoSecondFactor", err)
	}

	// The account opens with its password again, which is what "off" means.
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword}); err != nil {
		t.Fatalf("login after disable: %v", err)
	}
}

// A password change writes the password and nothing else: the sealed account
// passwords and the TOTP secret are sealed with APP_ENCRYPTION_KEY, which has
// nothing to do with the login password, so their bytes must be identical after the
// change. The session print moves, which is what ends every earlier cookie.
func TestIntegrationChangePasswordKeepsSealedSecrets(t *testing.T) {
	ctx := context.Background()
	pool := isolatedPool(t)
	userID := seedUser(t, pool, "change-password@plmail.test")
	svc := NewService(store.New(pool))

	account, err := svc.CreateAccount(ctx, userID, AccountInput{
		Label: "Owner", Email: "owner@plmail.test",
		IMAPHost: "mail.plmail.test", IMAPPort: 993, IMAPUser: "owner@plmail.test", IMAPPass: "imap-secret",
		SMTPHost: "mail.plmail.test", SMTPPort: 587, SMTPUser: "owner@plmail.test", SMTPPass: "smtp-secret",
	})
	if err != nil {
		t.Fatalf("add an account: %v", err)
	}
	enrolment, err := svc.BeginTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("begin enrolment: %v", err)
	}
	if _, err := svc.ConfirmTwoFactor(ctx, userID, stepCode(t, enrolment.Secret, 0)); err != nil {
		t.Fatalf("confirm enrolment: %v", err)
	}

	before, err := svc.UserByID(ctx, userID)
	if err != nil {
		t.Fatal(err)
	}
	sealed := func() (accountPassword, smtpPassword, totpSecret string) {
		t.Helper()
		if err := pool.QueryRow(ctx,
			`SELECT password, smtp_password FROM account WHERE id = $1`, account.ID).
			Scan(&accountPassword, &smtpPassword); err != nil {
			t.Fatalf("read the sealed account passwords: %v", err)
		}
		if err := pool.QueryRow(ctx,
			`SELECT COALESCE(totp_secret, '') FROM "user" WHERE id = $1`, userID).
			Scan(&totpSecret); err != nil {
			t.Fatalf("read the sealed totp secret: %v", err)
		}
		return accountPassword, smtpPassword, totpSecret
	}
	accountBefore, smtpBefore, secretBefore := sealed()

	// The refusals first: no current password, the wrong one, and one below the
	// floor the setup form enforces.
	if _, err := svc.ChangePassword(ctx, userID, "", "another horse"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("change with no current password = %v, want ErrWrongPassword", err)
	}
	if _, err := svc.ChangePassword(ctx, userID, "wrong horse", "another horse"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("change with a wrong current password = %v, want ErrWrongPassword", err)
	}
	var short *BadInput
	if _, err := svc.ChangePassword(ctx, userID, loginPassword, "short"); !errors.As(err, &short) {
		t.Fatalf("change to a short password = %v, want BadInput", err)
	}

	changed, err := svc.ChangePassword(ctx, userID, loginPassword, "another horse")
	if err != nil {
		t.Fatalf("change the password: %v", err)
	}
	if PasswordPrint(changed.PasswordHash) == PasswordPrint(before.PasswordHash) {
		t.Fatal("the session print did not move, so every cookie minted before would still answer")
	}

	accountAfter, smtpAfter, secretAfter := sealed()
	if accountAfter != accountBefore || smtpAfter != smtpBefore {
		t.Error("the password change re-sealed an account password")
	}
	if secretAfter != secretBefore || secretAfter == "" {
		t.Error("the password change rewrote the TOTP secret")
	}

	// The new password signs in, the old one does not, and the second factor the
	// account had before the change is still asked for afterwards.
	email := emailOf(t, svc, userID)
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: stepCode(t, enrolment.Secret, 1)}); !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("login with the replaced password = %v, want ErrWrongCredentials", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: "another horse"}); !errors.Is(err, ErrTwoFactorRequired) {
		t.Fatalf("login with the new password = %v, want ErrTwoFactorRequired", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: "another horse", Code: stepCode(t, enrolment.Secret, 1)}); err != nil {
		t.Fatalf("login with the new password and its code: %v", err)
	}
}
