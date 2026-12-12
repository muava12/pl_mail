//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/enc"
)

// sessionCookieOf mints the cookie a signed-in browser holds, over the key this
// package's TestMain put in the environment, so these tests drive the browser
// routes the way the app does.
func sessionCookieOf(t *testing.T, u scopeUser) string {
	t.Helper()
	key, _, err := auth.KeyFromEnv()
	if err != nil {
		t.Fatalf("session key: %v", err)
	}
	sessions := auth.NewSessions(key)
	value, err := sessions.Seal(sessions.New(u.userID, u.email))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}
	return auth.CookieName + "=" + value
}

// TestMailServerRouteFillsAPreSetUpAccount is #83 end to end, over the real mux:
// an account created before #77 answers an empty host (what the inbox prompts on),
// the save stores the password sealed and starts the import, and the same route
// then answers the settings with the secret masked.
func TestMailServerRouteFillsAPreSetUpAccount(t *testing.T) {
	st := openScopeStore(t)
	// hasAccount builds the row an installation set up before #77 holds: a mail
	// account with no imap_host, so it is exactly the account that cannot import.
	u := newScopeUser(t, st, "pre77", true)
	srv := newScopeServer(t)
	cookie := sessionCookieOf(t, u)

	// Both routes are the session's: a browser with no cookie gets 401 and no
	// settings at all.
	bare, err := http.Get(srv.URL + "/api/account/imap")
	if err != nil {
		t.Fatalf("get without a session: %v", err)
	}
	bare.Body.Close()
	if bare.StatusCode != http.StatusUnauthorized {
		t.Fatalf("GET /api/account/imap without a session = %d, want 401", bare.StatusCode)
	}

	before := getMailServer(t, srv.URL, cookie)
	if before["host"] != "" {
		t.Fatalf("host before the save = %v, want \"\": the account stored none", before["host"])
	}
	if before["hasPassword"] != false {
		t.Fatalf("hasPassword before the save = %v, want false", before["hasPassword"])
	}

	const secret = "inbox-app-password-42"
	saved := postMailServer(t, srv.URL, cookie, map[string]any{
		"host": " mail.inbox.lt ", "port": 993, "username": "mauikut@inbox.lt", "password": secret,
	})
	if saved["host"] != "mail.inbox.lt" || saved["username"] != "mauikut@inbox.lt" {
		t.Fatalf("saved = %v, want the trimmed host and the username", saved)
	}
	if saved["hasPassword"] != true {
		t.Fatalf("hasPassword = %v after a password was saved", saved["hasPassword"])
	}
	if _, echoed := saved["password"]; echoed {
		t.Fatal("the answer carries a password field")
	}

	// The row itself: an enc:v1 box, never the words that were typed.
	var stored *string
	if err := st.DB().QueryRow(context.Background(),
		`SELECT password FROM account WHERE id = $1`, u.accountID).Scan(&stored); err != nil {
		t.Fatalf("read the stored password: %v", err)
	}
	if stored == nil || !enc.HasPrefix(*stored) {
		t.Fatalf("stored password = %v, want an %s box", stored, enc.Prefix)
	}
	if strings.Contains(*stored, secret) {
		t.Fatal("the stored value holds the plaintext password")
	}
	if opened, err := enc.Open(*stored); err != nil || opened != secret {
		t.Fatalf("the sealed password opens to %q (%v), want the one that was typed", opened, err)
	}

	// The screen reads the same values back, with the password still masked.
	after := getMailServer(t, srv.URL, cookie)
	if after["host"] != "mail.inbox.lt" || after["port"] != float64(993) || after["hasPassword"] != true {
		t.Fatalf("after the save = %v, want the saved settings and a masked password", after)
	}
}

func getMailServer(t *testing.T, base, cookie string) map[string]any {
	t.Helper()
	req, err := http.NewRequest(http.MethodGet, base+"/api/account/imap", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Cookie", cookie)
	return answerOf(t, req)
}

func postMailServer(t *testing.T, base, cookie string, body map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	req, err := http.NewRequest(http.MethodPost, base+"/api/account/imap", strings.NewReader(string(raw)))
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("Content-Type", "application/json")
	return answerOf(t, req)
}

func answerOf(t *testing.T, req *http.Request) map[string]any {
	t.Helper()
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", req.Method, req.URL.Path, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s = %d, want 200", req.Method, req.URL.Path, resp.StatusCode)
	}
	var out map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return out
}
