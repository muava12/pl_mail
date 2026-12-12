package admin

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/selftest"
)

// report is one run's rows, built here so the route is what this test drives.
func report() selftest.Report {
	return selftest.Report{
		At:     "2026-01-01T00:00:00Z",
		Passed: 1,
		Failed: 1,
		Checks: []selftest.Check{
			{Key: "db", Title: "Database", Status: selftest.Pass, Detail: "48 tables, extensions vector"},
			{Key: "imap:a@plmail.test", Title: "IMAP login a@plmail.test", Status: selftest.Fail, Detail: "login a: invalid credentials"},
		},
	}
}

// The self test is a second way into the instance's own health, so it is the same
// door as the queue: 401 without a session, 403 for a session that is not an
// operator, and the rows themselves only for one that is.
func TestTheSelfTestRouteIsBehindTheAdminRole(t *testing.T) {
	sessions := auth.NewSessions([32]byte{7, 8, 9})
	cases := []struct {
		name   string
		cookie bool
		roles  string
		want   int
	}{
		{name: "no session at all", cookie: false, roles: `["ROLE_ADMIN"]`, want: http.StatusUnauthorized},
		{name: "a signed-in person", cookie: true, roles: `["ROLE_USER"]`, want: http.StatusForbidden},
		{name: "an operator", cookie: true, roles: `["ROLE_USER","ROLE_ADMIN"]`, want: http.StatusOK},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mux := http.NewServeMux()
			(&Handler{
				Source:   fakeSource{row: fakeRow{roles: tc.roles}},
				Sessions: sessions,
				SelfTest: func(context.Context) selftest.Report { return report() },
			}).Register(mux)

			req := httptest.NewRequest(http.MethodGet, "/api/admin/selftest", nil)
			if tc.cookie {
				req.AddCookie(sessionCookie(t, sessions, 4))
			}
			rec := httptest.NewRecorder()
			mux.ServeHTTP(rec, req)

			if rec.Code != tc.want {
				t.Fatalf("status %d, want %d (body %s)", rec.Code, tc.want, rec.Body.String())
			}
			if tc.want != http.StatusOK {
				return
			}
			var body selftest.Report
			if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
				t.Fatalf("decode the report: %v", err)
			}
			if len(body.Checks) != 2 || body.Failed != 1 || body.Passed != 1 {
				t.Fatalf("report %+v", body)
			}
			if body.Checks[1].Status != selftest.Fail || body.Checks[1].Detail == "" {
				t.Fatalf("failed row lost its error: %+v", body.Checks[1])
			}
		})
	}
}

// A server with no self test wired says so rather than answering an empty report
// that reads like a healthy instance.
func TestTheSelfTestRouteSaysSoWhenNothingIsWired(t *testing.T) {
	sessions := auth.NewSessions([32]byte{1, 1, 1})
	mux := http.NewServeMux()
	(&Handler{
		Source:   fakeSource{row: fakeRow{roles: `["ROLE_ADMIN"]`}},
		Sessions: sessions,
	}).Register(mux)

	req := httptest.NewRequest(http.MethodGet, "/api/admin/selftest", nil)
	req.AddCookie(sessionCookie(t, sessions, 2))
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)

	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
}
