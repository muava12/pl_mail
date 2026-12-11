//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// trashMailbox adds a folder with the role a client shows as Trash. A folder is
// a row, so Trash is filed into by the same write as any other.
func trashMailbox(t *testing.T, s *Store, accountID int32) int32 {
	t.Helper()

	var id int32
	if err := s.pool.QueryRow(context.Background(), `
		INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('Trash', 'Trash', '\Trash', true, true, now(), now(), $1)
		RETURNING id`, accountID).Scan(&id); err != nil {
		t.Fatalf("insert trash: %v", err)
	}
	return id
}

// counters reads one mailbox's stored counters through the read path the client
// uses, not with a query of the test's own.
func counters(t *testing.T, s *Store, accountID, mailboxID int32) (total, unread int) {
	t.Helper()

	boxes, err := s.Mailboxes(context.Background(), accountID)
	if err != nil {
		t.Fatalf("list mailboxes: %v", err)
	}
	for _, b := range boxes {
		if b.ID == mailboxID {
			return b.Total, b.Unread
		}
	}
	t.Fatalf("mailbox %d not listed", mailboxID)
	return 0, 0
}

// A move files a message into any folder, Trash included, and both counters
// follow. Moving it to the folder it is already in keeps one location, because
// the unique index cannot: its key is (mailbox_id, imap_uid), and a moved copy
// has no UID.
func TestMoveMessageFilesIntoAnyFolder(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	inbox, accountID := fixtureMailboxWithAccount(t, s)
	trash := trashMailbox(t, s, accountID)

	id, err := s.SaveMessage(ctx, inbox, accountID, 1, mailparse.Parsed{
		MessageID: "move-1@example.test",
		Subject:   "Filed away",
		Text:      "body",
		Date:      time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	if total, unread := counters(t, s, accountID, inbox); total != 1 || unread != 1 {
		t.Fatalf("inbox before move: total %d unread %d, want 1 and 1", total, unread)
	}

	if _, err := s.MoveMessage(ctx, accountID, id, trash); err != nil {
		t.Fatalf("move to trash: %v", err)
	}

	if n, err := s.CountLocations(ctx, trash); err != nil || n != 1 {
		t.Fatalf("trash locations = %d, %v, want 1", n, err)
	}
	if n, err := s.CountLocations(ctx, inbox); err != nil || n != 0 {
		t.Fatalf("inbox locations = %d, %v, want 0", n, err)
	}
	if total, _ := counters(t, s, accountID, inbox); total != 0 {
		t.Errorf("inbox total after move = %d, want 0", total)
	}
	if total, unread := counters(t, s, accountID, trash); total != 1 || unread != 1 {
		t.Errorf("trash counters after move: total %d unread %d, want 1 and 1", total, unread)
	}

	// The same move again: the message is already in Trash, so the table must not
	// grow a second row for it.
	if _, err := s.MoveMessage(ctx, accountID, id, trash); err != nil {
		t.Fatalf("second move to trash: %v", err)
	}
	if n, err := s.CountLocations(ctx, trash); err != nil || n != 1 {
		t.Fatalf("trash locations after replay = %d, %v, want 1", n, err)
	}
	if total, unread := counters(t, s, accountID, trash); total != 1 || unread != 1 {
		t.Errorf("trash counters after replay: total %d unread %d, want 1 and 1", total, unread)
	}

	// Read state travels with the message, so the destination counts it read.
	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("mark seen: %v", err)
	}
	if total, unread := counters(t, s, accountID, trash); total != 1 || unread != 0 {
		t.Errorf("trash counters after read: total %d unread %d, want 1 and 0", total, unread)
	}

	// And back out of Trash, which is the same write in the other direction.
	if _, err := s.MoveMessage(ctx, accountID, id, inbox); err != nil {
		t.Fatalf("move back: %v", err)
	}
	if total, unread := counters(t, s, accountID, inbox); total != 1 || unread != 0 {
		t.Errorf("inbox counters after move back: total %d unread %d, want 1 and 0", total, unread)
	}
	if total, _ := counters(t, s, accountID, trash); total != 0 {
		t.Errorf("trash total after move back = %d, want 0", total)
	}
	if n, err := s.CountLocations(ctx, trash); err != nil || n != 0 {
		t.Errorf("trash locations after move back = %d, %v, want 0", n, err)
	}
}

// A duplicate location is a state the schema permits and the write path must
// collapse, so one message is in one folder once even when the table is dirty.
func TestMoveMessageCollapsesDuplicateLocations(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	inbox, accountID := fixtureMailboxWithAccount(t, s)
	archive := trashMailbox(t, s, accountID)

	id, err := s.SaveMessage(ctx, inbox, accountID, 1, mailparse.Parsed{
		MessageID: "dup-1@example.test",
		Subject:   "Twice filed",
		Text:      "body",
	})
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	// Two rows for one inbox, which the unique index allows because both carry a
	// NULL uid.
	for range 2 {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
			VALUES ($1, NULL, $2, '[]'::json)`, archive, id); err != nil {
			t.Fatalf("insert duplicate location: %v", err)
		}
	}

	if _, err := s.MoveMessage(ctx, accountID, id, archive); err != nil {
		t.Fatalf("move: %v", err)
	}
	if n, err := s.CountLocations(ctx, archive); err != nil || n != 1 {
		t.Fatalf("archive locations = %d, %v, want 1", n, err)
	}
	if total, _ := counters(t, s, accountID, archive); total != 1 {
		t.Errorf("archive total = %d, want 1", total)
	}
}

// Filing into another account's folder would hand that account the message.
func TestMoveMessageRefusesAnotherAccountsMailbox(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	inbox, accountID := fixtureMailboxWithAccount(t, s)
	foreign, _ := fixtureMailboxWithAccount(t, s)

	id, err := s.SaveMessage(ctx, inbox, accountID, 1, mailparse.Parsed{
		MessageID: "foreign-1@example.test",
		Subject:   "Stays put",
		Text:      "body",
	})
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	if _, err := s.MoveMessage(ctx, accountID, id, foreign); !errors.Is(err, ErrNoMailbox) {
		t.Fatalf("move into another account's folder: err = %v, want ErrNoMailbox", err)
	}
	if n, err := s.CountLocations(ctx, inbox); err != nil || n != 1 {
		t.Errorf("inbox locations = %d, %v, want 1", n, err)
	}
	if n, err := s.CountLocations(ctx, foreign); err != nil || n != 0 {
		t.Errorf("foreign locations = %d, %v, want 0", n, err)
	}
}

// $draft is the keyword with no column of its own: the flags mirror holds it,
// and a repeated write must not leave it in twice.
func TestSetDraftWritesTheFlagsMirror(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	inbox, accountID := fixtureMailboxWithAccount(t, s)

	id, err := s.SaveMessage(ctx, inbox, accountID, 1, mailparse.Parsed{
		MessageID: "draft-1@example.test",
		Subject:   "Half written",
		Text:      "body",
	})
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	readFlags := func() []string {
		t.Helper()
		var raw []byte
		if err := s.pool.QueryRow(ctx, `SELECT flags FROM message WHERE id = $1`, id).Scan(&raw); err != nil {
			t.Fatalf("read flags: %v", err)
		}
		var flags []string
		if err := json.Unmarshal(raw, &flags); err != nil {
			t.Fatalf("flags %s: %v", raw, err)
		}
		return flags
	}

	for range 2 {
		if err := s.SetDraft(ctx, accountID, id, true); err != nil {
			t.Fatalf("set draft: %v", err)
		}
	}
	if flags := readFlags(); len(flags) != 1 || flags[0] != `\Draft` {
		t.Errorf("flags after setting twice = %v, want one \\Draft", flags)
	}

	if err := s.SetDraft(ctx, accountID, id, false); err != nil {
		t.Fatalf("clear draft: %v", err)
	}
	if flags := readFlags(); len(flags) != 0 {
		t.Errorf("flags after clearing = %v, want none", flags)
	}
}

// Email/set answers notFound for an id that is not the account's, so the check
// that tells the two apart is the account on the row.
func TestMessageExistsIsScopedToTheAccount(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	inbox, accountID := fixtureMailboxWithAccount(t, s)
	_, otherAccount := fixtureMailboxWithAccount(t, s)

	id, err := s.SaveMessage(ctx, inbox, accountID, 1, mailparse.Parsed{
		MessageID: "scoped-1@example.test",
		Subject:   "Mine",
		Text:      "body",
	})
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	found, err := s.MessageExists(ctx, accountID, id)
	if err != nil || !found {
		t.Fatalf("MessageExists(owner) = %v, %v, want true", found, err)
	}
	found, err = s.MessageExists(ctx, otherAccount, id)
	if err != nil || found {
		t.Fatalf("MessageExists(other) = %v, %v, want false", found, err)
	}
}
