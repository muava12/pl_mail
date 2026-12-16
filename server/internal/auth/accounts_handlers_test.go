package auth

import (
	"context"
	"net/http"
	"strings"
	"testing"
)

// signedInHandler is the handler plus the fake console, with one account already
// stored, signed in as its owner.
func signedInHandler(t *testing.T) (*Handler, *fakeConsole, *http.Cookie) {
	t.Helper()
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"
	svc.accounts = []AccountSettings{{
		ID: 1, Label: "Work", Email: "owner@plmail.test", IsPrimary: true,
		IMAP: AccountServer{Host: "mail.example.test", Port: 993, Username: "owner@example.test", HasPassword: true},
		SMTP: AccountServer{Host: "smtp.example.test", Port: 587, Username: "owner@example.test", HasPassword: true},
	}}
	return h, svc, signedIn(t, h)
}

const accountBody = `{"label":"Second","email":"second@example.test",` +
	`"imapHost":"imap.second.test","imapPort":993,"imapUsername":"second@example.test","imapPassword":"%s",` +
	`"smtpHost":"smtp.second.test","smtpPort":587,"smtpUsername":"second@example.test","smtpPassword":""}`

// The list is what the screen draws, and no route in the family may answer a
// password: the mask is hasPassword, and the secret belongs to storage only.
func TestAccountsListCarriesNoPassword(t *testing.T) {
	h, svc, cookie := signedInHandler(t)
	svc.accounts = append(svc.accounts, AccountSettings{
		ID: 2, Label: "Second", Email: "second@example.test",
		IMAP: AccountServer{Host: "imap.second.test", Port: 993, Username: "second@example.test", HasPassword: true},
	})

	rec := do(t, h, http.MethodGet, "/api/accounts", "", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	list, _ := body["accounts"].([]any)
	if len(list) != 2 {
		t.Fatalf("accounts = %v, want two rows", body["accounts"])
	}
	first, _ := list[0].(map[string]any)
	if first["primary"] != true || first["label"] != "Work" {
		t.Fatalf("first row = %v, want the primary account and its label", first)
	}
	imap, _ := first["imap"].(map[string]any)
	if imap == nil || imap["host"] != "mail.example.test" || imap["hasPassword"] != true {
		t.Fatalf("imap = %v, want the stored host and a masked password", first["imap"])
	}
	if strings.Contains(rec.Body.String(), "password\"") {
		t.Fatalf("the answer carries a password field: %s", rec.Body.String())
	}
}

// Adding an account must reach the service with the typed secret, answer it
// masked, and start the import only when the new row is the person's primary one.
func TestCreateAccountStartsTheImportForEveryAccount(t *testing.T) {
	h, svc, cookie := signedInHandler(t)
	starts := 0
	h.Import = func(context.Context, int32) error {
		starts++
		return nil
	}

	const secret = "second-mail-password"
	rec := do(t, h, http.MethodPost, "/api/accounts", strings.Replace(accountBody, "%s", secret, 1),
		"application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if svc.lastInput == nil || svc.lastInput.IMAPPass != secret {
		t.Fatalf("service got %+v, want the typed password", svc.lastInput)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatal("the answer echoes the password")
	}
	// The person already has an account, and the new one is still the moment its
	// own mailbox can fill (#218): one call starts every account's pass, and the
	// account that already had one is joined rather than started again.
	if starts != 1 {
		t.Fatalf("import started %d times for a second account, want 1: its own pass", starts)
	}

	// The first account a person adds is primary, and saving it is the moment the
	// inbox can fill.
	svc.accounts = nil
	rec = do(t, h, http.MethodPost, "/api/accounts", strings.Replace(accountBody, "%s", secret, 1),
		"application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if starts != 2 {
		t.Fatalf("import started %d times after two saves, want 2", starts)
	}
}

// Editing a host with the password field left empty keeps the stored secret: the
// mask the screen shows is not a lost password.
func TestUpdateAccountKeepsTheSealedPassword(t *testing.T) {
	h, svc, cookie := signedInHandler(t)

	body := `{"label":"Work","email":"owner@plmail.test","imapHost":"imap.example.test","imapPort":993,` +
		`"imapUsername":"owner@example.test","imapPassword":"","smtpHost":"smtp.example.test","smtpPort":465,` +
		`"smtpUsername":"","smtpPassword":""}`
	rec := do(t, h, http.MethodPut, "/api/accounts/1", body, "application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if svc.saves != 1 || svc.lastInput == nil || svc.lastInput.IMAPPass != "" {
		t.Fatalf("service saved %d times with %+v, want one save with an empty password", svc.saves, svc.lastInput)
	}
	answer, _ := decodeBody(t, rec)["account"].(map[string]any)
	imap, _ := answer["imap"].(map[string]any)
	if imap["host"] != "imap.example.test" {
		t.Fatalf("answer = %v, want the saved host", answer)
	}
	if imap["hasPassword"] != true {
		t.Fatalf("hasPassword = %v, want true: an empty field keeps the stored secret", imap["hasPassword"])
	}
}

// A removal the person confirmed is a 204; the last account is refused with the
// sentence the screen shows, whatever the screen asked.
func TestDeleteAccountRefusesTheLastOne(t *testing.T) {
	h, svc, cookie := signedInHandler(t)

	rec := do(t, h, http.MethodDelete, "/api/accounts/1", "", "", cookie)
	if rec.Code != http.StatusConflict {
		t.Fatalf("removing the only account = %d, want 409: %s", rec.Code, rec.Body.String())
	}
	if msg, _ := decodeBody(t, rec)["error"].(string); !strings.Contains(msg, "only account") {
		t.Fatalf("error = %q, want the sentence about the only account", msg)
	}
	if svc.removes != 0 {
		t.Fatalf("service removed %d accounts, want 0", svc.removes)
	}

	svc.accounts = append(svc.accounts, AccountSettings{ID: 2, Label: "Second", Email: "second@example.test"})
	rec = do(t, h, http.MethodDelete, "/api/accounts/2", "", "", cookie)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("removing the second account = %d, want 204: %s", rec.Code, rec.Body.String())
	}
	if svc.removes != 1 {
		t.Fatalf("service removed %d accounts, want 1", svc.removes)
	}

	rec = do(t, h, http.MethodDelete, "/api/accounts/99", "", "", cookie)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("removing an unknown account = %d, want 404", rec.Code)
	}
}

// A half-filled form is refused, and the answer names the field to fix rather than
// saying the save failed: the screen shows it as the reason under that field, and
// the browser proof posts exactly this body to prove it.
func TestCreateAccountRefusesAHalfForm(t *testing.T) {
	h, svc, cookie := signedInHandler(t)

	half := `{"label":"Half","email":"half@example.test","imapHost":"","imapPort":993,` +
		`"imapUsername":"half@example.test","imapPassword":"x","smtpHost":"smtp.half.test","smtpPort":587,` +
		`"smtpUsername":"","smtpPassword":""}`
	rec := do(t, h, http.MethodPost, "/api/accounts", half, "application/json", cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	msg, _ := decodeBody(t, rec)["error"].(string)
	if !strings.Contains(msg, "incoming mail server") {
		t.Fatalf("error = %q, want the sentence naming the incoming host", msg)
	}
	if svc.saves != 0 {
		t.Fatalf("service saved %d accounts, want 0", svc.saves)
	}

	// The same form with the outgoing host missing names that half instead.
	half = `{"label":"Half","email":"half@example.test","imapHost":"imap.half.test","imapPort":993,` +
		`"imapUsername":"half@example.test","imapPassword":"x","smtpHost":"","smtpPort":587,` +
		`"smtpUsername":"","smtpPassword":""}`
	rec = do(t, h, http.MethodPost, "/api/accounts", half, "application/json", cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if msg, _ := decodeBody(t, rec)["error"].(string); !strings.Contains(msg, "outgoing mail server") {
		t.Fatalf("error = %q, want the sentence naming the outgoing host", msg)
	}
}

// The Test connection button must show the server's own words, and the check is
// what the form says, not what is stored: the person is still editing.
func TestCheckAccountShowsTheRealError(t *testing.T) {
	h, svc, cookie := signedInHandler(t)
	svc.check = &CheckResult{
		IMAP: CheckOutcome{OK: false, Error: "login owner@example.test: imap: NO [AUTHENTICATIONFAILED] invalid credentials"},
		SMTP: CheckOutcome{OK: true},
	}

	rec := do(t, h, http.MethodPost, "/api/accounts/check",
		strings.Replace(strings.Replace(accountBody, "%s", "wrong", 1), `{"label"`, `{"id":1,"label"`, 1),
		"application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: a refused login is the answer, not an error: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	imap, _ := body["imap"].(map[string]any)
	if imap["ok"] != false {
		t.Fatalf("imap = %v, want a failure", body["imap"])
	}
	if msg, _ := imap["error"].(string); !strings.Contains(msg, "AUTHENTICATIONFAILED") {
		t.Fatalf("imap error = %q, want the server's own sentence", msg)
	}
	smtp, _ := body["smtp"].(map[string]any)
	if smtp["ok"] != true {
		t.Fatalf("smtp = %v, want the half that did work", body["smtp"])
	}
	if svc.checkID != 1 {
		t.Fatalf("check id = %d, want the account the screen is editing", svc.checkID)
	}
	if svc.checkInput == nil || svc.checkInput.IMAPPort != 993 {
		t.Fatalf("check input = %+v, want the form that was typed", svc.checkInput)
	}
}

// Every route in the family is the signed-in person's: no cookie is no answer,
// and no account id is guessed from the address.
func TestAccountRoutesNeedSession(t *testing.T) {
	h, _ := testHandler(t)

	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/accounts", ""},
		{http.MethodPost, "/api/accounts", strings.Replace(accountBody, "%s", "x", 1)},
		{http.MethodPut, "/api/accounts/1", strings.Replace(accountBody, "%s", "x", 1)},
		{http.MethodDelete, "/api/accounts/1", ""},
		{http.MethodPost, "/api/accounts/check", strings.Replace(accountBody, "%s", "x", 1)},
	} {
		rec := do(t, h, call.method, call.path, call.body, "application/json")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s = %d, want 401", call.method, call.path, rec.Code)
		}
	}
}
