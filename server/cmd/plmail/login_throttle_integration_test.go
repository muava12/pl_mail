//go:build integration

package main

import (
	"context"
	"net/http"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// The sign-in route throttles a browser's password guesses (#176). This proves the
// half that would break mail if it were wrong: the throttle is the browser's, so a
// mail client presenting an app password for the very address that is being refused
// still answers.
func TestIntegrationLoginThrottleLeavesAppPasswordsAlone(t *testing.T) {
	st := openScopeStore(t)
	defer st.Close()

	u := newScopeUser(t, st, "throttle", true)

	// A real argon2id hash, because the counter only counts a password that was
	// actually wrong: an unreadable hash is a server problem and answers 500.
	hash, err := auth.HashPassword("correct horse")
	if err != nil {
		t.Fatalf("hash: %v", err)
	}
	if _, err := st.DB().Exec(context.Background(),
		`UPDATE "user" SET password = $2 WHERE id = $1`, u.userID, hash); err != nil {
		t.Fatalf("seed password: %v", err)
	}

	srv := newScopeServer(t)

	login := func(password string) *http.Response {
		body := `{"email":"` + u.email + `","password":"` + password + `"}`
		res, err := http.Post(srv.URL+"/api/auth/login", "application/json", strings.NewReader(body))
		if err != nil {
			t.Fatalf("login: %v", err)
		}
		defer res.Body.Close()
		return res
	}

	for attempt := 1; attempt <= 10; attempt++ {
		if res := login("not the password"); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d answered %d, want 401", attempt, res.StatusCode)
		}
	}
	refused := login("not the password")
	if refused.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("the attempt after the cap answered %d, want 429", refused.StatusCode)
	}
	if refused.Header.Get("Retry-After") == "" {
		t.Fatal("the 429 carried no Retry-After hint")
	}
	if res := login("correct horse"); res.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("the right password inside the window answered %d, want 429", res.StatusCode)
	}

	// The same address, with the app password the same person minted for a mail
	// client: the browser's limiter is not this credential's.
	status, answer := callJMAP(t, srv, u, u.accountID, "Mailbox/get")
	if status != http.StatusOK {
		t.Fatalf("the app password answered %d while the browser was throttled, want 200", status)
	}
	if answer.name != "Mailbox/get" {
		t.Fatalf("the app password answered %q, want Mailbox/get", answer.name)
	}
}
