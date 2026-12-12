//go:build integration

package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

// settingsPassword is what the fixture writes into the user's password column. It
// is not an argon2id string on purpose: a session cookie carries a print of the
// stored value, so any stable string proves the binding.
const settingsPassword = "x"

// settingsClient is the browser side of the two screens #89 adds: a mux with the
// routes on it, one sealed session cookie, and a helper per request.
type settingsClient struct {
	t     *testing.T
	mux   *http.ServeMux
	store *store.Store
	user  int32
	accID int32
	box   *auth.Sessions
	email string
}

func newSettingsClient(t *testing.T, st *store.Store) settingsClient {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("settings-test-%d@plmail.test", time.Now().UnixNano())

	c := settingsClient{t: t, mux: http.NewServeMux(), store: st, email: email}

	var key [32]byte
	copy(key[:], []byte("0123456789abcdef0123456789abcdef"))
	c.box = auth.NewSessions(key)

	if err := st.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, $2, 'Settings', 'Test', now(), now()) RETURNING id`,
		email, settingsPassword).Scan(&c.user); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, c.user)
	})
	if err := st.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}', 'imap') RETURNING id`,
		email, c.user).Scan(&c.accID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	var inboxID int32
	if err := st.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', 4242, true, true, now(), now(), $1) RETURNING id`,
		c.accID).Scan(&inboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}

	(&MailSettings{Store: st, Sessions: c.box}).Register(c.mux)
	return c
}

func (c settingsClient) cookie() *http.Cookie {
	c.t.Helper()
	// The cookie is bound to the value in the row's password column, because a
	// reset that changes it must end this cookie.
	value, err := c.box.Seal(c.box.New(c.user, c.email, settingsPassword))
	if err != nil {
		c.t.Fatalf("seal session: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: value}
}

// do sends one request as the signed-in person and answers the recorder.
func (c settingsClient) do(method, path, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(c.cookie())
	rec := httptest.NewRecorder()
	c.mux.ServeHTTP(rec, req)
	return rec
}

// A filter saved on the screen is in the row the import evaluates, and the screen
// reads it back with the folders and labels it can pick from.
func TestFilterRoutesPersistTheRule(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	// The routes need *store.Store, which testPool is not; open one over the same
	// database so the test drives the same handler the binary serves.
	st, err := store.Open(ctx, dsnOf(t, pool))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)

	c := newSettingsClient(t, st)

	read := c.do(http.MethodGet, "/api/filters", "")
	if read.Code != http.StatusOK {
		t.Fatalf("read filters: %d %s", read.Code, read.Body.String())
	}
	var before filtersBody
	if err := json.Unmarshal(read.Body.Bytes(), &before); err != nil {
		t.Fatalf("decode read: %v", err)
	}
	if len(before.Rules) != 0 {
		t.Fatalf("a fresh user has %d rules, want 0", len(before.Rules))
	}
	if len(before.Mailboxes) == 0 {
		t.Fatal("the screen got no folders to file into")
	}

	archive := before.Mailboxes[0].ID
	saved := c.do(http.MethodPut, "/api/filters", fmt.Sprintf(
		`{"name":"Invoices","conditions":{"from":"billing@acme.example","subject":"invoice"},"actions":[{"type":"moveToFolder","mailboxId":%d},{"type":"markRead"}],"enabled":true}`,
		archive))
	if saved.Code != http.StatusOK {
		t.Fatalf("save filter: %d %s", saved.Code, saved.Body.String())
	}
	var rule filterView
	if err := json.Unmarshal(saved.Body.Bytes(), &rule); err != nil {
		t.Fatalf("decode save: %v", err)
	}
	if rule.ID == 0 || rule.Name != "Invoices" {
		t.Fatalf("saved rule = %+v", rule)
	}

	// The row, not the answer, is what the import reads.
	rows, err := st.RulesForAccount(ctx, c.accID)
	if err != nil {
		t.Fatalf("read rules: %v", err)
	}
	if len(rows) != 1 || rows[0].Name != "Invoices" {
		t.Fatalf("account has %d rules, want the one saved", len(rows))
	}

	// A rule this port cannot carry out is refused, and the row stays as it was.
	bad := c.do(http.MethodPut, "/api/filters",
		`{"name":"Nope","conditions":{"to":"someone@example.test"},"actions":[{"type":"markRead"}]}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("a condition this port cannot match was saved: %d %s", bad.Code, bad.Body.String())
	}

	removed := c.do(http.MethodDelete, fmt.Sprintf("/api/filters/%d", rule.ID), "")
	if removed.Code != http.StatusNoContent {
		t.Fatalf("delete filter: %d %s", removed.Code, removed.Body.String())
	}
	if rows, err = st.RulesForAccount(ctx, c.accID); err != nil || len(rows) != 0 {
		t.Fatalf("after delete: %d rules, err %v", len(rows), err)
	}
}

// The responder's switch, template and period survive a reload of the screen.
func TestVacationRoutesRoundTrip(t *testing.T) {
	ctx := context.Background()
	pool := testPool(t)
	st, err := store.Open(ctx, dsnOf(t, pool))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)

	c := newSettingsClient(t, st)

	read := c.do(http.MethodGet, "/api/vacation", "")
	if read.Code != http.StatusOK {
		t.Fatalf("read vacation: %d %s", read.Code, read.Body.String())
	}
	var fresh vacationBody
	if err := json.Unmarshal(read.Body.Bytes(), &fresh); err != nil {
		t.Fatalf("decode read: %v", err)
	}
	if fresh.Enabled {
		t.Fatalf("a fresh account has the responder on: %+v", fresh)
	}

	saved := c.do(http.MethodPut, "/api/vacation",
		`{"enabled":true,"subject":"Away","body":"Back on Monday.","periodDays":7}`)
	if saved.Code != http.StatusOK {
		t.Fatalf("save vacation: %d %s", saved.Code, saved.Body.String())
	}

	// Out of the row, not out of the handler's memory.
	stored, err := st.VacationSettingsOf(ctx, c.user, c.accID)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if !stored.Enabled || stored.Subject != "Away" || stored.Body != "Back on Monday." || stored.PeriodDays != 7 {
		t.Fatalf("row holds %+v", stored)
	}

	// A period outside the bounds is refused rather than clamped silently.
	bad := c.do(http.MethodPut, "/api/vacation",
		`{"enabled":true,"subject":"Away","body":"Back.","periodDays":400}`)
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("an out-of-range period was saved: %d %s", bad.Code, bad.Body.String())
	}
}

// Signed out, both screens answer 401 instead of somebody else's settings.
func TestSettingsRoutesNeedASession(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, dsnOf(t, testPool(t)))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)

	mux := http.NewServeMux()
	(&MailSettings{Store: st, Sessions: auth.NewSessions([32]byte{})}).Register(mux)
	for _, path := range []string{"/api/filters", "/api/vacation"} {
		req := httptest.NewRequest(http.MethodGet, path, strings.NewReader(""))
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("%s answered %d without a session, want 401", path, rec.Code)
		}
	}
}

// dsnOf reads the DSN the pool was opened with, so a test can open the *store.Store
// the routes need over the same database.
func dsnOf(t *testing.T, pool *pgxpool.Pool) string {
	t.Helper()
	config := pool.Config().ConnConfig
	return fmt.Sprintf("postgres://%s:%s@%s:%d/%s?sslmode=disable",
		config.User, config.Password, config.Host, config.Port, config.Database)
}
