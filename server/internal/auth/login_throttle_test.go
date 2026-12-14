package auth

import (
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

// The sign-in route's throttle (#176). These prove the three things a guess loop
// must meet: a refusal once the cap is reached, a correct password refused inside
// the same window, and the window that ends all of it.

// loginClock is a hand-wound clock for the route's gate.
type loginClock struct{ at time.Time }

func (c *loginClock) now() time.Time { return c.at }

// throttledHandler is a handler whose gate measures the window on a clock this test
// moves, so no test waits fifteen minutes.
func throttledHandler(t *testing.T) (*Handler, *fakeConsole, *loginClock) {
	t.Helper()
	h, svc := testHandler(t)
	clock := &loginClock{at: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
	h.logins.Now = clock.now
	return h, svc, clock
}

// wrongLogin is one attempt with a password that is not the one stored.
func wrongLogin(t *testing.T, h *Handler) *http.Response {
	t.Helper()
	rec := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"not the password"}`, "application/json")
	return rec.Result()
}

// A wrong password repeated answers 401 until the cap, then 429 with a wait, and
// the right password is refused inside the same window.
func TestLoginThrottleRefusesAGuessLoop(t *testing.T) {
	h, svc, clock := throttledHandler(t)
	svc.passwords["owner@plmail.test"] = "correct horse"
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}

	for attempt := 1; attempt <= loginFailures; attempt++ {
		res := wrongLogin(t, h)
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d answered %d, want 401", attempt, res.StatusCode)
		}
	}

	// The cap has been reached, so the next attempt is not even checked.
	refused := wrongLogin(t, h)
	if refused.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("attempt %d answered %d, want 429", loginFailures+1, refused.StatusCode)
	}
	hint := refused.Header.Get("Retry-After")
	if _, err := strconv.Atoi(hint); err != nil || hint == "" {
		t.Fatalf("the 429 carried Retry-After %q, want a number of seconds", hint)
	}
	body := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"not the password"}`, "application/json").Body.String()
	if !strings.Contains(body, "Try again in") {
		t.Fatalf("the 429 body reads %q, want a hint a screen can show", body)
	}

	// The right password is still refused: a wall that let it through would hand a
	// guesser a free oracle on the one attempt that matters.
	right := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json")
	if right.Code != http.StatusTooManyRequests {
		t.Fatalf("the right password inside the window answered %d, want 429", right.Code)
	}
	if len(right.Result().Cookies()) != 0 {
		t.Fatal("a throttled sign-in set a cookie")
	}

	// The window ends, and the same address signs in with the right password.
	clock.at = clock.at.Add(loginWindow + time.Second)
	accepted := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json")
	if accepted.Code != http.StatusOK {
		t.Fatalf("the right password after the window answered %d, want 200: %s",
			accepted.Code, accepted.Body.String())
	}
}

// The gate is keyed on one address and one caller: an address that is refused does
// not refuse another, and another caller may still try the same address.
func TestLoginThrottleKeysOneAddressPerCaller(t *testing.T) {
	h, svc, _ := throttledHandler(t)
	svc.passwords["owner@plmail.test"] = "correct horse"
	svc.passwords["other@plmail.test"] = "other horse"
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}
	svc.users[2] = User{ID: 2, Email: "other@plmail.test", PasswordHash: fakeHash}

	for attempt := 0; attempt <= loginFailures; attempt++ {
		wrongLogin(t, h)
	}

	// Another address from the same caller is untouched.
	if res := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"other@plmail.test","password":"other horse"}`, "application/json"); res.Code != http.StatusOK {
		t.Fatalf("another address answered %d, want 200", res.Code)
	}
}

// A right password clears what it cleared: eight wrong attempts, a success, then
// eight more still do not reach the cap.
func TestLoginThrottleForgetsOnASuccess(t *testing.T) {
	h, svc, _ := throttledHandler(t)
	svc.passwords["owner@plmail.test"] = "correct horse"
	svc.users[1] = User{ID: 1, Email: "owner@plmail.test", PasswordHash: fakeHash}

	for attempt := 0; attempt < loginFailures-2; attempt++ {
		wrongLogin(t, h)
	}
	if res := do(t, h, http.MethodPost, "/api/auth/login",
		`{"email":"owner@plmail.test","password":"correct horse"}`, "application/json"); res.Code != http.StatusOK {
		t.Fatalf("the right password before the cap answered %d, want 200", res.Code)
	}
	for attempt := 0; attempt < loginFailures-2; attempt++ {
		if res := wrongLogin(t, h); res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("attempt %d after a success answered %d, want 401: the row was not cleared",
				attempt+1, res.StatusCode)
		}
	}
}
