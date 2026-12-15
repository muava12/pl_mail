//go:build integration

package provider

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The JMAP write-back, against a real database and a fake JMAP server (#233).
//
// The two are needed together. A fake server alone would let the test assert its own
// script; a real database alone would never show what the server was asked. What
// these tests prove is the join: a person's write sets a marker, jmap_id names the
// Email, the patch reaches the server, and the marker clears only for what the
// server accepted.

// jmapFixture makes one JMAP account with an INBOX and a Trash, bound to the two
// mailbox ids a real JMAP server would mint for them.
func jmapFixture(t *testing.T, s *store.Store) (accountID, inboxID, trashID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("jmap-writeback-%d@plmail.test", time.Now().UnixNano())

	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Jmap', 'Write', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, password, auth_type, created_at, updated_at, usr_id,
		                     is_primary, graph_delta_links, incoming_protocol)
		VALUES ($1, 'secret', 'password', now(), now(), $2, true, '{}', 'jmap')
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
		VALUES ('Inbox', 'Inbox', true, true, now(), now(), $1) RETURNING id`,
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

// bindJmapMailbox writes the binding an import writes: the JMAP mailbox id the
// server minted for one folder here.
func bindJmapMailbox(t *testing.T, s *store.Store, accountID, mailboxID int32, jmapID string) {
	t.Helper()
	ctx := context.Background()

	var userID int32
	if err := s.DB().QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, accountID).Scan(&userID); err != nil {
		t.Fatalf("read the account's user: %v", err)
	}
	var labelID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO label (name, created_at, updated_at, usr_id)
		VALUES ($1, now(), now(), $2) RETURNING id`, jmapID, userID).Scan(&labelID); err != nil {
		t.Fatalf("insert label: %v", err)
	}
	if _, err := s.DB().Exec(ctx, `
		INSERT INTO label_binding (account_id, label_id, mailbox_id, jmap_mailbox_id, created_at, updated_at)
		VALUES ($1, $2, $3, $4, now(), now())`, accountID, labelID, mailboxID, jmapID); err != nil {
		t.Fatalf("bind mailbox %d to %s: %v", mailboxID, jmapID, err)
	}
}

// pointAt asks the account to read its session from the fake server.
func pointAt(t *testing.T, s *store.Store, accountID int32, sessionURL string) {
	t.Helper()
	if _, err := s.DB().Exec(context.Background(), `
		UPDATE account SET settings = jsonb_build_object('sync.jmap.session_url', $2::text)
		WHERE id = $1`, accountID, sessionURL); err != nil {
		t.Fatalf("point the account at the fake server: %v", err)
	}
}

// seedJmapMessage writes the row a JMAP import writes: the server's id on the
// message, and one location in the folder it arrived in with no IMAP UID, because
// JMAP has none.
func seedJmapMessage(t *testing.T, s *store.Store, accountID, mailboxID int32, jmapID string) int32 {
	t.Helper()
	ctx := context.Background()

	var id int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO message (account_id, mailbox_id, jmap_id, subject, has_attachments,
		                     flags, cancelled, created_at, updated_at)
		VALUES ($1, $2, $3, 'seeded', false, '[]'::json, false, now(), now()) RETURNING id`,
		accountID, mailboxID, jmapID).Scan(&id); err != nil {
		t.Fatalf("insert message %s: %v", jmapID, err)
	}
	if _, err := s.DB().Exec(ctx, `
		INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
		VALUES ($1, NULL, $2, '[]'::json)`, mailboxID, id); err != nil {
		t.Fatalf("insert location of %s: %v", jmapID, err)
	}
	return id
}

// patchOf is the patch the fake server was asked for one Email, and whether it was
// asked for one at all.
func patchOf(t *testing.T, fake *fakeJmap, emailID string) (map[string]any, bool) {
	t.Helper()
	for _, raw := range fake.bodies {
		var call struct {
			MethodCalls [][]any `json:"methodCalls"`
		}
		if err := json.Unmarshal(raw, &call); err != nil || len(call.MethodCalls) == 0 {
			continue
		}
		args, ok := call.MethodCalls[0][1].(map[string]any)
		if !ok {
			continue
		}
		update, ok := args["update"].(map[string]any)
		if !ok {
			continue
		}
		if patch, named := update[emailID].(map[string]any); named {
			return patch, true
		}
	}
	return nil, false
}

// TestJmapPushesSeenAndStarred: the keywords the server is asked for are the ones
// local truth describes, and the marker clears only because the server answered.
func TestJmapPushesSeenAndStarred(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := jmapFixture(t, s)
	id := seedJmapMessage(t, s, accountID, inboxID, "em-1")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.SetStarred(ctx, accountID, id, true); err != nil {
		t.Fatalf("set starred: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeJmap{}
	srv := fake.server(t)
	pointAt(t, s, accountID, srv.URL+"/.well-known/jmap")

	push := &Pusher{Store: s}
	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Flags != 1 || len(result.Refusals) != 0 {
		t.Fatalf("result = %+v, want 1 flag and no refusal", result)
	}

	patch, asked := patchOf(t, fake, "em-1")
	if !asked {
		t.Fatalf("the server was asked for no patch of em-1: %q", fake.bodies)
	}
	if patch["keywords/$seen"] != true || patch["keywords/$flagged"] != true {
		t.Fatalf("patch = %v, want $seen and $flagged set", patch)
	}

	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after a successful push = %d, err %v, want 0", pending, err)
	}

	// Idempotent: the second run finds nothing to send.
	before := fake.requests
	again, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("second write-back: %v", err)
	}
	if again.Flags != 0 || fake.requests != before {
		t.Fatalf("second run pushed %d flags and asked %d more times, want 0 and none", again.Flags, fake.requests-before)
	}
}

// TestJmapMoveChangesTheMailboxIDs: a move is the mailboxIds entry leaving and the
// other arriving, and the folder the message is filed in here moves with it, so the
// next move starts where this one ended.
func TestJmapMoveChangesTheMailboxIDs(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, trashID := jmapFixture(t, s)
	bindJmapMailbox(t, s, accountID, inboxID, "mb-inbox")
	bindJmapMailbox(t, s, accountID, trashID, "mb-trash")

	id := seedJmapMessage(t, s, accountID, inboxID, "em-2")
	if _, err := s.MoveMessage(ctx, accountID, id, trashID); err != nil {
		t.Fatalf("move to trash: %v", err)
	}
	if err := s.MarkMovePending(ctx, accountID, id); err != nil {
		t.Fatalf("mark move pending: %v", err)
	}

	fake := &fakeJmap{}
	srv := fake.server(t)
	pointAt(t, s, accountID, srv.URL+"/.well-known/jmap")

	push := &Pusher{Store: s}
	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Moves != 1 {
		t.Fatalf("moves = %d, want 1", result.Moves)
	}

	patch, asked := patchOf(t, fake, "em-2")
	if !asked {
		t.Fatalf("the server was asked for no patch of em-2: %q", fake.bodies)
	}
	if value, named := patch["mailboxIds/mb-inbox"]; !named || value != nil {
		t.Fatalf("mailboxIds/mb-inbox = %v (named %v), want an explicit null", value, named)
	}
	if patch["mailboxIds/mb-trash"] != true {
		t.Fatalf("mailboxIds/mb-trash = %v, want true", patch["mailboxIds/mb-trash"])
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
}

// TestAJmapFolderWithNoBindingIsSettled: JMAP mints its own mailbox ids, so a folder
// nothing bound has no destination to name. The change is settled rather than
// retried forever, and nothing is sent.
func TestAJmapFolderWithNoBindingIsSettled(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, trashID := jmapFixture(t, s)
	id := seedJmapMessage(t, s, accountID, inboxID, "em-3")

	if _, err := s.MoveMessage(ctx, accountID, id, trashID); err != nil {
		t.Fatalf("move to trash: %v", err)
	}
	if err := s.MarkMovePending(ctx, accountID, id); err != nil {
		t.Fatalf("mark move pending: %v", err)
	}

	fake := &fakeJmap{}
	srv := fake.server(t)
	pointAt(t, s, accountID, srv.URL+"/.well-known/jmap")

	push := &Pusher{Store: s}
	if _, err := push.Push(ctx, accountID); err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if _, asked := patchOf(t, fake, "em-3"); asked {
		t.Fatalf("the server was asked to move a message into a mailbox it never named")
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after a settled move = %d, err %v, want 0", pending, err)
	}
}

// TestJmapRefusalKeepsTheMarker: the server's refusal is reported as its own
// sentence and nothing is cleared, so the next tick tries again and the screen can
// say what is waiting.
func TestJmapRefusalKeepsTheMarker(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := jmapFixture(t, s)
	id := seedJmapMessage(t, s, accountID, inboxID, "em-4")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeJmap{answer: `["Email/set",{"accountId":"acc-1","notUpdated":{"em-4":{"type":"invalidProperties","description":"Keywords are not supported for this account."}}}, "s"]`}
	srv := fake.server(t)
	pointAt(t, s, accountID, srv.URL+"/.well-known/jmap")

	push := &Pusher{Store: s}
	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("a refusal ended the pass: %v", err)
	}
	if len(result.Refusals) != 1 {
		t.Fatalf("refusals = %v, want 1", result.Refusals)
	}
	want := "invalidProperties: Keywords are not supported for this account."
	if result.Refusals[0].Err.Error() != want {
		t.Fatalf("refusal = %q, want the server's own sentence %q", result.Refusals[0].Err, want)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 1 {
		t.Fatalf("pending after a refusal = %d, err %v, want 1 (retryable)", pending, err)
	}
}

// TestAJmapAccountIsMarkedForTheWriteback: the marker means "a pass can carry this",
// and the protocol column saying jmap is enough to have one.
func TestAJmapAccountIsMarkedForTheWriteback(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := jmapFixture(t, s)
	id := seedJmapMessage(t, s, accountID, inboxID, "em-5")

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
		t.Fatalf("pending for a JMAP account = %d, want 1", pending)
	}
	provider, err := s.WritebackProvider(ctx, accountID)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	if provider != store.ProviderJmap {
		t.Fatalf("provider = %q, want %q", provider, store.ProviderJmap)
	}

	accounts, err := s.AccountsWithPendingWriteback(ctx)
	if err != nil {
		t.Fatalf("accounts with pending write-back: %v", err)
	}
	if !containsAccount(accounts, accountID) {
		t.Fatalf("account %d is waiting but the sweep was not told: %v", accountID, accounts)
	}
}

// TestJmapPassIsTheSyncProvider: the scheduler's interface is what the tick and the
// button share, so the JMAP pass answers it and not a parallel one.
func TestJmapPassIsTheSyncProvider(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	var provider sync.Provider = &Pusher{Store: s}
	if provider == nil {
		t.Fatal("the JMAP pass does not answer the write-back's provider interface")
	}
}

// TestSweepCarriesAJmapAccount: the tick, not the button, is the mechanism. The
// sweep finds the account by its markers through the store and lands on the JMAP
// pass, which is the join #233 asks for.
func TestSweepCarriesAJmapAccount(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _ := jmapFixture(t, s)
	id := seedJmapMessage(t, s, accountID, inboxID, "em-6")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeJmap{}
	srv := fake.server(t)
	pointAt(t, s, accountID, srv.URL+"/.well-known/jmap")

	writer := &sync.Writer{
		Accounts: s,
		Claims:   sync.NewClaims(),
		Dial: func(context.Context, int32) (sync.Provider, sync.Closer, error) {
			return &Pusher{Store: s}, nil, nil
		},
	}

	result, err := writer.Sweep(ctx)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.Flags < 1 {
		t.Fatalf("sweep carried %d flags, want at least the one this test set: %+v", result.Flags, result)
	}
	if _, asked := patchOf(t, fake, "em-6"); !asked {
		t.Fatalf("the sweep never asked the server for em-6")
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after the sweep = %d, err %v, want 0", pending, err)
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
