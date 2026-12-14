package auth

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"
)

// fakeConsole is the service the browser routes talk to, with the database taken
// out. It answers the same sentinel errors, so the HTTP behaviour under test is
// the production one.
type fakeConsole struct {
	setupNeeded bool
	setups      int
	users       map[int32]User
	passwords   map[string]string // email → password
	tokens      map[int32]AppPassword
	nextTokenID int32

	// The accounts the person owns, the last form each write handed to the
	// service, and the answer the connection test gives.
	accounts   []AccountSettings
	check      *CheckResult
	checkInput *AccountInput
	checkID    int32
	saves      int
	removes    int
	lastInput  *AccountInput

	// The list's own controls (#206): the order a drag wrote, the account made
	// primary, and the menus' last body.
	reordered     []int32
	primaryID     int32
	preferences   *AccountPreferences
	preferencesID int32
	aliases       []Alias

	// twoFactorCode is the code the fake accepts. Empty means the account has no
	// second factor; set, and every login needs that code.
	twoFactorCode string
	// enrolmentBegins counts how often the enrolment panel asked for a QR, so the
	// route's authorisation can be proved as well as its answer.
	enrolmentBegins int

	// The second step as Settings → Security reads it (#133): whether it is on,
	// how many recovery codes are unspent, and how many password changes went
	// through. twoFactorCode stays the one code the fake accepts, so disable and
	// login are refused and accepted by the same value.
	twoFactorOn     bool
	recoveryCodes   int
	passwordChanges int
}

// fakeHash is the stored password hash the fake console answers with. A session
// cookie carries a print of it, so the fake needs one value it always reports;
// the real column holds an argon2id string this is not.
const fakeHash = "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$a2V5"

func newFakeConsole() *fakeConsole {
	return &fakeConsole{
		setupNeeded: true,
		users:       map[int32]User{},
		passwords:   map[string]string{},
		tokens:      map[int32]AppPassword{},
	}
}

func (f *fakeConsole) SetupNeeded(context.Context) (bool, error) { return f.setupNeeded, nil }

func (f *fakeConsole) Setup(_ context.Context, in SetupInput) (User, error) {
	if !f.setupNeeded {
		return User{}, ErrAlreadySetUp
	}
	if !strings.Contains(in.Email, "@") {
		return User{}, &BadInput{"Enter the email address of the account you want to read."}
	}
	f.setups++
	f.setupNeeded = false
	user := User{
		ID: int32(len(f.users) + 1), Email: in.Email, NameFirst: in.NameFirst, NameLast: in.NameLast,
		PasswordHash: fakeHash,
	}
	f.users[user.ID] = user
	f.passwords[in.Email] = in.Password
	return user, nil
}

func (f *fakeConsole) Login(_ context.Context, in LoginInput) (User, error) {
	want, ok := f.passwords[in.Email]
	if !ok || want != in.Password {
		return User{}, ErrWrongCredentials
	}
	// The password first, the code second, exactly as the service orders it.
	if f.twoFactorCode != "" {
		switch in.Code {
		case "":
			return User{}, ErrTwoFactorRequired
		case f.twoFactorCode:
		default:
			return User{}, ErrWrongCode
		}
	}
	for _, u := range f.users {
		if u.Email == in.Email {
			return u, nil
		}
	}
	return User{}, ErrWrongCredentials
}

func (f *fakeConsole) BeginTwoFactor(_ context.Context, userID int32) (TwoFactorEnrolment, error) {
	f.enrolmentBegins++
	return TwoFactorEnrolment{
		Secret: "JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP",
		URL:    "otpauth://totp/owner%40plmail.test?secret=JBSWY3DPEHPK3PXPJBSWY3DPEHPK3PXP&issuer=plMail",
		QR:     "data:image/png;base64,AAAA",
	}, nil
}

func (f *fakeConsole) ConfirmTwoFactor(_ context.Context, _ int32, code string) ([]string, error) {
	if code != f.twoFactorCode {
		return nil, ErrWrongCode
	}
	return []string{"aaaa-bbbb-cccc-dddd"}, nil
}

func (f *fakeConsole) UserByID(_ context.Context, id int32) (User, error) {
	u, ok := f.users[id]
	if !ok {
		return User{}, ErrNoUser
	}
	return u, nil
}

func (f *fakeConsole) AppPasswords(_ context.Context, userID int32) ([]AppPassword, error) {
	out := []AppPassword{}
	for _, t := range f.tokens {
		out = append(out, t)
	}
	return out, nil
}

func (f *fakeConsole) MintAppPassword(_ context.Context, userID int32, name string) (AppPassword, string, error) {
	f.nextTokenID++
	token := AppPassword{ID: f.nextTokenID, Name: name, Hint: "abcdef", CreatedAt: time.Now()}
	f.tokens[token.ID] = token
	return token, "plmail_" + strings.Repeat("0", 64), nil
}

func (f *fakeConsole) RevokeAppPassword(_ context.Context, userID, id int32) error {
	token, ok := f.tokens[id]
	if !ok || token.RevokedAt != nil {
		return ErrNoSuchToken
	}
	now := time.Now()
	token.RevokedAt = &now
	f.tokens[id] = token
	return nil
}

func (f *fakeConsole) Accounts(context.Context, int32) ([]AccountSettings, error) {
	return f.accounts, nil
}

// accountOf reads the row the routes would have written, so an update test sees
// the mask the previous save left behind.
func (f *fakeConsole) accountOf(id int32) (int, bool) {
	for i, a := range f.accounts {
		if a.ID == id {
			return i, true
		}
	}
	return 0, false
}

func (f *fakeConsole) CreateAccount(_ context.Context, _ int32, in AccountInput) (AccountSettings, error) {
	// The same refusal the service makes, so a route test sees the sentence a
	// person would.
	if strings.TrimSpace(in.IMAPHost) == "" {
		return AccountSettings{}, &BadInput{"Enter the address of the incoming mail server, for example mail.example.com."}
	}
	if strings.TrimSpace(in.SMTPHost) == "" {
		return AccountSettings{}, &BadInput{"Enter the address of the outgoing mail server, for example mail.example.com."}
	}
	f.saves++
	f.lastInput = &in
	account := AccountSettings{
		ID:        int32(len(f.accounts) + 1),
		Label:     in.Label,
		Email:     in.Email,
		IsPrimary: len(f.accounts) == 0,
		IMAP: AccountServer{
			Host: strings.TrimSpace(in.IMAPHost), Port: in.IMAPPort, Username: in.IMAPUser,
			HasPassword: in.IMAPPass != "",
		},
		SMTP: AccountServer{Host: in.SMTPHost, Port: in.SMTPPort, Username: in.SMTPUser, HasPassword: in.SMTPPass != ""},
	}
	f.accounts = append(f.accounts, account)
	return account, nil
}

func (f *fakeConsole) UpdateAccount(_ context.Context, _ int32, id int32, in AccountInput) (AccountSettings, error) {
	i, ok := f.accountOf(id)
	if !ok {
		return AccountSettings{}, ErrNoSuchAccount
	}
	f.saves++
	f.lastInput = &in
	account := f.accounts[i]
	account.Label, account.Email = in.Label, in.Email
	account.IMAP = AccountServer{Host: in.IMAPHost, Port: in.IMAPPort, Username: in.IMAPUser,
		HasPassword: account.IMAP.HasPassword || in.IMAPPass != ""}
	account.SMTP = AccountServer{Host: in.SMTPHost, Port: in.SMTPPort, Username: in.SMTPUser,
		HasPassword: account.SMTP.HasPassword || in.SMTPPass != ""}
	f.accounts[i] = account
	return account, nil
}

func (f *fakeConsole) DeleteAccount(_ context.Context, _ int32, id int32) error {
	i, ok := f.accountOf(id)
	if !ok {
		return ErrNoSuchAccount
	}
	if len(f.accounts) == 1 {
		return ErrLastAccount
	}
	f.removes++
	f.accounts = append(f.accounts[:i], f.accounts[i+1:]...)
	return nil
}

func (f *fakeConsole) CheckAccount(_ context.Context, _ int32, id int32, in AccountInput) (CheckResult, error) {
	if strings.TrimSpace(in.IMAPHost) == "" {
		return CheckResult{}, &BadInput{"Enter the address of the incoming mail server, for example mail.example.com."}
	}
	f.checkID = id
	f.checkInput = &in
	if f.check != nil {
		return *f.check, nil
	}
	return CheckResult{IMAP: CheckOutcome{OK: true}, SMTP: CheckOutcome{OK: true}}, nil
}

// The list's own controls (#206). The fake answers what the route needs to keep
// its shape: an order written, a primary flag moved, and the addresses the
// Aliases subpage reads.
func (f *fakeConsole) ReorderAccounts(_ context.Context, _ int32, ids []int32) error {
	f.reordered = ids
	return nil
}

func (f *fakeConsole) SetPrimaryAccount(_ context.Context, _ int32, id int32) (AccountSettings, error) {
	f.primaryID = id
	return AccountSettings{ID: id, IsPrimary: true, Flags: AccountFlags{Send: true}}, nil
}

func (f *fakeConsole) SavePreferences(_ context.Context, _ int32, id int32, in AccountPreferences) (AccountSettings, error) {
	f.preferences = &in
	f.preferencesID = id
	return AccountSettings{ID: id}, nil
}

func (f *fakeConsole) Aliases(_ context.Context, _ int32) ([]Alias, error) {
	return f.aliases, nil
}

func testHandler(t *testing.T) (*Handler, *fakeConsole) {
	t.Helper()
	var key [32]byte
	key[0] = 7
	svc := newFakeConsole()
	return NewHandler(svc, NewSessions(key)), svc
}

func do(t *testing.T, h *Handler, method, path, body string, contentType string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	rec := httptest.NewRecorder()
	mux := http.NewServeMux()
	h.Register(mux)
	mux.ServeHTTP(rec, req)
	return rec
}

func sessionCookie(t *testing.T, rec *httptest.ResponseRecorder) *http.Cookie {
	t.Helper()
	for _, c := range rec.Result().Cookies() {
		if c.Name == CookieName {
			return c
		}
	}
	t.Fatalf("no %s cookie in %v", CookieName, rec.Result().Header.Values("Set-Cookie"))
	return nil
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("body is not JSON: %v (%s)", err, rec.Body.String())
	}
	return out
}

// A fresh installation must offer the setup form, and a browser with no cookie
// must not read as signed in.
func TestSessionStateAsksForSetup(t *testing.T) {
	h, _ := testHandler(t)

	rec := do(t, h, http.MethodGet, "/api/auth/session", "", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200", rec.Code)
	}
	body := decodeBody(t, rec)
	if body["setupRequired"] != true {
		t.Fatalf("setupRequired = %v, want true", body["setupRequired"])
	}
	if body["user"] != nil {
		t.Fatalf("user = %v, want null before sign-in", body["user"])
	}
}

// Setup signs the first person in, and a second attempt is refused with a
// sentence rather than accepted.
func TestSetupTwice(t *testing.T) {
	h, svc := testHandler(t)
	body := `{"email":"owner@plmail.test","password":"correct horse","nameFirst":"Muafa",` +
		`"nameLast":"R","imapUser":"owner@plmail.test","imapHost":"mail.plmail.test","imapPort":993}`

	first := do(t, h, http.MethodPost, "/api/auth/setup", body, "application/json")
	if first.Code != http.StatusOK {
		t.Fatalf("first setup: status %d, want 200: %s", first.Code, first.Body.String())
	}
	cookie := sessionCookie(t, first)
	if cookie.Value == "" {
		t.Fatal("setup answered no session cookie")
	}

	state := do(t, h, http.MethodGet, "/api/auth/session", "", "", cookie)
	session := decodeBody(t, state)
	if session["setupRequired"] != false {
		t.Fatalf("setupRequired = %v after setup, want false", session["setupRequired"])
	}
	if user, _ := session["user"].(map[string]any); user == nil || user["email"] != "owner@plmail.test" {
		t.Fatalf("session user = %v, want the owner", session["user"])
	}

	second := do(t, h, http.MethodPost, "/api/auth/setup", body, "application/json")
	if second.Code != http.StatusConflict {
		t.Fatalf("second setup: status %d, want 409: %s", second.Code, second.Body.String())
	}
	if msg, _ := decodeBody(t, second)["error"].(string); msg == "" {
		t.Fatal("second setup answered no message")
	}
	if svc.setups != 1 {
		t.Fatalf("service handled %d setups, want 1", svc.setups)
	}
}

// The cookie the login answers with is the session: it must be unreadable to
// scripts, survive a top-level navigation, and carry nothing a tamper can use.
func TestLoginSetsSealedCookie(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", NameFirst: "Muafa", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"

	rec := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}

	cookie := sessionCookie(t, rec)
	if !cookie.HttpOnly {
		t.Error("cookie is not HttpOnly")
	}
	if cookie.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie SameSite = %v, want Lax", cookie.SameSite)
	}
	if cookie.Path != "/" {
		t.Errorf("cookie path = %q, want /", cookie.Path)
	}
	if strings.Contains(cookie.Value, "owner@plmail.test") || strings.Contains(cookie.Value, "uid") {
		t.Errorf("cookie value is readable: %q", cookie.Value)
	}
}

// A wrong password is a 401 with a readable sentence, never a 500 and never an
// empty body. Both "no such address" and "wrong password" answer the same way.
func TestLoginWrongPassword(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"

	for _, body := range []string{
		`{"email":"owner@plmail.test","password":"wrong"}`,
		`{"email":"nobody@plmail.test","password":"correct horse"}`,
	} {
		rec := do(t, h, http.MethodPost, "/api/auth/login", body, "application/json")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status %d, want 401", body, rec.Code)
		}
		msg, _ := decodeBody(t, rec)["error"].(string)
		if msg != "Wrong email address or password." {
			t.Fatalf("%s: message %q", body, msg)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Fatalf("%s: a refused login set a cookie", body)
		}
	}
}

// A cross-site form post cannot send application/json, so the state-changing
// routes refuse anything else.
func TestLoginRefusesNonJSON(t *testing.T) {
	h, _ := testHandler(t)
	rec := do(t, h, http.MethodPost, "/api/auth/login",
		"email=owner%40plmail.test&password=x", "application/x-www-form-urlencoded")
	if rec.Code != http.StatusUnsupportedMediaType {
		t.Fatalf("status %d, want 415", rec.Code)
	}
}

func signedIn(t *testing.T, h *Handler) *http.Cookie {
	t.Helper()
	rec := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("login: status %d: %s", rec.Code, rec.Body.String())
	}
	return sessionCookie(t, rec)
}

// The list shows what the owner can recognise, and the secret exists only in the
// answer that minted it.
func TestMintShowsSecretOnce(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"
	cookie := signedIn(t, h)

	empty := do(t, h, http.MethodGet, "/api/app-passwords", "", "", cookie)
	if empty.Code != http.StatusOK {
		t.Fatalf("list: status %d: %s", empty.Code, empty.Body.String())
	}
	if tokens, _ := decodeBody(t, empty)["appPasswords"].([]any); len(tokens) != 0 {
		t.Fatalf("list before mint = %v, want empty", tokens)
	}

	minted := do(t, h, http.MethodPost, "/api/app-passwords", `{"name":"Phone"}`, "application/json", cookie)
	if minted.Code != http.StatusOK {
		t.Fatalf("mint: status %d: %s", minted.Code, minted.Body.String())
	}
	body := decodeBody(t, minted)
	secret, _ := body["secret"].(string)
	if !strings.HasPrefix(secret, AppPasswordPrefix) {
		t.Fatalf("secret = %q, want the plmail_ prefix", secret)
	}

	listed := do(t, h, http.MethodGet, "/api/app-passwords", "", "", cookie)
	if strings.Contains(listed.Body.String(), secret) {
		t.Fatal("the list repeated the secret")
	}
	if strings.Contains(listed.Body.String(), `"secret"`) {
		t.Fatalf("the list carries a secret field: %s", listed.Body.String())
	}
	tokens, _ := decodeBody(t, listed)["appPasswords"].([]any)
	if len(tokens) != 1 {
		t.Fatalf("list after mint = %v, want one row", tokens)
	}
	row, _ := tokens[0].(map[string]any)
	if row["name"] != "Phone" || row["hint"] != "abcdef" {
		t.Fatalf("row = %v", row)
	}
}

func TestRevokeAppPassword(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"
	cookie := signedIn(t, h)

	minted := do(t, h, http.MethodPost, "/api/app-passwords", `{"name":"Phone"}`, "application/json", cookie)
	id := int(decodeBody(t, minted)["appPassword"].(map[string]any)["id"].(float64))

	first := do(t, h, http.MethodDelete, "/api/app-passwords/"+strconv.Itoa(id), "", "", cookie)
	if first.Code != http.StatusNoContent {
		t.Fatalf("revoke: status %d, want 204: %s", first.Code, first.Body.String())
	}
	second := do(t, h, http.MethodDelete, "/api/app-passwords/"+strconv.Itoa(id), "", "", cookie)
	if second.Code != http.StatusNotFound {
		t.Fatalf("second revoke: status %d, want 404", second.Code)
	}
	if msg, _ := decodeBody(t, second)["error"].(string); msg == "" {
		t.Fatal("404 carried no message")
	}

	listed := decodeBody(t, do(t, h, http.MethodGet, "/api/app-passwords", "", "", cookie))
	row := listed["appPasswords"].([]any)[0].(map[string]any)
	if row["revokedAt"] == nil {
		t.Fatalf("revoked row = %v, want revokedAt set", row)
	}
}

func TestAppPasswordsNeedSession(t *testing.T) {
	h, _ := testHandler(t)
	for _, call := range []struct{ method, path, body string }{
		{http.MethodGet, "/api/app-passwords", ""},
		{http.MethodPost, "/api/app-passwords", `{"name":"Phone"}`},
		{http.MethodDelete, "/api/app-passwords/1", ""},
	} {
		rec := do(t, h, call.method, call.path, call.body, "application/json")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s: status %d, want 401", call.method, call.path, rec.Code)
		}
	}
}

// A cookie sealed before a restart must still open after it, which is the whole
// reason the session lives in the cookie and not in a map.
func TestSessionSurvivesRestart(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"
	cookie := signedIn(t, h)

	var key [32]byte
	key[0] = 7
	restarted := NewHandler(svc, NewSessions(key))
	state := decodeBody(t, do(t, restarted, http.MethodGet, "/api/auth/session", "", "", cookie))
	user, _ := state["user"].(map[string]any)
	if user == nil || user["email"] != "owner@plmail.test" {
		t.Fatalf("session after restart = %v, want the owner", state["user"])
	}

	// Another key is another installation: the same cookie must not open.
	var other [32]byte
	other[0] = 9
	stranger := NewHandler(svc, NewSessions(other))
	state = decodeBody(t, do(t, stranger, http.MethodGet, "/api/auth/session", "", "", cookie))
	if state["user"] != nil {
		t.Fatalf("a cookie sealed with another key opened: %v", state["user"])
	}
}

func TestLogoutClearsCookie(t *testing.T) {
	h, _ := testHandler(t)
	rec := do(t, h, http.MethodPost, "/api/auth/logout", "", "")
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status %d, want 204", rec.Code)
	}
	cookie := sessionCookie(t, rec)
	if cookie.Value != "" || cookie.MaxAge >= 0 {
		t.Fatalf("logout cookie = %+v, want an expired empty cookie", cookie)
	}
}

// A login on an account that has a second factor needs the code. The password
// alone is a 401 that says which field is missing, and the answer carries
// twoFactorRequired so the screen can draw it instead of reporting a refusal.
func TestLoginSecondFactor(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"
	svc.twoFactorCode = "123456"

	for _, tc := range []struct {
		body    string
		message string
	}{
		{`{"email":"owner@plmail.test","password":"correct horse"}`, "Enter the code from your authenticator app."},
		{`{"email":"owner@plmail.test","password":"correct horse","code":"000000"}`, "That code is not valid. Use the next one, or a recovery code."},
	} {
		rec := do(t, h, http.MethodPost, "/api/auth/login", tc.body, "application/json")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s: status %d, want 401", tc.body, rec.Code)
		}
		body := decodeBody(t, rec)
		if body["twoFactorRequired"] != true {
			t.Fatalf("%s: twoFactorRequired = %v, want true", tc.body, body["twoFactorRequired"])
		}
		if body["error"] != tc.message {
			t.Fatalf("%s: message %q, want %q", tc.body, body["error"], tc.message)
		}
		if len(rec.Result().Cookies()) != 0 {
			t.Fatalf("%s: a login without its second factor set a cookie", tc.body)
		}
	}

	rec := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse","code":"123456"}`, "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	sessionCookie(t, rec)
}

// Enrolment answers a QR and the URI a camera reads, then the recovery codes once
// the code proves the secret. Both routes need a session: the QR is the secret.
func TestTwoFactorEnrolmentRoutes(t *testing.T) {
	h, svc := testHandler(t)

	for _, path := range []string{"/api/two-factor/begin", "/api/two-factor/confirm"} {
		rec := do(t, h, http.MethodPost, path, `{"code":"123456"}`, "application/json")
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s without a session: status %d, want 401", path, rec.Code)
		}
	}
	if svc.enrolmentBegins != 0 {
		t.Fatalf("an unauthenticated request reached the service %d times", svc.enrolmentBegins)
	}

	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = "correct horse"
	cookie := sessionCookie(t, do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json"))
	// The account only gains its second factor after this login, which is the state
	// the enrolment panel is opened in.
	svc.twoFactorCode = "123456"

	rec := do(t, h, http.MethodPost, "/api/two-factor/begin", "", "application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("begin: status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	for field, prefix := range map[string]string{
		"otpauthUrl": "otpauth://totp/",
		"qr":         "data:image/png;base64,",
		"secret":     "",
	} {
		value, _ := body[field].(string)
		if !strings.HasPrefix(value, prefix) || value == "" {
			t.Errorf("%s = %q, want a value starting %q", field, value, prefix)
		}
	}

	rec = do(t, h, http.MethodPost, "/api/two-factor/confirm", `{"code":"000000"}`, "application/json", cookie)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("confirm with a wrong code: status %d, want 400", rec.Code)
	}
	if len(rec.Result().Cookies()) != 0 {
		t.Error("a rejected confirmation changed the session")
	}

	rec = do(t, h, http.MethodPost, "/api/two-factor/confirm", `{"code":"123456"}`, "application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("confirm: status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	codes, _ := decodeBody(t, rec)["recoveryCodes"].([]any)
	if len(codes) == 0 {
		t.Fatalf("confirm answered no recovery codes: %s", rec.Body.String())
	}
}
