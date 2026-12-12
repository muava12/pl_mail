//go:build integration

package main

import (
	"context"
	"encoding/json"
	"fmt"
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
	value, err := sessions.Seal(sessions.New(u.userID, u.email, u.passwordHash))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}
	return auth.CookieName + "=" + value
}

// accountCall sends one request of the accounts family and answers the status and
// the decoded body, so a test reads the sentence a screen would.
func accountCall(t *testing.T, base, method, path, cookie string, body map[string]any) (int, map[string]any) {
	t.Helper()
	var reader *strings.Reader
	if body == nil {
		reader = strings.NewReader("")
	} else {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal: %v", err)
		}
		reader = strings.NewReader(string(raw))
	}
	req, err := http.NewRequest(method, base+path, reader)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	if cookie != "" {
		req.Header.Set("Cookie", cookie)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()

	var out map[string]any
	if resp.ContentLength != 0 {
		_ = json.NewDecoder(resp.Body).Decode(&out)
	}
	if out == nil {
		out = map[string]any{}
	}
	return resp.StatusCode, out
}

// accountsForm is one filled-in account, as the settings screen sends it.
func accountsForm(label, email, host string) map[string]any {
	return map[string]any{
		"label": label, "email": email,
		"imapHost": host, "imapPort": 993, "imapUsername": email, "imapPassword": "inbox-password-42",
		"smtpHost": "smtp." + host, "smtpPort": 587, "smtpUsername": email, "smtpPassword": "",
	}
}

// TestAccountsRoutesFillAPreSetUpAccount is #83's screen, folded into #93's: an
// account created before #77 lists with an empty host (what the inbox prompts on),
// the edit stores both passwords sealed, and the second account can be added and
// removed again over the real mux.
func TestAccountsRoutesFillAPreSetUpAccount(t *testing.T) {
	st := openScopeStore(t)
	// hasAccount builds the row an installation set up before #77 holds: a mail
	// account with no imap_host, so it is exactly the account that cannot import.
	u := newScopeUser(t, st, "pre77", true)
	srv := newScopeServer(t)
	cookie := sessionCookieOf(t, u)

	// The family is the session's: a browser with no cookie gets 401 and no
	// settings at all.
	for _, call := range []struct{ method, path string }{
		{http.MethodGet, "/api/accounts"},
		{http.MethodPost, "/api/accounts"},
		{http.MethodPost, "/api/accounts/check"},
	} {
		status, _ := accountCall(t, srv.URL, call.method, call.path, "", nil)
		if status != http.StatusUnauthorized {
			t.Fatalf("%s %s without a session = %d, want 401", call.method, call.path, status)
		}
	}

	status, before := accountCall(t, srv.URL, http.MethodGet, "/api/accounts", cookie, nil)
	if status != http.StatusOK {
		t.Fatalf("list = %d, want 200", status)
	}
	accounts, _ := before["accounts"].([]any)
	if len(accounts) != 1 {
		t.Fatalf("accounts = %v, want the one the user owns", before["accounts"])
	}
	first, _ := accounts[0].(map[string]any)
	imap, _ := first["imap"].(map[string]any)
	if imap["host"] != "" {
		t.Fatalf("host before the save = %v, want \"\": the account stored none", imap["host"])
	}
	if imap["hasPassword"] != false {
		t.Fatalf("hasPassword before the save = %v, want false", imap["hasPassword"])
	}

	// The edit saves the host and the password, and answers it masked.
	const secret = "inbox-app-password-42"
	form := accountsForm("Work", u.email, "mail.inbox.lt")
	form["imapPassword"] = secret
	status, saved := accountCall(t, srv.URL, http.MethodPut, "/api/accounts/"+fmt.Sprintf("%d", u.accountID), cookie, form)
	if status != http.StatusOK {
		t.Fatalf("edit = %d, want 200: %v", status, saved)
	}
	answer, _ := saved["account"].(map[string]any)
	savedIMAP, _ := answer["imap"].(map[string]any)
	if savedIMAP["host"] != "mail.inbox.lt" || savedIMAP["username"] != u.email {
		t.Fatalf("saved = %v, want the host and the username", answer)
	}
	if savedIMAP["hasPassword"] != true {
		t.Fatalf("hasPassword = %v after a password was saved", savedIMAP["hasPassword"])
	}
	if _, echoed := savedIMAP["password"]; echoed {
		t.Fatal("the answer carries a password field")
	}
	if strings.Contains(mustJSON(t, saved), secret) {
		t.Fatal("the answer echoes the password")
	}

	// The row itself: an enc:v1 box for both servers, never the words that were
	// typed. The outgoing secret fell back to the incoming one, because the form
	// left it empty.
	var storedIMAP, storedSMTP *string
	if err := st.DB().QueryRow(context.Background(),
		`SELECT password, smtp_password FROM account WHERE id = $1`, u.accountID).
		Scan(&storedIMAP, &storedSMTP); err != nil {
		t.Fatalf("read the stored passwords: %v", err)
	}
	for name, stored := range map[string]*string{"incoming": storedIMAP, "outgoing": storedSMTP} {
		if stored == nil || !enc.HasPrefix(*stored) {
			t.Fatalf("%s password = %v, want an %s box", name, stored, enc.Prefix)
		}
		if strings.Contains(*stored, secret) {
			t.Fatalf("%s password holds the plaintext", name)
		}
		if opened, err := enc.Open(*stored); err != nil || opened != secret {
			t.Fatalf("%s password opens to %q (%v), want the one that was typed", name, opened, err)
		}
	}

	// The list reads the same values back, with both passwords still masked.
	status, after := accountCall(t, srv.URL, http.MethodGet, "/api/accounts", cookie, nil)
	if status != http.StatusOK {
		t.Fatalf("list after the save = %d, want 200", status)
	}
	accounts, _ = after["accounts"].([]any)
	first, _ = accounts[0].(map[string]any)
	imap, _ = first["imap"].(map[string]any)
	smtp, _ := first["smtp"].(map[string]any)
	if imap["host"] != "mail.inbox.lt" || imap["port"] != float64(993) || imap["hasPassword"] != true {
		t.Fatalf("imap after the save = %v, want the saved settings and a masked password", imap)
	}
	if smtp["host"] != "smtp.mail.inbox.lt" || smtp["hasPassword"] != true {
		t.Fatalf("smtp after the save = %v, want the saved submission server", smtp)
	}

	// A second account, added the way the screen adds one.
	status, created := accountCall(t, srv.URL, http.MethodPost, "/api/accounts", cookie,
		accountsForm("Second", "second@plmail.test", "mail.second.test"))
	if status != http.StatusOK {
		t.Fatalf("add = %d, want 200: %v", status, created)
	}
	second, _ := created["account"].(map[string]any)
	if second["primary"] != false {
		t.Fatalf("the second account = %v, want it not primary", second)
	}
	secondID := int32(second["id"].(float64))

	// The removal, confirmed by the screen, and then the last account refused.
	if status, _ = accountCall(t, srv.URL, http.MethodDelete, "/api/accounts/"+fmt.Sprintf("%d", secondID), cookie, nil); status != http.StatusNoContent {
		t.Fatalf("remove the second account = %d, want 204", status)
	}
	status, refused := accountCall(t, srv.URL, http.MethodDelete, "/api/accounts/"+fmt.Sprintf("%d", u.accountID), cookie, nil)
	if status != http.StatusConflict {
		t.Fatalf("remove the last account = %d, want 409", status)
	}
	if msg, _ := refused["error"].(string); !strings.Contains(msg, "only account") {
		t.Fatalf("error = %q, want the sentence about the only account", msg)
	}
}

// A form that cannot work is the sentence the screen prints, and it is refused
// before anything is stored.
func TestAccountsRoutesRefuseAnIncompleteForm(t *testing.T) {
	st := openScopeStore(t)
	u := newScopeUser(t, st, "nohost", false)
	srv := newScopeServer(t)
	cookie := sessionCookieOf(t, u)

	status, body := accountCall(t, srv.URL, http.MethodPost, "/api/accounts", cookie,
		map[string]any{"label": "Work", "email": u.email})
	if status != http.StatusBadRequest {
		t.Fatalf("add with no host = %d, want 400: %v", status, body)
	}
	if msg, _ := body["error"].(string); !strings.Contains(msg, "incoming mail server") {
		t.Fatalf("error = %q, want a sentence about the incoming server", msg)
	}

	var count int
	if err := st.DB().QueryRow(context.Background(),
		`SELECT count(*) FROM account WHERE usr_id = $1`, u.userID).Scan(&count); err != nil {
		t.Fatalf("count accounts: %v", err)
	}
	if count != 0 {
		t.Fatalf("accounts = %d, want 0: a refused form stored a row", count)
	}
}

func mustJSON(t *testing.T, v any) string {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return string(raw)
}
