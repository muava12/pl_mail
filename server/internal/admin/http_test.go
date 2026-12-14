package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

// fakeHash is the stored password hash this fake row carries. The cookie a test
// mints is bound to it, and one bound to anything else is the stale session the
// reset tests in internal/auth and cmd/plmail describe.
const fakeHash = "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$a2V5"

// fakeSource is the slice of the store these routes read: one user's answer to the
// operator question, and no queue. The roles text is parsed in internal/store now,
// so this fake answers the parsed pair; that parsing has its own test in the store
// package.
type fakeSource struct {
	operator bool
	hash     string
	err      error
}

func (f fakeSource) UserCredential(context.Context, int32) (bool, string, error) {
	hash := f.hash
	if hash == "" && f.err == nil {
		hash = fakeHash
	}
	return f.operator, hash, f.err
}

func (f fakeSource) LoadQueue(context.Context, int) (store.Queue, error) {
	return store.Queue{}, errors.New("the queue is not read in this test")
}

func sessionCookie(t *testing.T, sessions *auth.Sessions, userID int32) *http.Cookie {
	t.Helper()
	value, err := sessions.Seal(sessions.New(userID, "person@plmail.test", fakeHash))
	if err != nil {
		t.Fatalf("seal session: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: value}
}

// The route decides on the roles column, and nothing else: a session that is real
// but carries no ROLE_ADMIN must not reach the queue, and the answer says which
// refusal it is so the screen can tell "sign in" from "not for you".
func TestAnOperatorRouteRefusesASessionWithoutTheAdminRole(t *testing.T) {
	sessions := auth.NewSessions([32]byte{1, 2, 3})

	cases := []struct {
		name     string
		operator bool
		cookie   bool
		want     int
	}{
		{name: "no session at all", operator: true, cookie: false, want: http.StatusUnauthorized},
		{name: "a signed-in person", operator: false, cookie: true, want: http.StatusForbidden},
		{name: "an operator", operator: true, cookie: true, want: http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			(&Handler{Source: fakeSource{operator: tc.operator}, Sessions: sessions, Push: NewPush()}).
				Register(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/admin/push", nil)
			if tc.cookie {
				req.AddCookie(sessionCookie(t, sessions, 7))
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d (body %s)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want != http.StatusOK {
				return
			}
			var body struct {
				Open int `json:"open"`
			}
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode push answer: %v", err)
			}
			if body.Open != 0 {
				t.Fatalf("open %d with nobody connected", body.Open)
			}
		})
	}
}

// A user row that is gone is no session, which is the rule the mail routes apply.
func TestAStaleCookieIsUnauthorisedRatherThanForbidden(t *testing.T) {
	sessions := auth.NewSessions([32]byte{4, 5, 6})
	mux := http.NewServeMux()
	handler := &Handler{
		Source:   fakeSource{err: ErrNoUser},
		Sessions: sessions,
	}
	handler.Register(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/queue", nil)
	req.AddCookie(sessionCookie(t, sessions, 9))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
}

// A server without the pieces the screen reads answers 503 rather than a page
// that looks like an empty instance.
func TestTheOperatorRoutesSaySoWhenNothingIsWired(t *testing.T) {
	mux := http.NewServeMux()
	(&Handler{}).Register(mux)

	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/admin/queue", nil))

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503", rec.Code)
	}
}
