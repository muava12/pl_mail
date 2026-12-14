//go:build integration

package auth

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// isolatedPool is a schema of the harness's own, carrying empty copies of the
// three tables first-run setup writes, dropped when the test ends.
func isolatedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	return testdb.Schema(t, `"user"`, "account", "api_token")
}

// isolatedPool builds an empty copy of the three tables this package writes, in
// a schema of its own, and drops it afterwards. First-run setup can only be
// proved on a database with no user row, and the shared test database always has
// one: every other integration test creates users too.
// Setup must create the owner and their account exactly once, and the password
// they typed must be the one Login accepts.
func TestIntegrationSetupCreatesOwnerOnce(t *testing.T) {
	ctx := context.Background()
	pool := isolatedPool(t)
	svc := NewService(store.New(pool))

	needed, err := svc.SetupNeeded(ctx)
	if err != nil || !needed {
		t.Fatalf("SetupNeeded = %v, %v; want true on an empty installation", needed, err)
	}

	input := SetupInput{
		Email: "owner@plmail.test", Password: "correct horse",
		NameFirst: "Muafa", NameLast: "R",
		IMAPHost: "mail.plmail.test", IMAPPort: 993, IMAPUser: "owner@plmail.test",
	}
	user, err := svc.Setup(ctx, input)
	if err != nil {
		t.Fatalf("setup: %v", err)
	}
	if user.Email != input.Email || user.ID == 0 {
		t.Fatalf("setup answered %+v", user)
	}

	if needed, err = svc.SetupNeeded(ctx); err != nil || needed {
		t.Fatalf("SetupNeeded after setup = %v, %v; want false", needed, err)
	}
	if _, err := svc.Setup(ctx, input); !errors.Is(err, ErrAlreadySetUp) {
		t.Fatalf("second setup = %v, want ErrAlreadySetUp", err)
	}

	var users, accounts int
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM "user"`).Scan(&users); err != nil {
		t.Fatal(err)
	}
	if err := pool.QueryRow(ctx, `SELECT count(*) FROM account WHERE usr_id = $1`, user.ID).Scan(&accounts); err != nil {
		t.Fatal(err)
	}
	if users != 1 || accounts != 1 {
		t.Fatalf("after setup: %d users, %d accounts; want 1 and 1", users, accounts)
	}

	if _, err := svc.Login(ctx, LoginInput{Email: input.Email, Password: input.Password}); err != nil {
		t.Fatalf("login with the password setup stored: %v", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: input.Email, Password: "wrong password"}); !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("login with a wrong password = %v, want ErrWrongCredentials", err)
	}
	if _, err := svc.Login(ctx, LoginInput{Email: "nobody@plmail.test", Password: input.Password}); !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("login as an unknown address = %v, want ErrWrongCredentials", err)
	}
}

// Minting writes the digest the JMAP authenticator looks up, and revoking stops
// that lookup: the two halves of the app-password feature meet in one statement.
func TestIntegrationAppPasswordRoundTrip(t *testing.T) {
	ctx := context.Background()
	pool := isolatedPool(t)
	svc := NewService(store.New(pool))

	user, err := svc.Setup(ctx, SetupInput{
		Email: "owner@plmail.test", Password: "correct horse",
		NameFirst: "Muafa", IMAPUser: "owner@plmail.test",
	})
	if err != nil {
		t.Fatalf("setup: %v", err)
	}

	token, secret, err := svc.MintAppPassword(ctx, user.ID, "Phone")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if token.Hint != secret[len(AppPasswordPrefix):len(AppPasswordPrefix)+6] {
		t.Fatalf("hint %q does not match the secret", token.Hint)
	}

	if active := activeRows(t, pool, user.ID, secret); active != 1 {
		t.Fatalf("active rows with the minted digest = %d, want 1", active)
	}

	tokens, err := svc.AppPasswords(ctx, user.ID)
	if err != nil || len(tokens) != 1 {
		t.Fatalf("list = %v, %v; want one row", tokens, err)
	}

	if err := svc.RevokeAppPassword(ctx, user.ID+1, token.ID); !errors.Is(err, ErrNoSuchToken) {
		t.Fatalf("revoke as another user = %v, want ErrNoSuchToken", err)
	}
	if err := svc.RevokeAppPassword(ctx, user.ID, token.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if err := svc.RevokeAppPassword(ctx, user.ID, token.ID); !errors.Is(err, ErrNoSuchToken) {
		t.Fatalf("second revoke = %v, want ErrNoSuchToken", err)
	}
	if active := activeRows(t, pool, user.ID, secret); active != 0 {
		t.Fatalf("active rows after revoke = %d, want 0", active)
	}
}

func activeRows(t *testing.T, pool *pgxpool.Pool, userID int32, secret string) int {
	t.Helper()
	var n int
	err := pool.QueryRow(context.Background(), `
		SELECT count(*) FROM api_token
		WHERE usr_id = $1 AND token_hash = $2 AND revoked_at IS NULL`, userID, HashAppPassword(secret)).Scan(&n)
	if err != nil {
		t.Fatal(err)
	}
	return n
}

// The minted secret must authenticate on the JMAP surface, through the store
// function that surface already uses, and must stop the moment it is revoked.
// This runs against the public schema, because that is the schema store reads.
func TestIntegrationMintedSecretAuthenticatesInStore(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer st.Close()

	email := fmt.Sprintf("app-pass-%d@plmail.test", time.Now().UnixNano())
	hash, err := HashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}

	var userID int32
	err = st.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, $2, 'App', 'Pass', now(), now())
		RETURNING id`, email, hash).Scan(&userID)
	if err != nil {
		t.Fatalf("seed user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	svc := NewService(st)
	if _, err := svc.Login(ctx, LoginInput{Email: email, Password: "correct horse"}); err != nil {
		t.Fatalf("login against a row seeded by another path: %v", err)
	}

	token, secret, err := svc.MintAppPassword(ctx, userID, "Phone")
	if err != nil {
		t.Fatalf("mint: %v", err)
	}
	if _, ok, err := st.AuthAppPassword(ctx, email, secret); err != nil || !ok {
		t.Fatalf("store accepted the minted secret: ok=%v err=%v", ok, err)
	}
	if _, ok, _ := st.AuthAppPassword(ctx, "someone-else@plmail.test", secret); ok {
		t.Fatal("store accepted the secret for another username")
	}

	if err := svc.RevokeAppPassword(ctx, userID, token.ID); err != nil {
		t.Fatalf("revoke: %v", err)
	}
	if _, ok, _ := st.AuthAppPassword(ctx, email, secret); ok {
		t.Fatal("store accepted a revoked secret")
	}
}
