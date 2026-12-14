//go:build integration

package sync

import (
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

func fixtureMailbox(t *testing.T, s *store.Store) int32 {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("sync-test-%d@plmail.test", time.Now().UnixNano())

	var userID, accountID, mailboxID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Sync', 'Test', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap') RETURNING id`,
		email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', 4242, true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}
	return mailboxID
}

// A failure mid-page must leave the ledger where the page started, and the next
// run must converge to a full import without storing anything twice.
func TestImportResumesAfterFailureMidPage(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox := fixtureMailbox(t, s)
	src := NewFakeSource(10)
	src.FailAfter(4) // page size 3: page 2 dies after its first message

	im := &Importer{Store: s, Source: src, PageSize: 3}
	if err := im.Run(ctx, mailbox); !errors.Is(err, ErrPageFailed) {
		t.Fatalf("first run: err = %v, want ErrPageFailed", err)
	}

	l, err := s.Ledger(ctx, mailbox)
	if err != nil {
		t.Fatalf("ledger: %v", err)
	}
	if l.ImportFloorUID != 7 {
		t.Fatalf("floor after failed page = %d, want 7 (page 1 committed, page 2 not)", l.ImportFloorUID)
	}

	if err := im.Run(ctx, mailbox); err != nil {
		t.Fatalf("second run: %v", err)
	}
	l, _ = s.Ledger(ctx, mailbox)
	if l.ImportFloorUID != 0 || l.ImportRemaining != 0 {
		t.Fatalf("after resume: %+v", l)
	}
	if l.LastSeenUID != 10 {
		t.Fatalf("last seen uid after full import = %d, want 10 (the mailbox top)", l.LastSeenUID)
	}
	rows, err := s.CountMessages(ctx, mailbox)
	if err != nil {
		t.Fatalf("count messages: %v", err)
	}
	if rows != 10 {
		t.Fatalf("message rows = %d, want 10", rows)
	}
	vectors, err := s.SearchVectorPresent(ctx, mailbox)
	if err != nil {
		t.Fatalf("search vectors: %v", err)
	}
	if vectors != 10 {
		t.Fatalf("search_vector filled for %d rows, want 10", vectors)
	}

	if got := src.DistinctFetched(); got != 10 {
		t.Fatalf("distinct fetched = %d, want 10 (fetched: %v)", got, src.Fetched())
	}
	for uid, n := range src.Fetched() {
		if n > 2 {
			t.Fatalf("uid %d fetched %d times; the failed page may be refetched once, not more", uid, n)
		}
	}
}

func TestImportHeldByAnotherWorker(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox := fixtureMailbox(t, s)
	claim, err := s.ClaimMailbox(ctx, mailbox)
	if err != nil {
		t.Fatalf("claim: %v", err)
	}
	defer claim.Release(ctx)

	im := &Importer{Store: s, Source: NewFakeSource(3), PageSize: 2}
	if err := im.Run(ctx, mailbox); !errors.Is(err, ErrHeld) {
		t.Fatalf("run while claimed: err = %v, want ErrHeld", err)
	}
}

// Main states once per package whether this run has a database, instead of every
// test in it failing with a dial error (#178).
func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
