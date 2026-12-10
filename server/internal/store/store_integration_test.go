//go:build integration

package store

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"
)

func testDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app"
}

// fixture creates a user, an account and two mailboxes in the frozen schema and
// returns the mailbox ids. Cleanup removes the user, which cascades.
func fixture(t *testing.T, s *Store) (mailboxA, mailboxB int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("store-test-%d@plmail.test", time.Now().UnixNano())

	var userID int32
	err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Store', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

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

func TestLedgerRoundTrip(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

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
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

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
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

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
