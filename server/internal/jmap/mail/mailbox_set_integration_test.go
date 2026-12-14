//go:build integration

package mail

import (
	"context"
	"strconv"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// Mailbox/set against real rows. The unit tests check how the arguments are
// read; the writes, the tree and the counters are SQL.

func mailboxFixture(t *testing.T) (*Handler, *store.Store, int32, int32) {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Close is registered before the fixture's cleanup, so it runs after it.
	t.Cleanup(func() { s.Close() })

	accountID, mailboxID := searchFixture(t, s)
	return searchHandler(accountID, s), s, accountID, mailboxID
}

// A create answers the new id, Mailbox/get lists the folder with its parent, and
// a rename rewrites the subtree the same way.
func TestMailboxSetCreatesAndRenamesAgainstPostgres(t *testing.T) {
	h, _, accountID, _ := mailboxFixture(t)
	account := itoa(accountID)

	created := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"create":    map[string]any{"work": map[string]any{"name": "Work"}},
	})
	entry, ok := created["created"].(map[string]any)["work"].(map[string]any)
	if !ok {
		t.Fatalf("created = %v", created["created"])
	}
	workID, _ := entry["id"].(string)
	if workID == "" {
		t.Fatalf("created entry = %v, want an id", entry)
	}

	nested := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"create":    map[string]any{"inv": map[string]any{"name": "Invoices", "parentId": workID}},
	})
	childID, _ := nested["created"].(map[string]any)["inv"].(map[string]any)["id"].(string)
	if childID == "" {
		t.Fatalf("nested create = %v", nested["created"])
	}

	list := folderRows(t, call(t, h, "Mailbox/get", map[string]any{"accountId": account}))
	if row := list[workID]; row == nil || row["parentId"] != nil {
		t.Fatalf("Work row = %v, want no parent", row)
	}
	if row := list[childID]; row == nil || row["parentId"] != workID {
		t.Fatalf("Invoices row = %v, want parentId %s", row, workID)
	}

	if answer := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"update":    map[string]any{workID: map[string]any{"name": "Job"}},
	}); len(answer["notUpdated"].(map[string]any)) != 0 {
		t.Fatalf("rename refused: %v", answer["notUpdated"])
	}

	list = folderRows(t, call(t, h, "Mailbox/get", map[string]any{"accountId": account}))
	if row := list[workID]; row == nil || row["name"] != "Job" {
		t.Errorf("Work row after the rename = %v, want the name Job", row)
	}
	if row := list[childID]; row == nil || row["parentId"] != workID {
		t.Errorf("the child lost its parent after the rename: %v", row)
	}

	// A name a sibling already has is refused on the create, with the type a
	// client switches on.
	refused := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"create":    map[string]any{"again": map[string]any{"name": "Job"}},
	})
	if object, _ := refused["notCreated"].(map[string]any)["again"].(map[string]any); object["type"] != "invalidProperties" {
		t.Errorf("duplicate create = %v, want invalidProperties", object)
	}
}

// A destroy is refused while the folder holds messages or another folder, and
// the caller's onDestroyRemoveEmails is what empties it.
func TestMailboxSetDestroyAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	h, s, accountID, inboxID := mailboxFixture(t)
	account := itoa(accountID)

	filed := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"create":    map[string]any{"filed": map[string]any{"name": "Filed"}},
	})
	filedID, _ := filed["created"].(map[string]any)["filed"].(map[string]any)["id"].(string)
	if filedID == "" {
		t.Fatalf("create Filed = %v", filed["created"])
	}

	messageID, err := s.SaveMessage(ctx, inboxID, accountID, 1, mailparse.Parsed{
		MessageID: "mailbox-set-1@example.test",
		Subject:   "Filed away",
		Text:      "body",
		Date:      time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("save message: %v", err)
	}
	number := int32(mustAtoi(t, filedID))
	if _, err := s.MoveMessage(ctx, accountID, messageID, number); err != nil {
		t.Fatalf("file the message: %v", err)
	}

	refused := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"destroy":   []string{filedID},
	})
	if object, _ := refused["notDestroyed"].(map[string]any)[filedID].(map[string]any); object["type"] != "mailboxHasEmail" {
		t.Fatalf("destroy with messages = %v, want mailboxHasEmail", refused["notDestroyed"])
	}

	emptied := call(t, h, "Mailbox/set", map[string]any{
		"accountId":             account,
		"destroy":               []string{filedID},
		"onDestroyRemoveEmails": true,
	})
	if destroyed, _ := emptied["destroyed"].([]any); len(destroyed) != 1 {
		t.Fatalf("destroy with consent = %v, want one destroyed id", emptied)
	}
	list := folderRows(t, call(t, h, "Mailbox/get", map[string]any{"accountId": account}))
	if row := list[filedID]; row != nil {
		t.Errorf("Filed is still listed after the destroy: %v", row)
	}
	if found, err := s.MessageExists(ctx, accountID, messageID); err != nil || found {
		t.Errorf("the message survived the emptying: %v %v", found, err)
	}

	// A folder with a child is refused, and the child stays.
	parent := call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"create":    map[string]any{"p": map[string]any{"name": "Parent"}},
	})
	parentID, _ := parent["created"].(map[string]any)["p"].(map[string]any)["id"].(string)
	call(t, h, "Mailbox/set", map[string]any{
		"accountId": account,
		"create":    map[string]any{"c": map[string]any{"name": "Child", "parentId": parentID}},
	})
	withChild := call(t, h, "Mailbox/set", map[string]any{
		"accountId":             account,
		"destroy":               []string{parentID},
		"onDestroyRemoveEmails": true,
	})
	if object, _ := withChild["notDestroyed"].(map[string]any)[parentID].(map[string]any); object["type"] != "mailboxHasChild" {
		t.Errorf("destroy with a child = %v, want mailboxHasChild", withChild["notDestroyed"])
	}
}

// folderRows reads a Mailbox/get answer into a map by id.
func folderRows(t *testing.T, answer map[string]any) map[string]map[string]any {
	t.Helper()
	raw, ok := answer["list"].([]any)
	if !ok {
		t.Fatalf("Mailbox/get list = %v", answer["list"])
	}
	rows := make(map[string]map[string]any, len(raw))
	for _, entry := range raw {
		row, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		id, _ := row["id"].(string)
		rows[id] = row
	}
	return rows
}

// itoa is the account id as the wire carries it.
func itoa(number int32) string { return strconv.Itoa(int(number)) }

func mustAtoi(t *testing.T, value string) int {
	t.Helper()
	number, err := strconv.Atoi(value)
	if err != nil {
		t.Fatalf("read %q as a number: %v", value, err)
	}
	return number
}
