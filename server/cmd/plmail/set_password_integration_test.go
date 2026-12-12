//go:build integration

package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// A forgotten password is replaced, never recovered, and every credential the old
// one minted ends with it. That is what makes `plmail set-password` an operator's
// way back in instead of a second copy of the problem.
//
// Driven through runSetPassword, the function the subcommand calls, so the exit
// status of a wrong address is a fact this test asserts and not a reading of the
// source.
func TestSetPasswordReplacesTheOwnersPasswordAndEndsEveryCredential(t *testing.T) {
	ctx := context.Background()
	st := openScopeStore(t)
	defer st.Close()
	svc := auth.NewService(st.DB())

	u := newScopeUser(t, st, "set-password", true)

	// A row with settings on it, so the reset has something it must not touch.
	if _, err := st.DB().Exec(ctx, `
		UPDATE "user" SET appearance_theme = 'midnight', settings = '{"density":"compact"}'::jsonb
		WHERE id = $1`, u.userID); err != nil {
		t.Fatalf("set settings: %v", err)
	}

	key, _, err := auth.KeyFromEnv()
	if err != nil {
		t.Fatalf("session key: %v", err)
	}
	sessions := auth.NewSessions(key)
	// The browser cookie a signed-in phone holds at the moment of the reset.
	before, err := sessions.Seal(sessions.New(u.userID, u.email, u.passwordHash))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}

	const newPassword = "temporary horse battery"
	var out bytes.Buffer
	if err := runSetPassword(ctx, svc, u.email, strings.NewReader(newPassword+"\n"), &out); err != nil {
		t.Fatalf("set-password: %v", err)
	}

	// The one line it prints: the address and how many app passwords it ended. The
	// password itself is never echoed back.
	if want := u.email + ": 1 app passwords revoked\n"; out.String() != want {
		t.Fatalf("printed %q, want %q", out.String(), want)
	}
	if strings.Contains(out.String(), newPassword) {
		t.Fatalf("the answer carries the new password: %q", out.String())
	}

	// The new password is the one that signs in, and the row is still one row.
	if _, err := svc.Login(ctx, auth.LoginInput{Email: u.email, Password: newPassword}); err != nil {
		t.Fatalf("login with the new password: %v", err)
	}
	var hash string
	var theme string
	var settings []byte
	if err := st.DB().QueryRow(ctx, `
		SELECT password, appearance_theme, settings FROM "user"
		WHERE id = $1 AND deleted_at IS NULL`, u.userID).Scan(&hash, &theme, &settings); err != nil {
		t.Fatalf("read the row back: %v", err)
	}
	if err := auth.VerifyPassword(hash, newPassword); err != nil {
		t.Fatalf("the stored hash does not answer the new password: %v", err)
	}
	if hash == u.passwordHash {
		t.Fatal("the password column was not rewritten")
	}
	if theme != "midnight" || !strings.Contains(string(settings), "compact") {
		t.Fatalf("the reset touched settings: theme %q, settings %s", theme, settings)
	}

	// The cookie minted before the reset is no longer a session: it was minted for
	// the hash that is gone.
	old, err := sessions.Open(before)
	if err != nil {
		t.Fatalf("open the old cookie: %v", err)
	}
	if sessions.Match(old, hash) {
		t.Fatal("the session minted before the reset still matches the row")
	}
	after, err := sessions.Seal(sessions.New(u.userID, u.email, hash))
	if err != nil {
		t.Fatalf("seal after: %v", err)
	}
	if fresh, err := sessions.Open(after); err != nil || !sessions.Match(fresh, hash) {
		t.Fatalf("a session minted after the reset does not match: %v", err)
	}

	// The app password minted before the reset no longer authenticates on the JMAP
	// surface, through the same lookup that surface uses.
	if userID, ok, err := st.AuthAppPassword(ctx, u.email, u.secret); err != nil || ok {
		t.Fatalf("the old app password still authenticates as %d: %v", userID, err)
	}

	// And a second reset of the same address ends nothing more, because there is
	// nothing left to end: the count is what the run did, not a total.
	out.Reset()
	if err := runSetPassword(ctx, svc, u.email, strings.NewReader(newPassword+"\n"), &out); err != nil {
		t.Fatalf("second set-password: %v", err)
	}
	if want := u.email + ": 0 app passwords revoked\n"; out.String() != want {
		t.Fatalf("second run printed %q, want %q", out.String(), want)
	}
}

// An address nobody owns is a refusal with the address in it, and the row it
// names nothing about is left alone. The subcommand turns this error into a
// non-zero exit; a missing address is refused before the database is opened at
// all.
func TestSetPasswordRefusesAnAddressWithNoUser(t *testing.T) {
	ctx := context.Background()
	st := openScopeStore(t)
	defer st.Close()

	var out bytes.Buffer
	err := runSetPassword(ctx, auth.NewService(st.DB()), "nobody@plmail.test",
		strings.NewReader("temporary horse battery\n"), &out)
	if !errors.Is(err, auth.ErrNoUser) {
		t.Fatalf("set-password for an unknown address = %v, want ErrNoUser", err)
	}
	if !strings.Contains(err.Error(), "nobody@plmail.test") {
		t.Fatalf("the refusal does not name the address: %v", err)
	}
	if out.Len() != 0 {
		t.Fatalf("a failed reset printed %q", out.String())
	}
}

// The password has to reach the reset, and nothing else does: an empty pipe is the
// mistake that would otherwise set a password nobody knows.
func TestSetPasswordNeedsAPasswordOnStdin(t *testing.T) {
	ctx := context.Background()
	st := openScopeStore(t)
	defer st.Close()

	u := newScopeUser(t, st, "set-password-empty", false)
	var out bytes.Buffer
	err := runSetPassword(ctx, auth.NewService(st.DB()), u.email, strings.NewReader(""), &out)
	if err == nil || !strings.Contains(err.Error(), "no password on stdin") {
		t.Fatalf("empty stdin = %v, want the no-password refusal", err)
	}
	// Nothing was written: the row still carries the value it had.
	var hash string
	if err := st.DB().QueryRow(ctx, `SELECT password FROM "user" WHERE id = $1`, u.userID).Scan(&hash); err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if hash != u.passwordHash {
		t.Fatal("a run with no password rewrote the row")
	}
}

// A password below the form's floor is refused before the transaction, and says
// how long it has to be: the same rule the setup form applies.
func TestSetPasswordRefusesAShortPassword(t *testing.T) {
	ctx := context.Background()
	st := openScopeStore(t)
	defer st.Close()

	u := newScopeUser(t, st, "set-password-short", false)
	var out bytes.Buffer
	err := runSetPassword(ctx, auth.NewService(st.DB()), u.email, strings.NewReader("short\n"), &out)
	var bad *auth.BadInput
	if !errors.As(err, &bad) {
		t.Fatalf("short password = %v, want BadInput", err)
	}
	if !strings.Contains(bad.Message, "at least") {
		t.Fatalf("the refusal does not say the floor: %q", bad.Message)
	}
}
