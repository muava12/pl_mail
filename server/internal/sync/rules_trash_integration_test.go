//go:build integration

package sync

import (
	"context"
	"fmt"
	"testing"

	"github.com/muava12/pl_mail/server/internal/rules"
	"github.com/muava12/pl_mail/server/internal/store"
)

// trashMailboxID answers the account's trash row by its role, the way the store
// finds it, and not by a name the test would have to keep in step with it.
func trashMailboxID(t *testing.T, s *store.Store, accountID int32) int32 {
	t.Helper()
	var id int32
	if err := s.DB().QueryRow(context.Background(), `
		SELECT id FROM mailbox
		 WHERE account_id = $1 AND (special_use = '\Trash' OR lower(name) = 'trash')
		 ORDER BY id LIMIT 1`, accountID).Scan(&id); err != nil {
		t.Fatalf("find trash mailbox: %v", err)
	}
	return id
}

// The reference's discard is a move, not a delete: the message lands in the
// account's trash mailbox, out of the folder it arrived in, and its row stays.
// Permanent removal is the disposal screen's job, and it never runs from a rule.
func TestRuleTrashMovesMailIntoTheTrashFolder(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)

	if _, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID:  f.accountID,
		Name:       "Discard the noise",
		Conditions: []byte(`{"from":"noise@example.test"}`),
		Actions:    []byte(`[{"type":"trash"}]`),
		IsEnabled:  true,
	}); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	src := newScriptedSource(
		message(1, "Noise <noise@example.test>", "Weekly promo"),
		message(2, "Bob <bob@example.test>", "Real question"),
	)
	im := &Importer{Store: s, Source: src, PageSize: 2}
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	// The trash folder exists after the import: the rule made it, and the
	// account's own row is the one the move went into.
	trashID := trashMailboxID(t, s, f.accountID)

	// The matched message is in the trash and out of the inbox; the one that
	// matched nothing stays where it arrived.
	discarded := messageIDsIn(t, s, trashID)
	if len(discarded) != 1 {
		t.Fatalf("trash holds %d messages, want the one that matched", len(discarded))
	}
	for _, id := range discarded {
		if got := locations(t, s, id); len(got) != 1 || got[0] != trashID {
			t.Fatalf("message %d is filed in %v, want [%d]", id, got, trashID)
		}
	}
	if inbox := messageIDsIn(t, s, f.inboxID); len(inbox) != 1 {
		t.Fatalf("inbox holds %d messages, want the one that matched nothing", len(inbox))
	}
	for _, id := range messageIDsIn(t, s, f.inboxID) {
		if got := locations(t, s, id); len(got) != 1 || got[0] != f.inboxID {
			t.Fatalf("message %d is filed in %v, want [%d]", id, got, f.inboxID)
		}
	}
}

// Apply the same rule twice on the same message and the trash holds one row,
// so a replayed page does not file the discard twice.
func TestRuleTrashAppliesOncePerMessage(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)

	if _, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID:  f.accountID,
		Name:       "Discard the noise",
		Conditions: []byte(`{"from":"noise@example.test"}`),
		Actions:    []byte(`[{"type":"trash"}]`),
		IsEnabled:  true,
	}); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	src := newScriptedSource(message(1, "Noise <noise@example.test>", "Weekly promo"))
	im := &Importer{Store: s, Source: src, PageSize: 1}
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	matched := messageIDsIn(t, s, trashMailboxID(t, s, f.accountID))
	if len(matched) != 1 {
		t.Fatalf("trash holds %d messages, want 1", len(matched))
	}
	messageID := matched[0]

	engine, err := rules.NewEngine(ctx, s, f.accountID)
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	for range 2 {
		if _, err := engine.Apply(ctx, messageID, rules.Message{
			From: "Noise <noise@example.test>", Subject: "Weekly promo",
		}); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}
	if got := locations(t, s, messageID); len(got) != 1 {
		t.Fatalf("message is filed in %v after the replay, want one folder", got)
	}
}

// Counters follow the move: the trash counts the message in and out, and the
// message row is never deleted by a rule.
func TestRuleTrashUpdatesCountersAndNeverDeletes(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)

	if _, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID:  f.accountID,
		Name:       "Discard the noise",
		Conditions: []byte(`{"from":"noise@example.test"}`),
		Actions:    []byte(`[{"type":"trash"}]`),
		IsEnabled:  true,
	}); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	src := newScriptedSource(
		message(1, "Noise <noise@example.test>", "Weekly promo"),
		message(2, "Bob <bob@example.test>", "Real question"),
	)
	im := &Importer{Store: s, Source: src, PageSize: 2}
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	trashID := trashMailboxID(t, s, f.accountID)
	counter := func(mailboxID int32) (total, unread int) {
		t.Helper()
		var gotTotal, gotUnread int
		if err := s.DB().QueryRow(ctx,
			`SELECT COALESCE(total_messages,0), COALESCE(unread_messages,0) FROM mailbox WHERE id = $1`,
			mailboxID).Scan(&gotTotal, &gotUnread); err != nil {
			t.Fatalf("read counters: %v", err)
		}
		return gotTotal, gotUnread
	}

	if total, unread := counter(trashID); total != 1 || unread != 1 {
		t.Fatalf("trash counters = %d total %d unread, want 1 and 1", total, unread)
	}
	if total, unread := counter(f.inboxID); total != 1 || unread != 1 {
		t.Fatalf("inbox counters = %d total %d unread, want 1 and 1", total, unread)
	}

	// The discard moved the message, it did not delete it: both rows are still
	// stored, and the discarded one is listed from the trash folder.
	var stored int
	if err := s.DB().QueryRow(ctx, `
		SELECT count(*) FROM message WHERE account_id = $1`, f.accountID).Scan(&stored); err != nil {
		t.Fatalf("count stored messages: %v", err)
	}
	if stored != 2 {
		t.Fatalf("%d message rows left, want 2: a rule never hard-deletes", stored)
	}

	discarded := messageIDsIn(t, s, trashID)
	if len(discarded) != 1 {
		t.Fatalf("trash lists %d messages, want 1", len(discarded))
	}
	kept := messageIDsIn(t, s, f.inboxID)
	if len(kept) != 1 {
		t.Fatalf("inbox lists %d messages, want the one that matched nothing", len(kept))
	}
	if fmt.Sprintf("%v", discarded) == fmt.Sprintf("%v", kept) {
		t.Fatalf("the same message is listed in both folders: %v", discarded)
	}
}
