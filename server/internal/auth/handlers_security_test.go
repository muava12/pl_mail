package auth

import (
	"context"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
)

// routePassword is what every account in this file signs in with.
const routePassword = "correct horse"

// Settings → Security (#133): the three routes the screen reads and writes.
//
// The fake console below carries the state these routes care about: whether the
// factor is on, how many recovery codes are left, and the password each account
// answers to. Every test here goes through the real Handler, the real session
// cookie and the real password print, so a route that minted a cookie for the hash
// it replaced would fail the session test rather than pass it.

// --- fake console, second half ---

func (f *fakeConsole) TwoFactorStatus(context.Context, int32) (TwoFactorStatus, error) {
	return TwoFactorStatus{Enabled: f.twoFactorOn, RecoveryCodesRemaining: f.recoveryCodes}, nil
}

func (f *fakeConsole) DisableTwoFactor(_ context.Context, _ int32, code string) error {
	if !f.twoFactorOn {
		return ErrNoSecondFactor
	}
	if strings.TrimSpace(code) == "" {
		return &BadInput{"Enter a code from your authenticator app, or one of your recovery codes."}
	}
	if code != f.twoFactorCode {
		return ErrWrongCode
	}
	// The code that turned the factor off is spent with the factor: leaving it
	// accepted would be a code that works twice.
	f.twoFactorOn = false
	f.recoveryCodes = 0
	f.twoFactorCode = ""
	return nil
}

func (f *fakeConsole) ChangePassword(_ context.Context, userID int32, currentPassword, nextPassword string) (User, error) {
	user, ok := f.users[userID]
	if !ok {
		return User{}, ErrNoUser
	}
	if len(nextPassword) < MinPasswordLen {
		return User{}, &BadInput{"Use a password of at least 8 characters."}
	}
	if currentPassword != f.passwords[user.Email] {
		return User{}, ErrWrongPassword
	}
	f.passwords[user.Email] = nextPassword
	f.passwordChanges++
	// A stored hash that is no longer the one the cookie printed is what ends a
	// session, so the fake moves it and the route has to answer a cookie for the
	// new print to keep the caller signed in.
	user.PasswordHash = fakeHash + strconv.Itoa(f.passwordChanges)
	f.users[userID] = user
	return user, nil
}

// --- helpers ---

// securityOwner returns the handler, its fake console and a session cookie for
// owner@plmail.test.
func securityOwner(t *testing.T) (*Handler, *fakeConsole, *http.Cookie) {
	t.Helper()
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = routePassword

	rec := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json")
	if rec.Code != http.StatusOK {
		t.Fatalf("sign in: status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	return h, svc, sessionCookie(t, rec)
}

// sessionUser answers the user the session route names for one cookie, or nil.
func sessionUser(t *testing.T, h *Handler, cookie *http.Cookie) any {
	t.Helper()
	rec := do(t, h, http.MethodGet, "/api/auth/session", "", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("session state: status %d, want 200", rec.Code)
	}
	return decodeBody(t, rec)["user"]
}

// --- tests ---

// Each route answers 401 to a browser with no cookie, and reaches nothing: the
// state a screen cannot read is not a state it can change either.
func TestSecurityRoutesNeedASession(t *testing.T) {
	h, svc := testHandler(t)
	svc.setupNeeded = false
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.passwords["owner@plmail.test"] = routePassword
	svc.twoFactorOn = true
	svc.twoFactorCode = "123456"

	cases := []struct{ method, path, body string }{
		{http.MethodGet, "/api/auth/twofactor", ""},
		{http.MethodDelete, "/api/auth/twofactor", `{"code":"123456"}`},
		{http.MethodPost, "/api/auth/password",
			`{"currentPassword":"correct horse","newPassword":"another horse"}`},
	}
	for _, c := range cases {
		rec := do(t, h, c.method, c.path, c.body, "application/json")
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: status %d, want 401", c.method, c.path, rec.Code)
		}
	}
	if !svc.twoFactorOn || svc.passwordChanges != 0 {
		t.Errorf("an unauthenticated request changed the account: on=%v changes=%d",
			svc.twoFactorOn, svc.passwordChanges)
	}
}

// The status route answers what the account has, and asking it never stages a
// secret: begin does, and on a confirmed account begin is what suspends the
// prompt. A screen that read the state that way would switch the factor off.
func TestTwoFactorStatusReadsWithoutStaging(t *testing.T) {
	h, svc, cookie := securityOwner(t)

	rec := do(t, h, http.MethodGet, "/api/auth/twofactor", "", "", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["enabled"] != false || body["recoveryCodesRemaining"] != float64(0) {
		t.Fatalf("status = %v, want {enabled:false, recoveryCodesRemaining:0}", body)
	}

	// The account gains its factor and nine unspent codes, and the route reports
	// both.
	svc.twoFactorOn = true
	svc.twoFactorCode = "123456"
	svc.recoveryCodes = 9

	rec = do(t, h, http.MethodGet, "/api/auth/twofactor", "", "", cookie)
	body = decodeBody(t, rec)
	if body["enabled"] != true || body["recoveryCodesRemaining"] != float64(9) {
		t.Fatalf("status = %v, want {enabled:true, recoveryCodesRemaining:9}", body)
	}
	if svc.enrolmentBegins != 0 {
		t.Errorf("reading the state staged a secret %d times", svc.enrolmentBegins)
	}
}

// Turning the factor off needs a current code. Without one, or with the wrong one,
// nothing changes; with the right one the account has no second step, and a second
// disable is a 409 because there is nothing left to turn off.
func TestDisableTwoFactorNeedsACurrentCode(t *testing.T) {
	h, svc, cookie := securityOwner(t)
	svc.twoFactorOn = true
	svc.twoFactorCode = "123456"
	svc.recoveryCodes = 10

	if rec := do(t, h, http.MethodDelete, "/api/auth/twofactor", `{}`, "application/json", cookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("disable without a code: status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if rec := do(t, h, http.MethodDelete, "/api/auth/twofactor", `{"code":"000000"}`, "application/json", cookie); rec.Code != http.StatusBadRequest {
		t.Fatalf("disable with a wrong code: status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	if !svc.twoFactorOn {
		t.Fatal("a refused code turned the second step off")
	}

	rec := do(t, h, http.MethodDelete, "/api/auth/twofactor", `{"code":"123456"}`, "application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("disable: status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	body := decodeBody(t, rec)
	if body["enabled"] != false || body["recoveryCodesRemaining"] != float64(0) {
		t.Fatalf("disable answered %v, want the state it left: {enabled:false, recoveryCodesRemaining:0}", body)
	}
	if codesDropped := do(t, h, http.MethodGet, "/api/auth/twofactor", "", "", cookie); !strings.Contains(codesDropped.Body.String(), `"enabled":false`) {
		t.Fatalf("status after disable = %s, want enabled false", codesDropped.Body.String())
	}

	// The code that turned the factor off is spent, so a second disable is not a
	// second change: there is no factor left for any code to prove.
	again := do(t, h, http.MethodDelete, "/api/auth/twofactor", `{"code":"123456"}`, "application/json", cookie)
	if again.Code != http.StatusConflict {
		t.Fatalf("a second disable: status %d, want 409: %s", again.Code, again.Body.String())
	}
}

// A change asks for the password it replaces, and the floor the setup form enforces
// applies to the new one as well.
func TestChangePasswordAsksForTheCurrentOne(t *testing.T) {
	h, svc, cookie := securityOwner(t)

	short := do(t, h, http.MethodPost, "/api/auth/password",
		`{"currentPassword":"correct horse","newPassword":"short"}`, "application/json", cookie)
	if short.Code != http.StatusBadRequest {
		t.Fatalf("a short password: status %d, want 400: %s", short.Code, short.Body.String())
	}
	if !strings.Contains(short.Body.String(), strconv.Itoa(MinPasswordLen)) {
		t.Errorf("the refusal does not name the floor: %s", short.Body.String())
	}

	wrong := do(t, h, http.MethodPost, "/api/auth/password",
		`{"currentPassword":"wrong horse","newPassword":"another horse"}`, "application/json", cookie)
	if wrong.Code != http.StatusBadRequest {
		t.Fatalf("a wrong current password: status %d, want 400: %s", wrong.Code, wrong.Body.String())
	}
	if len(wrong.Result().Cookies()) != 0 {
		t.Error("a refused change re-minted the session")
	}
	if svc.passwordChanges != 0 {
		t.Fatalf("a refused change reached the service %d times", svc.passwordChanges)
	}
	if sessionUser(t, h, cookie) == nil {
		t.Fatal("a refused change ended the session it was refused in")
	}
}

// The change ends the sessions that came before it. The cookie carries a print of
// the password hash, so the old cookie stops answering, and the route's own
// Set-Cookie is what keeps the browser that asked signed in.
func TestPasswordChangeEndsEarlierSessions(t *testing.T) {
	h, svc, cookie := securityOwner(t)
	// A second browser on the same account, signed in with the same password: the
	// session a change must end is not a special one.
	other := sessionCookie(t, do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json"))
	if sessionUser(t, h, other) == nil {
		t.Fatal("the second browser was not signed in before the change")
	}

	rec := do(t, h, http.MethodPost, "/api/auth/password",
		`{"currentPassword":"correct horse","newPassword":"another horse"}`, "application/json", cookie)
	if rec.Code != http.StatusOK {
		t.Fatalf("change: status %d, want 200: %s", rec.Code, rec.Body.String())
	}
	if svc.passwordChanges != 1 {
		t.Fatalf("the change reached the service %d times, want 1", svc.passwordChanges)
	}

	fresh := sessionCookie(t, rec)
	if sessionUser(t, h, fresh) == nil {
		t.Fatal("the browser that changed the password was signed out by its own change")
	}
	for name, stale := range map[string]*http.Cookie{"the cookie it replaced": cookie, "the other browser": other} {
		if user := sessionUser(t, h, stale); user != nil {
			t.Errorf("%s still answers as %v after the change", name, user)
		}
	}

	// The new password is the one that signs in, and the old one is not.
	if rec := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json"); rec.Code != http.StatusUnauthorized {
		t.Errorf("sign in with the replaced password: status %d, want 401", rec.Code)
	}
	if rec := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"another horse"}`, "application/json"); rec.Code != http.StatusOK {
		t.Errorf("sign in with the new password: status %d, want 200: %s", rec.Code, rec.Body.String())
	}
}

// The change writes the password and nothing else: the sealed columns are not part
// of it, and a route cannot re-seal a secret it never read. The statement lives in
// internal/store (#172), so the file this test reads is the store's.
func TestChangePasswordNamesOnlyThePassword(t *testing.T) {
	source, err := readSource("../store/auth_users.go")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(source, `UPDATE "user" SET password = $2, updated_at = now()`) {
		t.Error("the password change no longer names password and updated_at alone")
	}
	for _, column := range []string{"imap_password", "smtp_password", "totp_secret", "backup_codes"} {
		if strings.Contains(source, column) {
			t.Errorf("the password change writes %s, which it has no reason to touch", column)
		}
	}
}

// readSource reads one file of this package, so a test can state a property of a
// statement that a fake console cannot observe.
func readSource(name string) (string, error) {
	body, err := os.ReadFile(name)
	return string(body), err
}
