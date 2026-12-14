//go:build integration

package mail

import (
	"context"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// The seven standard methods this port now registers, against real rows.
//
// methods_test.go proves each one is routed. This file proves the answers: which
// folders Mailbox/query selects, what a /changes call reports for a state it
// holds and one it does not, and which sends EmailSubmission/query lists.

func TestMailboxQueryAgainstPostgres(t *testing.T) {
	h, _, accountID, inboxID := mailboxFixture(t)
	account := itoa(accountID)

	// A second folder, so a filter has something to select between.
	created := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"create":    map[string]any{"arch": map[string]any{"name": "Archive"}},
	})
	archiveID, _ := created["created"].(map[string]any)["arch"].(map[string]any)["id"].(string)
	if archiveID == "" {
		t.Fatalf("create Archive: %v", created["created"])
	}

	all := call(t, h, "Mailbox/query", map[string]any{"accountId": account})
	if total, _ := all["total"].(float64); total != 2 {
		t.Fatalf("total = %v, want 2 folders", all["total"])
	}
	if all["canCalculateChanges"] != false {
		t.Errorf("canCalculateChanges = %v, want false", all["canCalculateChanges"])
	}
	ids, _ := all["ids"].([]any)
	if len(ids) != 2 || ids[0] != itoa(inboxID) || ids[1] != archiveID {
		t.Fatalf("ids = %v, want the inbox then Archive", ids)
	}

	// A name filter is a case-insensitive contains.
	named := call(t, h, "Mailbox/query", map[string]any{
		"accountId": account,
		"filter":    map[string]any{"name": "arch"},
	})
	if got, _ := named["ids"].([]any); len(got) != 1 || got[0] != archiveID {
		t.Fatalf("name filter = %v, want Archive only", named["ids"])
	}

	// A role filter finds the trash without listing every folder, which is what
	// a client needs it for.
	trash, err := h.Store.EnsureTrashMailbox(context.Background(), accountID)
	if err != nil {
		t.Fatalf("trash mailbox: %v", err)
	}
	byRole := call(t, h, "Mailbox/query", map[string]any{
		"accountId": account,
		"filter":    map[string]any{"role": "trash"},
	})
	if got, _ := byRole["ids"].([]any); len(got) != 1 || got[0] != itoa(trash) {
		t.Fatalf("role filter = %v, want the Trash id %s", byRole["ids"], itoa(trash))
	}

	// A sort on name puts Archive first and Trash last, whatever the ids say:
	// the ids run INBOX, Archive, Trash.
	sorted := call(t, h, "Mailbox/query", map[string]any{
		"accountId": account,
		"sort":      []any{map[string]any{"property": "name"}},
	})
	if got, _ := sorted["ids"].([]any); len(got) != 3 ||
		got[0] != archiveID || got[1] != itoa(inboxID) || got[2] != itoa(trash) {
		t.Fatalf("name sort = %v, want Archive, INBOX, Trash", sorted["ids"])
	}

	// The window applies after the filter, and the total still counts the list.
	windowed := call(t, h, "Mailbox/query", map[string]any{
		"accountId": account,
		"position":  1,
		"limit":     1,
	})
	if got, _ := windowed["ids"].([]any); len(got) != 1 || got[0] != archiveID {
		t.Fatalf("window = %v, want the second folder", windowed["ids"])
	}
	if total, _ := windowed["total"].(float64); total != 3 {
		t.Errorf("windowed total = %v, want 3", windowed["total"])
	}

	// A condition this port cannot answer is refused by name, not ignored.
	raw := []byte(`{"accountId":"` + account + `","filter":{"parentId":null}}`)
	_, err = h.Handle("Mailbox/query", raw)
	assertMethodError(t, err, CodeUnsupportedFilter, `Filter condition "parentId" is not supported.`)
}

func TestMailboxChangesAgainstPostgres(t *testing.T) {
	h, _, accountID, inboxID := mailboxFixture(t)
	account := itoa(accountID)

	// A client with no state sees every folder as new.
	fresh := call(t, h, "Mailbox/changes", map[string]any{"accountId": account})
	created, _ := fresh["created"].([]any)
	if len(created) != 1 || created[0] != itoa(inboxID) {
		t.Fatalf("created = %v, want the inbox", fresh["created"])
	}
	state, _ := fresh["newState"].(string)
	if state == "" {
		t.Fatalf("newState = %v, want the state to hand back", fresh["newState"])
	}

	// A client that holds the current state is told nothing changed.
	current := call(t, h, "Mailbox/changes", map[string]any{"accountId": account, "sinceState": state})
	for _, key := range []string{"created", "updated", "destroyed"} {
		if list, _ := current[key].([]any); len(list) != 0 {
			t.Errorf("%s = %v, want nothing", key, current[key])
		}
	}
	if current["oldState"] != state || current["newState"] != state {
		t.Errorf("states = %v -> %v, want %s both ways", current["oldState"], current["newState"], state)
	}

	// Any other state cannot be calculated, and the client is told so rather than
	// receiving an empty delta it would believe.
	raw := []byte(`{"accountId":"` + account + `","sinceState":"9999"}`)
	_, err := h.Handle("Mailbox/changes", raw)
	assertMethodError(t, err, "cannotCalculateChanges", "This server cannot calculate changes from that state.")
}

func TestThreadChangesAgainstPostgres(t *testing.T) {
	h, s, accountID, inboxID := mailboxFixture(t)
	account := itoa(accountID)

	id, err := s.SaveMessage(context.Background(), inboxID, accountID, 1, mailparse.Parsed{
		MessageID: "changes-1@plmail.test",
		Subject:   "One conversation",
		Text:      "body",
		Date:      time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if err := s.ThreadMessage(context.Background(), id); err != nil {
		t.Fatalf("thread the message: %v", err)
	}
	rows, err := s.MessagesByID(context.Background(), accountID, []int32{id})
	if err != nil || len(rows) != 1 || rows[0].ThreadID == nil {
		t.Fatalf("read the thread of %d: %v", id, err)
	}
	threadID := itoa(*rows[0].ThreadID)

	fresh := call(t, h, "Thread/changes", map[string]any{"accountId": account})
	created, _ := fresh["created"].([]any)
	if len(created) != 1 || created[0] != threadID {
		t.Fatalf("created = %v, want the one thread %s", fresh["created"], threadID)
	}

	state, _ := fresh["newState"].(string)
	current := call(t, h, "Thread/changes", map[string]any{"accountId": account, "sinceState": state})
	if list, _ := current["created"].([]any); len(list) != 0 {
		t.Errorf("created = %v, want nothing at the current state", current["created"])
	}

	raw := []byte(`{"accountId":"` + account + `","sinceState":"9999"}`)
	_, err = h.Handle("Thread/changes", raw)
	assertMethodError(t, err, "cannotCalculateChanges", "This server cannot calculate changes from that state.")
}

func TestIdentityChangesAgainstPostgres(t *testing.T) {
	h, _, accountID, _ := mailboxFixture(t)
	account := itoa(accountID)

	fresh := call(t, h, "Identity/changes", map[string]any{"accountId": account})
	created, _ := fresh["created"].([]any)
	if len(created) != 1 || created[0] != account {
		t.Fatalf("created = %v, want the account's one identity %s", fresh["created"], account)
	}

	state, _ := fresh["newState"].(string)
	current := call(t, h, "Identity/changes", map[string]any{"accountId": account, "sinceState": state})
	if list, _ := current["created"].([]any); len(list) != 0 {
		t.Errorf("created = %v, want nothing at the current state", current["created"])
	}
}

func TestEmailSubmissionQueryAgainstPostgres(t *testing.T) {
	h, s, accountID, inboxID := mailboxFixture(t)
	account := itoa(accountID)

	empty := call(t, h, "EmailSubmission/query", map[string]any{"accountId": account})
	if ids, _ := empty["ids"].([]any); len(ids) != 0 {
		t.Fatalf("ids = %v, want none before anything is sent", empty["ids"])
	}
	if total, _ := empty["total"].(float64); total != 0 {
		t.Errorf("total = %v, want 0", empty["total"])
	}

	id, err := s.SaveMessage(context.Background(), inboxID, accountID, 1, mailparse.Parsed{
		MessageID: "submission-1@plmail.test",
		Subject:   "Send me",
		Text:      "body",
		Date:      time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("seed message: %v", err)
	}
	if err := s.MarkSubmission(context.Background(), accountID, id, UndoWindow); err != nil {
		t.Fatalf("mark submission: %v", err)
	}

	one := call(t, h, "EmailSubmission/query", map[string]any{"accountId": account})
	if ids, _ := one["ids"].([]any); len(ids) != 1 || ids[0] != submissionID(id) {
		t.Fatalf("ids = %v, want the one submission %s", one["ids"], submissionID(id))
	}

	// The submission filter and sort this port cannot answer are refused by type.
	raw := []byte(`{"accountId":"` + account + `","filter":{"undoStatus":"pending"}}`)
	_, err = h.Handle("EmailSubmission/query", raw)
	assertMethodError(t, err, CodeUnsupportedFilter, `Filter condition "undoStatus" is not supported.`)

	raw = []byte(`{"accountId":"` + account + `","sort":[{"property":"sendAt"}]}`)
	_, err = h.Handle("EmailSubmission/query", raw)
	assertMethodError(t, err, CodeUnsupportedSort, "EmailSubmission/query answers newest first and cannot sort otherwise.")
}
