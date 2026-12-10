//go:build integration

package store

import (
	"context"
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// The protocol slice wrote QueryMessages and could only test the SQL text: no
// database was allowed where it ran. This test is the missing half — the same
// queries against real rows, so a wrong join or window fails here instead of in
// production.

func seedMessages(t *testing.T, s *Store, mailboxID, accountID int32) []int32 {
	t.Helper()
	ctx := context.Background()

	seed := []struct {
		uid     uint32
		subject string
		text    string
		when    time.Time
	}{
		{1, "Quarterly numbers", "the quarterly numbers are attached", time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC)},
		{2, "Lunch on Friday", "shall we do lunch on friday", time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC)},
		{3, "Quarterly planning", "planning for the next quarter", time.Date(2026, 10, 3, 9, 0, 0, 0, time.UTC)},
	}
	ids := make([]int32, 0, len(seed))
	for _, m := range seed {
		id, err := s.SaveMessage(ctx, mailboxID, accountID, m.uid, mailparse.Parsed{
			MessageID: "seed-" + m.subject + "@test",
			Subject:   m.subject,
			Text:      m.text,
			Date:      m.when,
			Size:      len(m.text),
		})
		if err != nil {
			t.Fatalf("seed uid %d: %v", m.uid, err)
		}
		ids = append(ids, id)
	}
	return ids
}

func TestQueryMessagesAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixtureMailboxWithAccount(t, s)
	seedMessages(t, s, mailbox, accountID)

	// Every message in the account, newest first by default.
	all, err := s.QueryMessages(ctx, accountID, MessageQueryArgs{Limit: 10, CountTotal: true})
	if err != nil {
		t.Fatalf("query all: %v", err)
	}
	if len(all.IDs) != 3 {
		t.Fatalf("ids = %d, want 3", len(all.IDs))
	}
	if all.Total == nil || *all.Total != 3 {
		t.Fatalf("total = %v, want 3", all.Total)
	}

	// The text condition runs through the trigger-filled search_vector.
	filtered, err := s.QueryMessages(ctx, accountID, MessageQueryArgs{
		Filter:     json.RawMessage(`{"text":"quarterly"}`),
		Limit:      10,
		CountTotal: true,
	})
	if err != nil {
		t.Fatalf("query text: %v", err)
	}
	if len(filtered.IDs) != 2 {
		t.Fatalf("text query ids = %d, want 2 (%v)", len(filtered.IDs), filtered.IDs)
	}
	if filtered.Total == nil || *filtered.Total != 2 {
		t.Fatalf("text total = %v, want 2", filtered.Total)
	}

	// The window applies after ordering: position 1, limit 1 gives the second
	// newest row and leaves the key absent when the client declined a count.
	window, err := s.QueryMessages(ctx, accountID, MessageQueryArgs{Limit: 1, Position: 1})
	if err != nil {
		t.Fatalf("query window: %v", err)
	}
	if len(window.IDs) != 1 {
		t.Fatalf("window ids = %d, want 1", len(window.IDs))
	}
	if window.Total != nil {
		t.Fatalf("total should be absent, got %v", *window.Total)
	}

	// A limit of zero must not mean "no limit": the envelope always sends one.
	if window.IDs[0] == all.IDs[0] || window.IDs[0] == all.IDs[2] {
		t.Fatalf("window returned the wrong row: %v of %v", window.IDs, all.IDs)
	}
}

func TestQueryMessagesCollapsesThreads(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixtureMailboxWithAccount(t, s)

	parent, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		MessageID: "t-1@test", Subject: "Project kickoff", Text: "starting",
		Date: time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("parent: %v", err)
	}
	if err := s.ThreadMessage(ctx, parent); err != nil {
		t.Fatalf("thread parent: %v", err)
	}
	reply, err := s.SaveMessage(ctx, mailbox, accountID, 2, mailparse.Parsed{
		MessageID: "t-2@test", Subject: "Re: Project kickoff", Text: "reply",
		References: []string{"t-1@test"},
		Date:       time.Date(2026, 10, 2, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("reply: %v", err)
	}
	if err := s.ThreadMessage(ctx, reply); err != nil {
		t.Fatalf("thread reply: %v", err)
	}

	collapsed, err := s.QueryMessages(ctx, accountID, MessageQueryArgs{
		CollapseThreads: true, Limit: 10, CountTotal: true,
	})
	if err != nil {
		t.Fatalf("collapsed query: %v", err)
	}
	if len(collapsed.IDs) != 1 {
		t.Fatalf("collapsed ids = %d, want 1 for one thread", len(collapsed.IDs))
	}
	// The surviving row is the newest in the conversation.
	if collapsed.IDs[0] != itoa(reply) {
		t.Fatalf("collapsed kept %s, want the reply %s", collapsed.IDs[0], itoa(reply))
	}
}

func itoa(id int32) string { return strconv.FormatInt(int64(id), 10) }
