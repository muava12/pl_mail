package auth

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// An account that never stored a host answers host "", and that empty string is
// what makes the inbox ask for one instead of drawing an empty list (#83).
func TestMailServerWithoutHostAnswersAnEmptyHost(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test"}
	svc.passwords["owner@plmail.test"] = "correct horse"
	cookie := signedIn(t, h)

	rec := do(t, h, http.MethodGet, "/api/account/imap", "", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["host"] != "" {
		t.Fatalf("host = %v, want an empty string: the screen keys the prompt on it", body["host"])
	}
	if body["hasPassword"] != false {
		t.Fatalf("hasPassword = %v, want false", body["hasPassword"])
	}
}

// The save route passes the typed password to the service, starts the import, and
// answers a body that carries no password at all.
func TestSaveMailServerStartsTheImport(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test"}
	svc.passwords["owner@plmail.test"] = "correct horse"
	cookie := signedIn(t, h)

	starts := 0
	h.Import = func(context.Context, int32) error {
		starts++
		return nil
	}

	const secret = "mail-password-not-to-log"
	rec := do(t, h, http.MethodPost, "/api/account/imap",
		`{"host":"mail.example.test","port":993,"username":"owner@example.test","password":"`+secret+`"}`,
		"application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}

	body := decodeBody(t, rec)
	if body["host"] != "mail.example.test" || body["username"] != "owner@example.test" {
		t.Fatalf("body = %v, want the saved host and username", body)
	}
	if body["hasPassword"] != true {
		t.Fatalf("hasPassword = %v, want true after a password was saved", body["hasPassword"])
	}
	if _, echoed := body["password"]; echoed {
		t.Fatal("the answer carries a password field: the screen must mask it, never read it back")
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("the answer echoes the password")
	}

	if svc.saves != 1 || svc.lastInput == nil || svc.lastInput.Password != secret {
		t.Fatalf("service saved %d times with %+v, want the typed password exactly once", svc.saves, svc.lastInput)
	}
	if starts != 1 {
		t.Fatalf("import started %d times, want 1: the save is the moment it can run", starts)
	}
}

// A save with no host is the sentence the screen shows, not a stored empty host.
func TestSaveMailServerRefusesNoHost(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test"}
	svc.passwords["owner@plmail.test"] = "correct horse"
	cookie := signedIn(t, h)

	rec := do(t, h, http.MethodPost, "/api/account/imap",
		`{"host":"   ","port":993,"username":"owner@example.test","password":"x"}`, "application/json", cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if msg, _ := decodeBody(t, rec)["error"].(string); msg == "" {
		t.Fatal("the refusal carries no sentence")
	}
	if svc.saves != 0 {
		t.Fatalf("service saved %d times, want 0", svc.saves)
	}
}

// Both routes are the signed-in person's: no cookie is no answer.
func TestMailServerRoutesNeedSession(t *testing.T) {
	h, _ := testHandler(t)

	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/account/imap", ""},
		{http.MethodPost, "/api/account/imap", `{"host":"mail.example.test","username":"u"}`},
	} {
		rec := do(t, h, call.method, call.path, call.body, "application/json")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s = %d, want 401", call.method, call.path, rec.Code)
		}
	}
}
