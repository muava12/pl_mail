//go:build integration

package auth

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// loginPassword is the password every account in this file is seeded with.
const loginPassword = "correct horse"

// enrolledUser makes one account in a schema of its own and enrols a second
// factor on it, the way the enrolment panel does: a secret, the code that proves
// it, and the recovery codes. It answers the service, the pool, the id, the secret
// and the codes.
//
// The confirmation spends the code for the current step, so a caller that wants to
// log in asks for the *next* step (stepCode).
func enrolledUser(t *testing.T) (svc *Service, pool *pgxpool.Pool, userID int32, secret string, codes []string) {
	t.Helper()
	ctx := context.Background()
	pool = isolatedPool(t)
	userID = seedUser(t, pool, fmt.Sprintf("totp-%d@plmail.test", time.Now().UnixNano()))
	svc = NewService(store.New(pool))

	enrolment, err := svc.BeginTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("begin enrolment: %v", err)
	}
	if len(enrolment.Secret) < 16 || !strings.HasPrefix(enrolment.URL, "otpauth://totp/") {
		t.Fatalf("begin answered secret %q, URL %q", enrolment.Secret, enrolment.URL)
	}

	codes, err = svc.ConfirmTwoFactor(ctx, userID, stepCode(t, enrolment.Secret, 0))
	if err != nil {
		t.Fatalf("confirm enrolment: %v", err)
	}
	return svc, pool, userID, enrolment.Secret, codes
}

// seedUser inserts one person and answers their id. The password is a real hash:
// every test here goes through Login, which verifies it.
func seedUser(t *testing.T, pool *pgxpool.Pool, email string) int32 {
	t.Helper()
	hash, err := HashPassword(loginPassword)
	if err != nil {
		t.Fatal(err)
	}

	var id int32
	err = pool.QueryRow(context.Background(), `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, $2, 'Two', 'Factor', now(), now())
		RETURNING id`, email, hash).Scan(&id)
	if err != nil {
		t.Fatalf("seed user %s: %v", email, err)
	}
	return id
}

// stepCode is the code an authenticator app shows for the time step now+offset.
func stepCode(t *testing.T, secret string, offset int64) string {
	t.Helper()
	code, err := totpCode(secret, stepAt(time.Now())+offset)
	if err != nil {
		t.Fatalf("code for now%+d: %v", offset, err)
	}
	return code
}

// Login on an account with a second factor: the password alone does not open it,
// the wrong code does not open it, and the right one does.
func TestIntegrationLoginNeedsTheSecondFactor(t *testing.T) {
	ctx := context.Background()
	svc, _, userID, secret, _ := enrolledUser(t)
	email := emailOf(t, svc, userID)

	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword}); !errors.Is(err, ErrTwoFactorRequired) {
		t.Fatalf("login with the password alone = %v, want ErrTwoFactorRequired", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: wrongCode(t, secret)}); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("login with a wrong code = %v, want ErrWrongCode", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: "wrong", Code: stepCode(t, secret, 0)}); !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("login with a wrong password and a right code = %v, want ErrWrongCredentials", err)
	}

	user, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: stepCode(t, secret, 1)})
	if err != nil {
		t.Fatalf("login with the right code: %v", err)
	}
	if user.ID != userID || user.PasswordHash == "" {
		t.Fatalf("login answered %+v, want the seeded row with its hash", user)
	}
}

// A code is spent when it opens a login: the same six digits cannot open a second
// one, which is what stops a code read over a shoulder from being replayed inside
// its thirty seconds.
func TestIntegrationLoginSpendsTheCode(t *testing.T) {
	ctx := context.Background()
	svc, _, userID, secret, _ := enrolledUser(t)
	email := emailOf(t, svc, userID)

	// The code that confirmed the enrolment is already spent.
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: stepCode(t, secret, 0)}); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("login with the code the enrolment used = %v, want ErrWrongCode", err)
	}

	next := stepCode(t, secret, 1)
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: next}); err != nil {
		t.Fatalf("login with the next code: %v", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: next}); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("login with the same code again = %v, want ErrWrongCode", err)
	}
}

// A recovery code is the way in when the phone is gone, and it works once.
func TestIntegrationRecoveryCodeWorksOnce(t *testing.T) {
	ctx := context.Background()
	svc, pool, userID, _, codes := enrolledUser(t)
	email := emailOf(t, svc, userID)

	if len(codes) != recoveryCodeCount {
		t.Fatalf("%d recovery codes, want %d", len(codes), recoveryCodeCount)
	}

	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: codes[0]}); err != nil {
		t.Fatalf("login with a recovery code: %v", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: codes[0]}); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("login with the same recovery code again = %v, want ErrWrongCode", err)
	}

	var left int
	if err := pool.QueryRow(ctx, `SELECT jsonb_array_length(backup_codes) FROM "user" WHERE id = $1`, userID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != recoveryCodeCount-1 {
		t.Fatalf("%d recovery codes left, want %d", left, recoveryCodeCount-1)
	}

	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: codes[1]}); err != nil {
		t.Fatalf("login with another recovery code: %v", err)
	}
}

// An app password is the way a mail client signs in, and it is not the browser: it
// carries no second factor and must not need one. It is also how a person whose
// phone is gone keeps reading mail.
func TestIntegrationAppPasswordBypassesSecondFactor(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	svc := NewService(st)
	email := fmt.Sprintf("totp-app-pass-%d@plmail.test", time.Now().UnixNano())
	userID := seedUser(t, st.DB(), email)
	t.Cleanup(func() {
		_, _ = st.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	enrolment, err := svc.BeginTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("begin enrolment: %v", err)
	}
	if _, err := svc.ConfirmTwoFactor(ctx, userID, stepCode(t, enrolment.Secret, 0)); err != nil {
		t.Fatalf("confirm enrolment: %v", err)
	}

	// The browser login needs the code, which is what makes the next assertion worth
	// making: the two paths disagree on purpose.
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword}); !errors.Is(err, ErrTwoFactorRequired) {
		t.Fatalf("browser login without a code = %v, want ErrTwoFactorRequired", err)
	}

	_, secret, err := svc.MintAppPassword(ctx, userID, "Thunderbird")
	if err != nil {
		t.Fatalf("mint app password: %v", err)
	}
	id, ok, err := st.AuthAppPassword(ctx, email, secret)
	if err != nil {
		t.Fatalf("authenticate the app password: %v", err)
	}
	if !ok || id != userID {
		t.Fatalf("app password authenticated as %d, %v; want %d, true", id, ok, userID)
	}
}

// Enrolment stores the secret sealed, hands the recovery codes back once as codes
// and never as digests, and turns the prompt on.
func TestIntegrationEnrolmentSealsSecretAndIssuesTenCodes(t *testing.T) {
	ctx := context.Background()
	_, pool, userID, secret, codes := enrolledUser(t)

	var (
		sealed      string
		confirmed   *time.Time
		backupCodes []string
	)
	err := pool.QueryRow(ctx, `
		SELECT totp_secret, totp_confirmed_at, backup_codes FROM "user" WHERE id = $1`, userID).
		Scan(&sealed, &confirmed, &backupCodes)
	if err != nil {
		t.Fatal(err)
	}
	if !enc.HasPrefix(sealed) {
		t.Fatalf("totp_secret = %q, want an %s box", sealed, enc.Prefix)
	}
	opened, err := enc.Open(sealed)
	if err != nil {
		t.Fatalf("open the stored secret: %v", err)
	}
	if opened != secret {
		t.Fatalf("the stored secret opens to %q, want the one that was shown", opened)
	}
	if confirmed == nil {
		t.Error("totp_confirmed_at is empty after a confirmed enrolment")
	}
	if len(backupCodes) != recoveryCodeCount {
		t.Fatalf("%d digests stored, want %d", len(backupCodes), recoveryCodeCount)
	}
	for i, digest := range backupCodes {
		if digest == codes[i] {
			t.Fatalf("the row keeps recovery code %q in readable form", codes[i])
		}
		if digest != hashRecoveryCode(codes[i]) {
			t.Fatalf("digest %d does not hash the code that was handed out", i)
		}
	}
}

// An enrolment that was started and abandoned leaves the account on its password:
// a staged secret nobody proved must not become a lock on the door.
func TestIntegrationUnconfirmedEnrolmentDoesNotAskForACode(t *testing.T) {
	ctx := context.Background()
	pool := isolatedPool(t)
	svc := NewService(store.New(pool))
	userID := seedUser(t, pool, fmt.Sprintf("totp-pending-%d@plmail.test", time.Now().UnixNano()))
	email := emailOf(t, svc, userID)

	enrolment, err := svc.BeginTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("begin enrolment: %v", err)
	}
	// Beginning again reuses the staged secret rather than replacing it, so the QR
	// on screen stays the one that was scanned.
	again, err := svc.BeginTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("begin a second time: %v", err)
	}
	if again.Secret != enrolment.Secret {
		t.Fatalf("a second begin minted %q, want the staged %q", again.Secret, enrolment.Secret)
	}

	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword}); err != nil {
		t.Fatalf("login before the enrolment was confirmed: %v, want the password to be enough", err)
	}
}

// A confirmed account can enrol again, which is how a person whose phone was lost
// gets a new secret: the new one replaces the old, and the codes with it.
func TestIntegrationReEnrolmentReplacesSecretAndCodes(t *testing.T) {
	ctx := context.Background()
	svc, pool, userID, secret, codes := enrolledUser(t)
	email := emailOf(t, svc, userID)

	second, err := svc.BeginTwoFactor(ctx, userID)
	if err != nil {
		t.Fatalf("begin a re-enrolment: %v", err)
	}
	if second.Secret == secret {
		t.Fatal("a re-enrolment reused the old secret")
	}

	// Staging a new secret suspends the old one: the row holds the new secret and no
	// confirmation, so nothing asks for a code until the new one is proved.
	var (
		sealed    string
		confirmed *time.Time
	)
	if err := pool.QueryRow(ctx, `SELECT totp_secret, totp_confirmed_at FROM "user" WHERE id = $1`, userID).
		Scan(&sealed, &confirmed); err != nil {
		t.Fatal(err)
	}
	if confirmed != nil {
		t.Error("a re-enrolment left the old confirmation in place")
	}
	opened, err := enc.Open(sealed)
	if err != nil {
		t.Fatalf("open the staged secret: %v", err)
	}
	if opened != second.Secret {
		t.Fatalf("the row holds %q, want the staged %q", opened, second.Secret)
	}

	fresh, err := svc.ConfirmTwoFactor(ctx, userID, stepCode(t, second.Secret, 0))
	if err != nil {
		t.Fatalf("confirm the re-enrolment: %v", err)
	}
	if len(fresh) != recoveryCodeCount {
		t.Fatalf("%d codes from the re-enrolment, want %d", len(fresh), recoveryCodeCount)
	}

	// The codes of the old secret are gone: a set left lying around would still open
	// the account after the owner replaced the factor.
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: loginPassword, Code: codes[0]}); !errors.Is(err, ErrWrongCode) {
		t.Fatalf("login with a recovery code from the replaced secret = %v, want ErrWrongCode", err)
	}

	var left int
	if err := pool.QueryRow(ctx, `SELECT jsonb_array_length(backup_codes) FROM "user" WHERE id = $1`, userID).Scan(&left); err != nil {
		t.Fatal(err)
	}
	if left != recoveryCodeCount {
		t.Fatalf("%d recovery codes stored after the re-enrolment, want %d", left, recoveryCodeCount)
	}
}

// emailOf reads the address Login takes, so a test names the row it seeded.
func emailOf(t *testing.T, svc *Service, userID int32) string {
	t.Helper()
	user, err := svc.UserByID(context.Background(), userID)
	if err != nil {
		t.Fatalf("load user %d: %v", userID, err)
	}
	return user.Email
}

// wrongCode is the current code with its last digit moved, so it is never the one
// an app would show and is the same length as one.
func wrongCode(t *testing.T, secret string) string {
	t.Helper()
	code := stepCode(t, secret, 0)
	last := code[len(code)-1]
	next := byte('0')
	if last != '9' {
		next = last + 1
	}
	return code[:len(code)-1] + string(next)
}
