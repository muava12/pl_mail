package admin

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// fakeHash is the stored password hash this fake row carries. The cookie a test
// mints is bound to it, and one bound to anything else is the stale session the
// reset tests in internal/auth and cmd/plmail describe.
const fakeHash = "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$a2V5"

// fakeRow answers the two columns of the user row this package reads before it
// decides: the roles text and the password hash, or the error a broken database
// answers with.
type fakeRow struct {
	roles string
	hash  string
	err   error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	roles, ok := dest[0].(*[]byte)
	if !ok {
		return errors.New("expected *[]byte")
	}
	*roles = []byte(r.roles)
	if len(dest) < 2 {
		return nil
	}
	hash, ok := dest[1].(*string)
	if !ok {
		return errors.New("expected *string")
	}
	if r.hash == "" {
		*hash = fakeHash
		return nil
	}
	*hash = r.hash
	return nil
}

// fakeSource is one user row and nothing else. The queue routes are not driven
// through it: their counts come from the real tables in the integration test.
type fakeSource struct {
	row fakeRow
}

func (f fakeSource) QueryRow(context.Context, string, ...any) pgx.Row { return f.row }

func (f fakeSource) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("the queue is not read in this test")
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
		name   string
		roles  string
		cookie bool
		want   int
	}{
		{name: "no session at all", roles: `["ROLE_ADMIN"]`, cookie: false, want: http.StatusUnauthorized},
		{name: "a signed-in person", roles: `["ROLE_USER"]`, cookie: true, want: http.StatusForbidden},
		{name: "an operator", roles: `["ROLE_USER","ROLE_ADMIN"]`, cookie: true, want: http.StatusOK},
		{name: "a role list nobody can read", roles: `not json`, cookie: true, want: http.StatusForbidden},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			(&Handler{Source: fakeSource{row: fakeRow{roles: tc.roles}}, Sessions: sessions, Push: NewPush()}).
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
		Source:   fakeSource{row: fakeRow{err: pgx.ErrNoRows}},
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
