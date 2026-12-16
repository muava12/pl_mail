//go:build integration

package imap_test

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The runner opens the stored password with APP_ENCRYPTION_KEY, which it reads
// once per process. Setting it here keeps that path real: the fixture seals the
// password the way setup does, and the runner has to open it back.
func TestMain(m *testing.M) {
	if os.Getenv("APP_ENCRYPTION_KEY") == "" {
		// base64 of 32 bytes; not a secret, and this process only.
		_ = os.Setenv("APP_ENCRYPTION_KEY", "cGxtYWlsLXRlc3Qta2V5LWZvci0zMi1ieXRlcy1vayE=")
	}
	os.Exit(testdb.Main(m))
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// fixture is one person with one account and the sealed mail password setup would
// have written. It creates no mailbox: the runner is what makes the INBOX row,
// which is the case an installation set up before #75 is in.
type fixture struct {
	userID  int32
	email   string
	account int32
}

func newFixture(t *testing.T, s *store.Store) fixture {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("imap-run-%d@plmail.test", time.Now().UnixNano())

	key, err := enc.KeyFromEnv()
	if err != nil {
		t.Fatalf("encryption key: %v", err)
	}
	sealed, err := enc.Seal("mail-password", key)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}

	f := fixture{email: email}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Run', 'Ner', now(), now()) RETURNING id`,
		email).Scan(&f.userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, f.userID)
	})

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, password, imap_host, imap_port,
		                     created_at, updated_at, usr_id, is_primary, graph_delta_links,
		                     incoming_protocol)
		VALUES ($1, $2, 'password', $3, 'mail.example.test', 993, now(), now(), $4, true,
		        '{}'::json, 'imap') RETURNING id`,
		email, email, sealed, f.userID).Scan(&f.account); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	return f
}

// waitFor polls one account's answer until it reaches want, so a test never
// sleeps a fixed time and hopes.
func waitFor(t *testing.T, r *imap.Runner, userID, accountID int32, want string) imap.State {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	var last imap.State
	for time.Now().Before(deadline) {
		state, err := r.StateForAccount(context.Background(), userID, accountID)
		if err != nil {
			t.Fatalf("state: %v", err)
		}
		if state.State == want {
			return state
		}
		last = state
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("state stayed %q (%+v), want %q", last.State, last, want)
	return last
}

// importStates reads the envelope both import routes answer with: one state per
// account of the signed-in person.
func importStates(t *testing.T, base string) []imap.State {
	t.Helper()
	resp, err := http.Get(base + "/api/mail/import")
	if err != nil {
		t.Fatalf("get import: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/mail/import = %d, want 200", resp.StatusCode)
	}
	var answer struct {
		Accounts []imap.State `json:"accounts"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&answer); err != nil {
		t.Fatalf("decode: %v", err)
	}
	return answer.Accounts
}

// TestStartImportsOncePerMailbox is the ticket's first requirement: setup starts
// the import, and a second trigger while it runs does not start a second one.
func TestStartImportsOncePerMailbox(t *testing.T) {
	s := openStore(t)
	f := newFixture(t, s)

	src := sync.NewFakeSource(10)
	src.Delay = 20 * time.Millisecond

	var dials atomic.Int32
	release := make(chan struct{})
	runner := &imap.Runner{
		Store:    s,
		PageSize: 3,
		Dial: func(addr, user, password, mailbox string) (sync.Source, io.Closer, error) {
			dials.Add(1)
			if password != "mail-password" {
				return nil, nil, fmt.Errorf("password not opened: %q", password)
			}
			<-release
			return src, io.NopCloser(strings.NewReader("")), nil
		},
	}

	if err := runner.StartForUser(context.Background(), f.userID); err != nil {
		t.Fatalf("first start: %v", err)
	}
	// The second trigger arrives while the first is still dialling.
	if err := runner.StartForUser(context.Background(), f.userID); err != nil {
		t.Fatalf("second start: %v", err)
	}
	if got := dials.Load(); got != 1 {
		t.Fatalf("dial count = %d, want 1: the second trigger started a second import", got)
	}
	close(release)

	// Progress comes from the ledger: a page commits, and the screen says how many
	// of the mailbox's own total it has stored.
	deadline := time.Now().Add(15 * time.Second)
	sawProgress := false
	for time.Now().Before(deadline) && !sawProgress {
		state, err := runner.StateForAccount(context.Background(), f.userID, f.account)
		if err != nil {
			t.Fatalf("state: %v", err)
		}
		if state.State == imap.StateRunning && state.Total == 10 && state.Pages >= 1 {
			sawProgress = true
			continue
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !sawProgress {
		t.Fatalf("no running state reported pages and a total from the ledger")
	}

	done := waitFor(t, runner, f.userID, f.account, imap.StateDone)
	if done.Stored != 10 {
		t.Fatalf("stored = %d after the import, want 10", done.Stored)
	}
	if done.Account != f.email {
		t.Fatalf("account = %q, want %q", done.Account, f.email)
	}
}

// TestFailingHostAnswersItsError is the ticket's second requirement: the real
// IMAP error reaches the response, next to the account it belongs to.
func TestFailingHostAnswersItsError(t *testing.T) {
	s := openStore(t)
	f := newFixture(t, s)

	runner := &imap.Runner{
		Store: s,
		Dial: func(addr, user, password, mailbox string) (sync.Source, io.Closer, error) {
			return nil, nil, fmt.Errorf("dial %s: connection refused", addr)
		},
	}
	mux := http.NewServeMux()
	runner.Register(mux, func(*http.Request) (int32, bool) { return f.userID, true })
	server := httptest.NewServer(mux)
	defer server.Close()

	post, err := http.Post(server.URL+"/api/mail/import", "application/json", nil)
	if err != nil {
		t.Fatalf("post: %v", err)
	}
	post.Body.Close()
	if post.StatusCode != http.StatusOK {
		t.Fatalf("POST /api/mail/import = %d, want 200", post.StatusCode)
	}

	var got imap.State
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) && got.State != imap.StateFailed {
		states := importStates(t, server.URL)
		if len(states) != 1 {
			t.Fatalf("states = %d, want 1: the person owns one account", len(states))
		}
		got = states[0]
		time.Sleep(20 * time.Millisecond)
	}

	if got.State != imap.StateFailed {
		t.Fatalf("state = %q, want %q", got.State, imap.StateFailed)
	}
	if !strings.Contains(got.Error, "connection refused") || !strings.Contains(got.Error, "mail.example.test:993") {
		t.Fatalf("error = %q, want the IMAP dial failure with its host and port", got.Error)
	}
	if got.Account != f.email {
		t.Fatalf("account = %q, want %q: the error must sit next to the account", got.Account, f.email)
	}
}

// TestRetryResumesFromTheLedger is the ticket's third requirement: a failure
// leaves the pages it already stored, and the retry continues from there.
func TestRetryResumesFromTheLedger(t *testing.T) {
	s := openStore(t)
	f := newFixture(t, s)
	ctx := context.Background()

	src := sync.NewFakeSource(10)
	src.FailAfter(4) // page size 3: page 2 dies after its first message

	runner := &imap.Runner{
		Store:    s,
		PageSize: 3,
		Dial: func(addr, user, password, mailbox string) (sync.Source, io.Closer, error) {
			return src, io.NopCloser(strings.NewReader("")), nil
		},
	}

	if err := runner.StartForUser(ctx, f.userID); err != nil {
		t.Fatalf("start: %v", err)
	}
	failed := waitFor(t, runner, f.userID, f.account, imap.StateFailed)
	if !strings.Contains(failed.Error, "simulated crash") {
		t.Fatalf("error = %q, want the source's own failure", failed.Error)
	}
	if failed.Pages != 1 {
		t.Fatalf("pages = %d after the failed page, want 1 (page 1 committed, page 2 not)", failed.Pages)
	}

	// The retry is the same call the setup form makes.
	if err := runner.StartForUser(ctx, f.userID); err != nil {
		t.Fatalf("retry: %v", err)
	}
	done := waitFor(t, runner, f.userID, f.account, imap.StateDone)
	if done.Stored != 10 {
		t.Fatalf("stored = %d after the resume, want 10", done.Stored)
	}

	ledger, err := s.Ledger(ctx, mailboxOf(t, s, f.account))
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	if ledger.ImportFloorUID != 0 || ledger.LastSeenUID != 10 {
		t.Fatalf("ledger after resume: %+v, want floor 0 and last seen 10", ledger)
	}
	for uid, n := range src.Fetched() {
		if n > 2 {
			t.Fatalf("uid %d fetched %d times; the resume refetched a page it had stored", uid, n)
		}
	}
	if got := src.DistinctFetched(); got != 10 {
		t.Fatalf("distinct fetched = %d, want 10", got)
	}
}

func mailboxOf(t *testing.T, s *store.Store, accountID int32) int32 {
	t.Helper()
	var id int32
	if err := s.DB().QueryRow(context.Background(),
		`SELECT id FROM mailbox WHERE account_id = $1 AND full_path = 'INBOX'`, accountID).Scan(&id); err != nil {
		t.Fatalf("inbox mailbox: %v", err)
	}
	return id
}
