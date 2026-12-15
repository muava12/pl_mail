//go:build integration

package gmail

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The Gmail write-back, against a real database and a fake Gmail (#225).
//
// The two are needed together. A fake Gmail alone would let the test assert its own
// script; a real database alone would never show what Gmail was asked. What these
// tests prove is the join: a person's write sets a marker, as gmail_id names the
// message, the label set arrives at the provider, and the marker clears only for
// what the provider accepted.

// gmailFixture makes one Gmail account with an INBOX and a Trash, which is the
// shape the reference records for a Google connection: an OAuth2 account whose
// protocol column still says imap and which has no IMAP host at all.
func gmailFixture(t *testing.T, s *store.Store) (accountID, inboxID, trashID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("gmail-writeback-%d@plmail.test", time.Now().UnixNano())

	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Gmail', 'Write', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, oauth_provider, oauth_access_token, created_at,
		                     updated_at, usr_id, is_primary, graph_delta_links, incoming_protocol)
		VALUES ($1, 'oauth2', 'google', 'token-abc', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	t.Cleanup(func() {
		// The account takes its mailboxes, messages, locations and bindings with it.
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM account WHERE id = $1`, accountID)
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&inboxID); err != nil {
		t.Fatalf("insert inbox: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('Trash', 'Trash', '\Trash', true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&trashID); err != nil {
		t.Fatalf("insert trash: %v", err)
	}
	return accountID, inboxID, trashID
}

// seedGmailMessage writes the row a Gmail import writes: the provider's id on the
// message, and one location in the folder it arrived in with no IMAP UID, because
// Gmail has none.
func seedGmailMessage(t *testing.T, s *store.Store, accountID, mailboxID int32, gmailID string) int32 {
	t.Helper()
	ctx := context.Background()

	var id int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO message (account_id, mailbox_id, gmail_id, subject, has_attachments,
		                     flags, cancelled, created_at, updated_at)
		VALUES ($1, $2, $3, 'seeded', false, '[]'::json, false, now(), now()) RETURNING id`,
		accountID, mailboxID, gmailID).Scan(&id); err != nil {
		t.Fatalf("insert message %s: %v", gmailID, err)
	}
	if _, err := s.DB().Exec(ctx, `
		INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
		VALUES ($1, NULL, $2, '[]'::json)`, mailboxID, id); err != nil {
		t.Fatalf("insert location of %s: %v", gmailID, err)
	}
	return id
}

// TestGmailPushesSeenAndStarred: the labels Gmail is asked for are the ones local
// truth describes, and the marker clears only because the provider answered.
func TestGmailPushesSeenAndStarred(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := gmailFixture(t, s)
	id := seedGmailMessage(t, s, accountID, inboxID, "g-1")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}
	if err := s.SetStarred(ctx, accountID, id, true); err != nil {
		t.Fatalf("set starred: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending again: %v", err)
	}

	fake := &fakeGmail{status: http.StatusOK, body: `{"id":"g-1"}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Flags != 1 || len(result.Refusals) != 0 {
		t.Fatalf("result = %+v, want 1 flag and no refusal", result)
	}
	if fake.requests != 1 {
		t.Fatalf("Gmail was asked %d times, want 1", fake.requests)
	}
	if add, remove := fake.bodies[0].AddLabelIDs, fake.bodies[0].RemoveLabelIDs; !sameSet(add, []string{LabelStarred}) ||
		!sameSet(remove, []string{LabelUnread}) {
		t.Fatalf("labels = add %v, remove %v, want add [STARRED], remove [UNREAD]", add, remove)
	}

	pending, err := s.PendingWriteback(ctx, accountID)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending after a successful push = %d, want 0", pending)
	}

	// Idempotent: the second run finds nothing to send.
	again, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("second write-back: %v", err)
	}
	if again.Flags != 0 || fake.requests != 1 {
		t.Fatalf("second run pushed %d flags and asked Gmail %d times, want 0 and 1", again.Flags, fake.requests)
	}
}

// TestGmailMoveChangesTheLabels: a move is the label set changing, and the folder
// the message is filed in here moves with it, so the next move starts where this
// one ended.
func TestGmailMoveChangesTheLabels(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, trashID := gmailFixture(t, s)
	id := seedGmailMessage(t, s, accountID, inboxID, "g-2")

	if _, err := s.MoveMessage(ctx, accountID, id, trashID); err != nil {
		t.Fatalf("move to trash: %v", err)
	}
	if err := s.MarkMovePending(ctx, accountID, id); err != nil {
		t.Fatalf("mark move pending: %v", err)
	}

	fake := &fakeGmail{status: http.StatusOK, body: `{"id":"g-2"}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Moves != 1 {
		t.Fatalf("moves = %d, want 1", result.Moves)
	}
	if add, remove := fake.bodies[0].AddLabelIDs, fake.bodies[0].RemoveLabelIDs; !sameSet(add, []string{LabelTrash}) ||
		!sameSet(remove, []string{LabelInbox}) {
		t.Fatalf("labels = add %v, remove %v, want add [TRASH], remove [INBOX]", add, remove)
	}

	var mailboxID int32
	if err := s.DB().QueryRow(ctx, `SELECT mailbox_id FROM message WHERE id = $1`, id).Scan(&mailboxID); err != nil {
		t.Fatalf("read the message's folder: %v", err)
	}
	if mailboxID != trashID {
		t.Fatalf("message sits in mailbox %d, want the trash %d", mailboxID, trashID)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after the move = %d, err %v, want 0", pending, err)
	}

	again, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("second write-back: %v", err)
	}
	if again.Moves != 0 || fake.requests != 1 {
		t.Fatalf("second run moved %d and asked Gmail %d times, want 0 and 1", again.Moves, fake.requests)
	}
}

// TestGmailRefusalKeepsTheMarker: Gmail's refusal is reported as its own sentence
// and nothing is cleared, so the next tick tries again and the screen can say what
// is waiting.
func TestGmailRefusalKeepsTheMarker(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := gmailFixture(t, s)
	id := seedGmailMessage(t, s, accountID, inboxID, "g-3")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeGmail{status: http.StatusNotFound,
		body: `{"error":{"code":404,"message":"Requested entity was not found.","status":"NOT_FOUND"}}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("a refusal ended the pass: %v", err)
	}
	if len(result.Refusals) != 1 {
		t.Fatalf("refusals = %v, want 1", result.Refusals)
	}
	if want := "Requested entity was not found."; result.Refusals[0].Err.Error() != want {
		t.Fatalf("refusal = %q, want Gmail's own sentence %q", result.Refusals[0].Err, want)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 1 {
		t.Fatalf("pending after a refusal = %d, err %v, want 1 (retryable)", pending, err)
	}
}

// TestGmailAccountIsMarkedForTheWriteback: the marker means "a pass can carry
// this". A Google account has no IMAP host and still has a pass, so the guard that
// asks for a host must not be the only way in (#225).
func TestGmailAccountIsMarkedForTheWriteback(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := gmailFixture(t, s)
	id := seedGmailMessage(t, s, accountID, inboxID, "g-4")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	pending, err := s.PendingWriteback(ctx, accountID)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending != 1 {
		t.Fatalf("pending for a Gmail account = %d, want 1", pending)
	}

	provider, err := s.WritebackProvider(ctx, accountID)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	if provider != store.ProviderGmail {
		t.Fatalf("provider = %q, want %q", provider, store.ProviderGmail)
	}

	// And the sweep sees it, which is what makes the tick carry it at all.
	accounts, err := s.AccountsWithPendingWriteback(ctx)
	if err != nil {
		t.Fatalf("accounts with pending write-back: %v", err)
	}
	if !containsAccount(accounts, accountID) {
		t.Fatalf("account %d is waiting but the sweep was not told: %v", accountID, accounts)
	}
}

// TestAPop3AccountIsNotMarked: POP3 can neither flag nor move a message, so a
// marker there would be a count nothing drains.
func TestAPop3AccountIsNotMarked(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := gmailFixture(t, s)
	id := seedGmailMessage(t, s, accountID, inboxID, "g-5")

	if _, err := s.DB().Exec(ctx, `
		UPDATE account SET auth_type = 'password', oauth_provider = NULL, oauth_access_token = NULL,
		                   incoming_protocol = 'pop3' WHERE id = $1`, accountID); err != nil {
		t.Fatalf("make the account a POP3 one: %v", err)
	}
	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	pending, err := s.PendingWriteback(ctx, accountID)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending for a POP3 account = %d, want 0", pending)
	}

	provider, err := s.WritebackProvider(ctx, accountID)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	if provider != "" {
		t.Fatalf("provider for a POP3 account = %q, want none", provider)
	}
}

// TestGmailPassIsTheSyncProvider: the scheduler's interface is what the button and
// the tick share, so the Gmail pass answers it and not a parallel one (#225).
func TestGmailPassIsTheSyncProvider(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	var provider sync.Provider = &Pusher{Store: s}
	if provider == nil {
		t.Fatal("the Gmail pass does not answer the write-back's provider interface")
	}
}

// containsAccount answers whether the sweep's list names one account.
func containsAccount(accounts []int32, accountID int32) bool {
	for _, id := range accounts {
		if id == accountID {
			return true
		}
	}
	return false
}

// TestSweepCarriesAGmailAccount: the tick, not the button, is the mechanism. The
// sweep finds the account by its markers through the store and lands on the Gmail
// pass, which is the whole join #225 asks for.
func TestSweepCarriesAGmailAccount(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := gmailFixture(t, s)
	id := seedGmailMessage(t, s, accountID, inboxID, "g-6")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeGmail{status: http.StatusOK, body: `{"id":"g-6"}`}
	writer := &sync.Writer{
		Accounts: s,
		Claims:   sync.NewClaims(),
		Dial: func(context.Context, int32) (sync.Provider, sync.Closer, error) {
			return &Pusher{Store: s, Base: fake.server(t).URL}, nil, nil
		},
	}

	result, err := writer.Sweep(ctx)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.Flags < 1 {
		t.Fatalf("sweep carried %d flags, want at least the one this test set: %+v", result.Flags, result)
	}
	if fake.requests != 1 {
		t.Fatalf("Gmail was asked %d times, want 1", fake.requests)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after the sweep = %d, err %v, want 0", pending, err)
	}
}

// TestAMicrosoftAccountIsNotMarkedYet: #225 asks for one provider at a time, and a
// marker is a promise that a pass will carry it. A Microsoft account resolves to a
// provider the dial refuses, so a marker there would be counted on the screen by
// PendingWriteback and cleared by nothing — the count that never reaches zero
// #141 warned about.
func TestAMicrosoftAccountIsNotMarkedYet(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := gmailFixture(t, s)
	id := seedGmailMessage(t, s, accountID, inboxID, "m-1")

	if _, err := s.DB().Exec(ctx, `
		UPDATE account SET oauth_provider = 'microsoft' WHERE id = $1`, accountID); err != nil {
		t.Fatalf("make the account a Microsoft one: %v", err)
	}
	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	pending, err := s.PendingWriteback(ctx, accountID)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending for a Microsoft account = %d, want 0 until graph has a pass", pending)
	}

	provider, err := s.WritebackProvider(ctx, accountID)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	if provider != store.ProviderGraph {
		t.Fatalf("provider = %q, want %q: the address the dial answers", provider, store.ProviderGraph)
	}
}
