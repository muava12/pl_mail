package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/webui"
)

// fixtureWebroot writes a minimal built bundle: a Vite manifest and one asset.
func fixtureWebroot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"src/main.tsx":{"file":"assets/main-abc123.js","css":["assets/main-abc123.css"],"isEntry":true}}`
	if err := os.WriteFile(filepath.Join(root, ".vite", "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "main-abc123.js"), []byte("console.log('shell')"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

// newTestServer serves the web routes buildMux registers, without the database
// buildMux opens: the shell, its assets and the health check need none.
func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	ui, err := webui.New(fixtureWebroot(t))
	if err != nil {
		t.Fatalf("webui.New: %v", err)
	}
	mux := http.NewServeMux()
	registerWebRoutes(mux, ui)
	return httptest.NewServer(mux)
}

func TestHealthz(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	res, err := http.Get(s.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", res.StatusCode)
	}
}

func TestShellAndAssets(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	req, _ := http.NewRequest(http.MethodGet, s.URL+"/threads", nil)
	req.AddCookie(&http.Cookie{Name: "plmail_theme", Value: "dark"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /threads: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", res.StatusCode)
	}
	body := make([]byte, 2048)
	n, _ := res.Body.Read(body)
	page := string(body[:n])
	for _, want := range []string{`data-theme="dark"`, `/assets/main-abc123.js`, `/assets/main-abc123.css`, `id="root"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("shell missing %q:\n%s", want, page)
		}
	}

	asset, err := http.Get(s.URL + "/assets/main-abc123.js")
	if err != nil {
		t.Fatalf("GET asset: %v", err)
	}
	defer asset.Body.Close()
	if asset.StatusCode != http.StatusOK {
		t.Fatalf("asset status %d, want 200", asset.StatusCode)
	}
}

func TestUnknownAPIPathIsNotShell(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	res, err := http.Get(s.URL + "/jmap/nope")
	if err != nil {
		t.Fatalf("GET /jmap/nope: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("got status %d, want 404 for an API path", res.StatusCode)
	}
}

// fakeAuthDB answers UserByID without a database: the guard under test only needs
// "a row exists" and "no row exists".
type fakeAuthDB struct{ missing bool }

func (fakeAuthDB) Begin(context.Context) (pgx.Tx, error) { return nil, errors.New("unused") }
func (fakeAuthDB) Exec(context.Context, string, ...any) (pgconn.CommandTag, error) {
	return pgconn.CommandTag{}, errors.New("unused")
}
func (fakeAuthDB) Query(context.Context, string, ...any) (pgx.Rows, error) {
	return nil, errors.New("unused")
}
func (d fakeAuthDB) QueryRow(context.Context, string, ...any) pgx.Row { return fakeUserRow(d) }

// guardHash is the stored password hash the fake row carries. The cookie these
// tests mint is bound to it, and a cookie bound to another one is the session a
// reset ends.
const guardHash = "$argon2id$v=19$m=65536,t=3,p=1$c2FsdA$a2V5"

type fakeUserRow struct{ missing bool }

func (r fakeUserRow) Scan(dest ...any) error {
	if r.missing {
		return pgx.ErrNoRows
	}
	*dest[0].(*int32) = 7
	*dest[1].(*string) = "guard@plmail.test"
	*dest[2].(*string) = "Guard"
	*dest[3].(*string) = "Test"
	if len(dest) > 4 {
		*dest[4].(*string) = guardHash
	}
	return nil
}

// A view route reads one person's mail, so it must not answer an anonymous
// request. This is the guard both /api/calendar/events and /api/mail/search wear.
func TestViewRoutesRequireTheSessionCookie(t *testing.T) {
	sessions := auth.NewSessions([32]byte{9})

	t.Run("no cookie", func(t *testing.T) {
		called := false
		h := requireSession(sessions, auth.NewService(fakeAuthDB{}))(func(http.ResponseWriter, *http.Request, auth.User) {
			called = true
		})
		rec := httptest.NewRecorder()
		h(rec, httptest.NewRequest(http.MethodGet, "/api/calendar/events", nil))
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("no cookie -> %d, want 401", rec.Code)
		}
		if called {
			t.Fatal("the guarded handler ran without a session")
		}
		if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "application/json") {
			t.Fatalf("401 answered %q, want JSON the shell can read", ct)
		}
	})

	t.Run("cookie for a deleted user", func(t *testing.T) {
		sealed, err := sessions.Seal(sessions.New(7, "guard@plmail.test", guardHash))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		called := false
		h := requireSession(sessions, auth.NewService(fakeAuthDB{missing: true}))(func(http.ResponseWriter, *http.Request, auth.User) {
			called = true
		})
		req := httptest.NewRequest(http.MethodGet, "/api/mail/search", nil)
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: sealed})
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusUnauthorized || called {
			t.Fatalf("deleted user -> %d called=%v, want 401 and no handler", rec.Code, called)
		}
	})

	t.Run("valid session", func(t *testing.T) {
		sealed, err := sessions.Seal(sessions.New(7, "guard@plmail.test", guardHash))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		var got auth.User
		h := requireSession(sessions, auth.NewService(fakeAuthDB{}))(func(w http.ResponseWriter, _ *http.Request, user auth.User) {
			got = user
			w.WriteHeader(http.StatusOK)
		})
		req := httptest.NewRequest(http.MethodGet, "/api/calendar/events", nil)
		req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: sealed})
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("valid session -> %d, want 200", rec.Code)
		}
		// The route reads one person's mail, so the guard has to hand that person
		// on: without the row it would have to guess an account.
		if got.ID != 7 || got.Email != "guard@plmail.test" {
			t.Fatalf("user = %+v, want the row the cookie names", got)
		}
	})
}

// A call that names another user's account must be refused with the type a client
// switches on, and never answered with data. The library sends every method error
// as serverFail (go-jmapserver@v0.1.4 server.go:245-250), so the refusal is built
// here, before the library reads the request.
func TestForeignAccountIsRefusedWithAccountNotFound(t *testing.T) {
	owned := map[string]bool{"7": true}
	body := []byte(`{"methodCalls":[
		["Email/query",{"accountId":"7"},"a"],
		["Email/get",{"accountId":"9","ids":["1"]},"b"]
	]}`)

	responses := foreignRefusal(parseCalls(body), owned)
	if responses == nil {
		t.Fatal("a call that names account 9 was not refused")
	}
	raw, err := json.Marshal(responses)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var got [][3]json.RawMessage
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if len(got) != 2 {
		t.Fatalf("got %d responses, want one per call", len(got))
	}

	// The offending call: the reference's type and its sentence, and no result.
	var refused struct {
		Type        string `json:"type"`
		Description string `json:"description"`
	}
	if err := json.Unmarshal(got[1][1], &refused); err != nil {
		t.Fatalf("decode refusal: %v", err)
	}
	if refused.Type != "accountNotFound" {
		t.Fatalf("type = %q, want accountNotFound", refused.Type)
	}
	if refused.Description != `No account "9" for this user.` {
		t.Fatalf("description = %q", refused.Description)
	}

	// The call that stayed in scope: it did not run, and it says so rather than
	// answering as if nothing else in the request was refused.
	var skipped struct {
		Type string `json:"type"`
	}
	if err := json.Unmarshal(got[0][1], &skipped); err != nil {
		t.Fatalf("decode skipped call: %v", err)
	}
	if skipped.Type != "serverFail" {
		t.Fatalf("in-scope call answered %q, want serverFail", skipped.Type)
	}
}

// The same request, with every call naming an account the credential owns, is the
// library's to answer.
func TestRequestNamingOnlyOwnedAccountsIsNotRefused(t *testing.T) {
	owned := map[string]bool{"7": true, "8": true}
	body := []byte(`{"methodCalls":[["Email/query",{"accountId":"8"},"a"]]}`)
	if responses := foreignRefusal(parseCalls(body), owned); responses != nil {
		t.Fatalf("a request for an owned account was refused: %v", responses)
	}
}

// The session document's URLs are built from the request, not from the listen
// address: a client cannot use http://:8099/jmap/api/ (issue #52).
func TestRequestBaseURLNamesTheOriginTheClientReached(t *testing.T) {
	for name, tc := range map[string]struct {
		url, host, forwarded, want string
	}{
		"host":            {url: "/.well-known/jmap", host: "mail.otomates.my.id", want: "http://mail.otomates.my.id"},
		"forwarded https": {url: "/.well-known/jmap", host: "mail.otomates.my.id", forwarded: "https", want: "https://mail.otomates.my.id"},
		"forwarded http":  {url: "/.well-known/jmap", host: "127.0.0.1:8099", forwarded: "http", want: "http://127.0.0.1:8099"},
		"port kept":       {url: "/.well-known/jmap", host: "localhost:8099", want: "http://localhost:8099"},
		"junk forwarded":  {url: "/.well-known/jmap", host: "mail.otomates.my.id", forwarded: "gopher", want: "http://mail.otomates.my.id"},
		"no host":         {url: "/.well-known/jmap", want: ""},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, tc.url, nil)
			req.Host = tc.host
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-Proto", tc.forwarded)
			}
			if got := requestBaseURL(req); got != tc.want {
				t.Fatalf("base URL = %q, want %q", got, tc.want)
			}
		})
	}
}

// The scoping check must read the credential exactly as the library reads it, or a
// request it let through would be answered as somebody else.
func TestCredentialPairReadsTheLibrariesShapes(t *testing.T) {
	for name, tc := range map[string]struct {
		header, query, wantUser, wantPass string
	}{
		"basic":            {header: "Basic " + base64.StdEncoding.EncodeToString([]byte("a@plmail.test:plmail_secret")), wantUser: "a@plmail.test", wantPass: "plmail_secret"},
		"bearer with user": {header: "Bearer a@plmail.test:plmail_secret", wantUser: "a@plmail.test", wantPass: "plmail_secret"},
		"bearer bare":      {header: "Bearer plmail_secret", wantUser: "", wantPass: "plmail_secret"},
		"query token":      {query: "?access_token=b@plmail.test:plmail_other", wantUser: "b@plmail.test", wantPass: "plmail_other"},
		"none":             {},
	} {
		t.Run(name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodGet, "/jmap/api/"+tc.query, nil)
			if tc.header != "" {
				req.Header.Set("Authorization", tc.header)
			}
			user, pass := credentialPair(req)
			if user != tc.wantUser || pass != tc.wantPass {
				t.Fatalf("pair = %q/%q, want %q/%q", user, pass, tc.wantUser, tc.wantPass)
			}
		})
	}
}

// The queue loop is the lifetime the process has: a cancelled context ends it,
// and the pass it interrupts sees that same cancellation rather than a context
// of its own (issue #171).
func TestSendQueueLoopStopsOnCancelledContext(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var passes atomic.Int64
	ran := make(chan struct{}, 1)
	done := make(chan struct{})
	go func() {
		defer close(done)
		sendQueueLoop(ctx, time.Millisecond, func(passCtx context.Context) error {
			if passCtx != ctx {
				t.Error("the pass got a context of its own, not the loop's")
			}
			passes.Add(1)
			select {
			case ran <- struct{}{}:
			default:
			}
			// A pool that is not there: the loop logs it and keeps going.
			return errors.New("no queue in this test")
		})
	}()

	select {
	case <-ran:
	case <-time.After(2 * time.Second):
		t.Fatal("the loop never ran a pass")
	}

	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("the loop kept running after its context was cancelled")
	}

	stopped := passes.Load()
	time.Sleep(10 * time.Millisecond) // several ticks: a loop that only stopped noticing shows up here
	if after := passes.Load(); after != stopped {
		t.Errorf("the loop ran %d more passes after it returned", after-stopped)
	}
}
