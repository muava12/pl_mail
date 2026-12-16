//go:build integration

package imap_test

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Two mail accounts, two real IMAP servers, one person (#218).
//
// The servers are imapmemserver, in this process and over a real socket: the
// runner dials them through the same code a host's mailbox server is read with,
// so what this proves is the wiring, not a stub. The owner's own second mailbox
// is not used here, and cannot be: these credentials do not exist on it.

// memLiteral is an IMAP literal that reads once, in order: the in-memory server
// appends what this hands it.
type memLiteral struct {
	r    *bytes.Reader
	size int64
}

func memLiteralOf(b []byte) memLiteral { return memLiteral{r: bytes.NewReader(b), size: int64(len(b))} }

func (l memLiteral) Read(p []byte) (int, error) { return l.r.Read(p) }
func (l memLiteral) Size() int64                { return l.size }

// startServer runs one in-process IMAP server with n messages in its INBOX and
// answers its address.
func startServer(t *testing.T, user string, n int) string {
	t.Helper()

	mem := imapmemserver.NewUser(user, "secret")
	if err := mem.Create("INBOX", nil); err != nil {
		t.Fatalf("create INBOX for %s: %v", user, err)
	}
	for i := 0; i < n; i++ {
		body := fmt.Sprintf("From: sender%d@example.test\r\nTo: %s\r\nSubject: %s message %d\r\n"+
			"Message-Id: <%s-%d@example.test>\r\nDate: Mon, 02 Nov 2026 0%d:00:00 +0800\r\n\r\n"+
			"body %d\r\n", i+1, user, user, i+1, user, i+1, i%9+1, i+1)
		if _, err := mem.Append("INBOX", memLiteralOf([]byte(body)), &goimap.AppendOptions{}); err != nil {
			t.Fatalf("append %d for %s: %v", i, user, err)
		}
	}

	srv := imapserver.New(&imapserver.Options{
		InsecureAuth: true,
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return imapmemserver.NewUserSession(mem), nil, nil
		},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })
	return ln.Addr().String()
}

// secondAccount adds another mail account to the person of f, pointed at the IMAP
// server at addr, and answers its row id.
func secondAccount(t *testing.T, s *store.Store, f fixture, addr, email string) int32 {
	t.Helper()

	key, err := enc.KeyFromEnv()
	if err != nil {
		t.Fatalf("encryption key: %v", err)
	}
	sealed, err := enc.Seal("secret", key)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	host, port := splitHostPort(t, addr)

	var id int32
	if err := s.DB().QueryRow(context.Background(), `
		INSERT INTO account (username, email, auth_type, password, imap_host, imap_port,
		                     imap_encryption, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, $2, 'password', $3, $4, $5, 'none', now(), now(), $6, false,
		        '{}'::json, 'imap') RETURNING id`,
		email, email, sealed, host, port, f.userID).Scan(&id); err != nil {
		t.Fatalf("insert second account: %v", err)
	}
	return id
}

// pointAt makes the fixture's own account speak to a real in-process server. The
// fixture's row names mail.example.test, which nothing answers.
func pointAt(t *testing.T, s *store.Store, accountID int32, addr, user string) {
	t.Helper()

	key, err := enc.KeyFromEnv()
	if err != nil {
		t.Fatalf("encryption key: %v", err)
	}
	sealed, err := enc.Seal("secret", key)
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	host, port := splitHostPort(t, addr)
	if _, err := s.DB().Exec(context.Background(), `
		UPDATE account SET username = $2, email = $2, password = $3, imap_host = $4,
		                   imap_port = $5, imap_encryption = 'none'
		WHERE id = $1`, accountID, user, sealed, host, port); err != nil {
		t.Fatalf("point account %d at the server: %v", accountID, err)
	}
}

// TestTwoAccountsImportOnTheirOwnWorkers is the ticket's first and named check:
// a second account syncs on its own worker, with its own ledger row and its own
// message count, and one account's held claim does not stop the other.
func TestTwoAccountsImportOnTheirOwnWorkers(t *testing.T) {
	s := openStore(t)
	f := newFixture(t, s)
	ctx := context.Background()

	first := startServer(t, "first@plmail.test", 3)
	second := startServer(t, "second@plmail.test", 5)
	pointAt(t, s, f.account, first, "first@plmail.test")
	other := secondAccount(t, s, f, second, "second@plmail.test")

	runner := &imap.Runner{Store: s, PageSize: 2}

	// Another worker holds the first account's mailbox claim, so its pass cannot
	// start. The second account's pass must still finish: one worker per account.
	held, err := s.ClaimMailbox(ctx, ensureInbox(t, s, f.account))
	if err != nil {
		t.Fatalf("hold the first account's claim: %v", err)
	}

	if err := runner.StartForUser(ctx, f.userID); err != nil {
		t.Fatalf("start: %v", err)
	}

	done := waitFor(t, runner, f.userID, other, imap.StateDone)
	if done.Stored != 5 {
		t.Fatalf("second account stored = %d, want 5", done.Stored)
	}
	if done.Account != "second@plmail.test" {
		t.Fatalf("second account state names %q", done.Account)
	}

	// The first account is still held: its state says running and its ledger has
	// not moved, which is what "the other account did not wait for it" means.
	stuck, err := runner.StateForAccount(ctx, f.userID, f.account)
	if err != nil {
		t.Fatalf("state of the held account: %v", err)
	}
	if stuck.Stored != 0 {
		t.Fatalf("held account stored = %d, want 0: its claim was held by another worker", stuck.Stored)
	}

	held.Release(ctx)
	if err := runner.StartForUser(ctx, f.userID); err != nil {
		t.Fatalf("restart after the claim was released: %v", err)
	}
	finished := waitFor(t, runner, f.userID, f.account, imap.StateDone)
	if finished.Stored != 3 {
		t.Fatalf("first account stored = %d, want 3", finished.Stored)
	}

	// Two ledger rows, two counts, and each message row names the account it
	// arrived on: nothing about either mailbox is shared.
	for account, want := range map[int32]int{f.account: 3, other: 5} {
		var (
			mailboxes int
			messages  int
		)
		if err := s.DB().QueryRow(ctx,
			`SELECT count(*) FROM mailbox WHERE account_id = $1 AND full_path = 'INBOX'`,
			account).Scan(&mailboxes); err != nil {
			t.Fatalf("mailbox rows of account %d: %v", account, err)
		}
		if mailboxes != 1 {
			t.Fatalf("account %d has %d INBOX rows, want 1", account, mailboxes)
		}
		if err := s.DB().QueryRow(ctx,
			`SELECT count(*) FROM message WHERE account_id = $1`, account).Scan(&messages); err != nil {
			t.Fatalf("message rows of account %d: %v", account, err)
		}
		if messages != want {
			t.Fatalf("account %d holds %d messages, want %d", account, messages, want)
		}
	}

	// The screen's answer lists both, each with its own count.
	states, err := runner.StatesForUser(ctx, f.userID)
	if err != nil {
		t.Fatalf("states: %v", err)
	}
	if len(states) != 2 {
		t.Fatalf("states = %d, want one per account", len(states))
	}
	byAccount := map[int32]imap.State{}
	for _, state := range states {
		byAccount[state.AccountID] = state
	}
	if byAccount[f.account].Stored != 3 || byAccount[other].Stored != 5 {
		t.Fatalf("per-account counts = %d and %d, want 3 and 5",
			byAccount[f.account].Stored, byAccount[other].Stored)
	}
}

// TestImportRouteScopesToItsOwnAccounts: the row's route answers that account's
// state, and an account the person does not own is 404 rather than somebody
// else's ledger.
func TestImportRouteScopesToItsOwnAccounts(t *testing.T) {
	s := openStore(t)
	f := newFixture(t, s)
	stranger := newFixture(t, s)

	runner := &imap.Runner{Store: s}
	mux := http.NewServeMux()
	runner.Register(mux, func(*http.Request) (int32, bool) { return f.userID, true })
	server := httptest.NewServer(mux)
	defer server.Close()

	one := importStates(t, server.URL+"/api/mail/import?account="+itoa(f.account))
	if len(one) != 1 || one[0].AccountID != f.account {
		t.Fatalf("states of account %d = %+v, want one row for it", f.account, one)
	}

	resp, err := http.Get(server.URL + "/api/mail/import?account=" + itoa(stranger.account))
	if err != nil {
		t.Fatalf("get foreign: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("GET another person's account = %d, want 404", resp.StatusCode)
	}
	var body map[string]string
	if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
		t.Fatalf("decode: %v", err)
	}
	if body["error"] == "" {
		t.Fatalf("no sentence for the refusal: %+v", body)
	}

	// The list is every account of the person, in one envelope.
	all := importStates(t, server.URL)
	if len(all) != 1 || all[0].AccountID != f.account {
		t.Fatalf("states = %+v, want this person's one account", all)
	}
}

// ensureInbox answers the account's INBOX row, making it when it is missing.
func ensureInbox(t *testing.T, s *store.Store, accountID int32) int32 {
	t.Helper()
	id, err := s.EnsureInboxMailbox(context.Background(), accountID)
	if err != nil {
		t.Fatalf("ensure inbox of account %d: %v", accountID, err)
	}
	return id
}

// splitHostPort divides the address the in-process server listens on.
func splitHostPort(t *testing.T, addr string) (string, int) {
	t.Helper()
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %q: %v", addr, err)
	}
	number := 0
	if _, err := fmt.Sscanf(port, "%d", &number); err != nil {
		t.Fatalf("port %q: %v", port, err)
	}
	return host, number
}

// itoa is strconv.Itoa for the routes above, kept local so the file reads as URLs.
func itoa(n int32) string { return fmt.Sprintf("%d", n) }
