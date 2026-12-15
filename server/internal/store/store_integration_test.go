//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"sync/atomic"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// openTestStore opens the pool for one test and registers the close with
// t.Cleanup, never with defer. A deferred Close runs before any t.Cleanup, so a
// fixture that cleaned its rows up in t.Cleanup found a closed pool and deleted
// nothing. t.Cleanup runs last-registered-first, so the deletes registered after
// this one run before the pool goes away.
func openTestStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// openIsolatedStore is openTestStore on a schema of the test's own holding
// empty copies of the named tables (testdb.SchemaDSN), for a test that counts a
// whole table. The database under test is shared with every other package of
// the run, so an exact count over all of it is a count somebody else can change
// (#235); the copy starts empty and only this test writes to it. Name every
// table the code under test reads or writes: a query that reaches a table the
// copy does not hold reads the shared one, and the count is back to being racy.
func openIsolatedStore(t *testing.T, tables ...string) *Store {
	t.Helper()
	s, err := Open(context.Background(), testdb.SchemaDSN(t, tables...))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// fixtureSeq keeps two fixtures in one process apart, so a run cannot collide
// with itself. The timestamp keeps separate runs apart, so a run cannot collide
// with one that leaked rows before this fix.
var fixtureSeq atomic.Int64

func fixtureEmail(prefix string) string {
	return fmt.Sprintf("%s-%d-%d@plmail.test", prefix, time.Now().UnixNano(), fixtureSeq.Add(1))
}

// cleanupUser removes a fixture user and everything the test wrote under it.
//
// The order matters. account.usr_id is a plain foreign key, not ON DELETE
// CASCADE, so deleting the user first fails and leaves every row behind. The
// account goes first, the schema cascades from it to mailboxes, messages, parts,
// locations and threads, then the user row goes. Errors are reported, not
// dropped: a cleanup that fails must fail the test, not leak silently.
func cleanupUser(t *testing.T, s *Store, userID int32) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		if _, err := s.pool.Exec(ctx, `DELETE FROM account WHERE usr_id = $1`, userID); err != nil {
			t.Errorf("cleanup: delete account of user %d: %v", userID, err)
			return
		}
		if _, err := s.pool.Exec(ctx, `DELETE FROM "user" WHERE id = $1`, userID); err != nil {
			t.Errorf("cleanup: delete user %d: %v", userID, err)
		}
	})
}

// fixture creates a user, an account and two mailboxes in the frozen schema and
// returns the mailbox ids. Cleanup removes the user, which cascades to its
// account, mailboxes, messages and locations.
func fixture(t *testing.T, s *Store) (mailboxA, mailboxB int32) {
	t.Helper()
	ctx := context.Background()
	email := fixtureEmail("store-test")

	var userID int32
	err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Store', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)

	var accountID int32
	err = s.pool.QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID)
	if err != nil {
		t.Fatalf("insert account: %v", err)
	}

	for _, target := range []*int32{&mailboxA, &mailboxB} {
		err = s.pool.QueryRow(ctx, `
			INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled,
			                     created_at, updated_at, account_id)
			VALUES ('INBOX', 'INBOX', true, true, now(), now(), $1)
			RETURNING id`, accountID).Scan(target)
		if err != nil {
			t.Fatalf("insert mailbox: %v", err)
		}
	}
	return mailboxA, mailboxB
}

// fixtureMailboxWithAccount is fixture plus the account id, which threading needs.
func fixtureMailboxWithAccount(t *testing.T, s *Store) (mailboxID, accountID int32) {
	t.Helper()
	ctx := context.Background()
	email := fixtureEmail("thread-test")

	var userID int32
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Thread', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap') RETURNING id`,
		email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', 7, true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}
	return mailboxID, accountID
}

func TestLedgerRoundTrip(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	a, _ := fixture(t, s)

	if err := s.BeginImport(ctx, a, 1234, 500, 50); err != nil {
		t.Fatalf("begin import: %v", err)
	}
	l, err := s.Ledger(ctx, a)
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	if l.UIDValidity != 1234 || l.ImportFloorUID != 500 || l.ImportRemaining != 50 {
		t.Fatalf("after begin: %+v", l)
	}

	// A page completes: the floor drops to the page's lowest minus one, and last
	// seen uid rises to the page's highest.
	if err := s.AdvanceImport(ctx, a, 450, 500, 10); err != nil {
		t.Fatalf("advance: %v", err)
	}
	l, _ = s.Ledger(ctx, a)
	if l.ImportFloorUID != 450 || l.LastSeenUID != 500 || l.ImportRemaining != 10 {
		t.Fatalf("after advance: %+v", l)
	}

	// A replayed lower page must not rewind last seen uid.
	if err := s.AdvanceImport(ctx, a, 400, 450, 12); err != nil {
		t.Fatalf("advance replay: %v", err)
	}
	l, _ = s.Ledger(ctx, a)
	if l.LastSeenUID != 500 {
		t.Fatalf("last seen uid rewound: %+v", l)
	}

	if err := s.FinishImport(ctx, a); err != nil {
		t.Fatalf("finish: %v", err)
	}
	l, _ = s.Ledger(ctx, a)
	if l.ImportFloorUID != 0 || l.ImportRemaining != 0 {
		t.Fatalf("after finish: %+v", l)
	}
}

func TestClaimExcludesSecondWorker(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	a, b := fixture(t, s)

	first, err := s.ClaimMailbox(ctx, a)
	if err != nil {
		t.Fatalf("first claim: %v", err)
	}
	if _, err := s.ClaimMailbox(ctx, a); !errors.Is(err, ErrBusy) {
		t.Fatalf("second claim on the same mailbox: err = %v, want ErrBusy", err)
	}

	// A different mailbox is a different claim.
	other, err := s.ClaimMailbox(ctx, b)
	if err != nil {
		t.Fatalf("claim other mailbox: %v", err)
	}
	other.Release(ctx)

	first.Release(ctx)
	again, err := s.ClaimMailbox(ctx, a)
	if err != nil {
		t.Fatalf("reclaim after release: %v", err)
	}
	again.Release(ctx)
}

func TestSchemaFacts(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	f, err := s.SchemaFacts(ctx)
	if err != nil {
		t.Fatalf("facts: %v", err)
	}
	if f.Tables < 90 {
		t.Fatalf("tables = %d, want the frozen schema (94)", f.Tables)
	}
	want := map[string]bool{"btree_gist": false, "pg_trgm": false, "vector": false}
	for _, e := range f.Extensions {
		if _, ok := want[e]; ok {
			want[e] = true
		}
	}
	for ext, seen := range want {
		if !seen {
			t.Fatalf("extension %s missing, got %v", ext, f.Extensions)
		}
	}
}

func TestNormalizeSubject(t *testing.T) {
	for in, want := range map[string]string{
		"Hello":            "hello",
		"Re: Hello":        "hello",
		"RE: Fwd:  Hello ": "hello",
		"Aw: Termin":       "termin",
		"回复: 会议":           "会议",
		"  spaced   out  ": "spaced out",
	} {
		if got := NormalizeSubject(in); got != want {
			t.Fatalf("NormalizeSubject(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestThreadingByReferencesAndSubject(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	mailbox, accountID := fixtureMailboxWithAccount(t, s)

	// Parent, then a reply that names it in References.
	parent, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		MessageID: "parent@example.test",
		Subject:   "Bookshelf dimensions",
		Text:      "The alcove is 182cm.",
		Date:      time.Date(2026, 10, 2, 10, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("save parent: %v", err)
	}
	if err := s.ThreadMessage(ctx, parent); err != nil {
		t.Fatalf("thread parent: %v", err)
	}

	reply, err := s.SaveMessage(ctx, mailbox, accountID, 2, mailparse.Parsed{
		MessageID:  "reply@example.test",
		Subject:    "Re: Bookshelf dimensions",
		References: []string{"parent@example.test"},
		Text:       "Confirmed.",
		Date:       time.Date(2026, 10, 2, 11, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("save reply: %v", err)
	}
	if err := s.ThreadMessage(ctx, reply); err != nil {
		t.Fatalf("thread reply: %v", err)
	}

	// A different subject with no references starts its own thread.
	other, err := s.SaveMessage(ctx, mailbox, accountID, 3, mailparse.Parsed{
		MessageID: "other@example.test",
		Subject:   "Something else",
		Text:      "unrelated",
		Date:      time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("save other: %v", err)
	}
	if err := s.ThreadMessage(ctx, other); err != nil {
		t.Fatalf("thread other: %v", err)
	}

	// Replaying threading must not inflate the counters.
	if err := s.ThreadMessage(ctx, reply); err != nil {
		t.Fatalf("re-thread reply: %v", err)
	}

	threads, err := s.Threads(ctx, accountID)
	if err != nil {
		t.Fatalf("threads: %v", err)
	}
	if len(threads) != 2 {
		t.Fatalf("threads = %d, want 2: %+v", len(threads), threads)
	}

	var bookshelf *ThreadSummary
	for i := range threads {
		if threads[i].MessageCount == 2 {
			bookshelf = &threads[i]
		}
	}
	if bookshelf == nil {
		t.Fatalf("no thread with 2 messages: %+v", threads)
	}
	if bookshelf.UnreadCount != 2 {
		t.Fatalf("unread = %d, want 2", bookshelf.UnreadCount)
	}
	if bookshelf.Subject != "Bookshelf dimensions" {
		t.Fatalf("thread subject = %q", bookshelf.Subject)
	}
	if bookshelf.Method != ThreadByReferences {
		t.Fatalf("threading method = %q, want %q", bookshelf.Method, ThreadByReferences)
	}
}

// Main states once per package whether this run has a database, instead of every
// test in it failing with a dial error (#178).
func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
