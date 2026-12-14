//go:build integration

package mail

import (
	"context"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Email/set destroy against real rows.
//
// A client that deletes a message calls Email/set with "destroy". Before this
// answered, the call returned no "destroyed" key and the message stayed where it
// was, so the next sync put it back in the client's list. What a destroy means
// on this server is the reference's meaning: the message is filed into Trash,
// not deleted, because plMail keeps the only local copy of mail its provider
// still holds (src/Jmap/Method/Mail/EmailSetMethod.php:36-39).

// destroyFixture is one account with a message in INBOX, ready to be destroyed.
func destroyFixture(t *testing.T) (h *Handler, s *store.Store, accountID, inboxID, id int32) {
	t.Helper()
	ctx := context.Background()
	h, s, accountID, inboxID = mailboxFixture(t)

	var err error
	id, err = s.SaveMessage(ctx, inboxID, accountID, 1, mailparse.Parsed{
		MessageID: "destroy-1@plmail.test",
		Subject:   "Delete me",
		Text:      "this message is going away",
		Date:      time.Date(2026, 10, 1, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("seed message: %v", err)
	}
	return h, s, accountID, inboxID, id
}

func TestEmailSetDestroyFilesTheMessageIntoTrash(t *testing.T) {
	h, s, accountID, inboxID, id := destroyFixture(t)
	ctx := context.Background()

	answer := call(t, h, "Email/set", map[string]any{
		"accountId": itoa(accountID),
		"destroy":   []string{itoa(id)},
	})

	destroyed, ok := answer["destroyed"].([]any)
	if !ok || len(destroyed) != 1 || destroyed[0] != itoa(id) {
		t.Fatalf("destroyed = %v, want the one id", answer["destroyed"])
	}
	if notDestroyed, _ := answer["notDestroyed"].(map[string]any); len(notDestroyed) != 0 {
		t.Fatalf("notDestroyed = %v, want nothing", notDestroyed)
	}

	// The row stays: plMail has no hard delete, and the provider still holds the
	// message. It is the membership that changed.
	exists, err := s.MessageExists(ctx, accountID, id)
	if err != nil {
		t.Fatalf("message exists: %v", err)
	}
	if !exists {
		t.Fatal("the message row was deleted; a destroy is a move to Trash")
	}

	trash, err := s.EnsureTrashMailbox(ctx, accountID)
	if err != nil {
		t.Fatalf("trash mailbox: %v", err)
	}
	membership, err := s.MailboxIDsForMessages(ctx, accountID, []int32{id})
	if err != nil {
		t.Fatalf("mailbox ids: %v", err)
	}
	if got := membership[id]; len(got) != 1 || got[0] != itoa(trash) {
		t.Fatalf("the message sits in %v, want only Trash %s", got, itoa(trash))
	}

	// The counters a client reads follow the move, so the inbox no longer claims
	// the message and the trash does.
	rows := folderRows(t, call(t, h, "Mailbox/get", map[string]any{"accountId": itoa(accountID)}))
	if total := rows[itoa(inboxID)]["totalEmails"]; total != float64(0) {
		t.Errorf("inbox totalEmails = %v, want 0 after the destroy", total)
	}
	if total := rows[itoa(trash)]["totalEmails"]; total != float64(1) {
		t.Errorf("trash totalEmails = %v, want 1 after the destroy", total)
	}
}

func TestEmailSetDestroyIsIdempotent(t *testing.T) {
	h, _, accountID, _, id := destroyFixture(t)

	for attempt := 1; attempt <= 2; attempt++ {
		answer := call(t, h, "Email/set", map[string]any{
			"accountId": itoa(accountID),
			"destroy":   []string{itoa(id)},
		})
		destroyed, _ := answer["destroyed"].([]any)
		if len(destroyed) != 1 {
			t.Fatalf("attempt %d: destroyed = %v, want the id", attempt, answer["destroyed"])
		}
	}
}

func TestEmailSetDestroyRefusesAnUnknownID(t *testing.T) {
	h, _, accountID, _, _ := destroyFixture(t)

	answer := call(t, h, "Email/set", map[string]any{
		"accountId": itoa(accountID),
		"destroy":   []string{"999999999", "not-an-id"},
	})

	if destroyed, _ := answer["destroyed"].([]any); len(destroyed) != 0 {
		t.Fatalf("destroyed = %v, want nothing", destroyed)
	}
	refused, _ := answer["notDestroyed"].(map[string]any)
	if len(refused) != 2 {
		t.Fatalf("notDestroyed = %v, want both ids", refused)
	}
	for _, rawID := range []string{"999999999", "not-an-id"} {
		entry, _ := refused[rawID].(map[string]any)
		if entry["type"] != "notFound" {
			t.Errorf("%s = %v, want a notFound entry", rawID, entry)
		}
	}
}

func TestEmailSetDestroyRefusesANonArray(t *testing.T) {
	h, _, accountID, _, _ := destroyFixture(t)

	raw := []byte(`{"accountId":"` + itoa(accountID) + `","destroy":"1"}`)
	_, err := h.Handle("Email/set", raw)
	assertMethodError(t, err, CodeInvalidArguments, `"destroy" must be an array of ids.`)
}
