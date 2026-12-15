//go:build integration

package graph

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The Graph write-back, against a real database and a fake Exchange (#233).
//
// The two are needed together. A fake Exchange alone would let the test assert its
// own script; a real database alone would never show what Exchange was asked. What
// these tests prove is the join: a person's write sets a marker, graph_id names the
// message, the patch reaches the provider, and the marker clears only for what the
// provider accepted.

// graphFixture makes one Microsoft account, the shape the reference records for an
// Exchange connection: an OAuth2 account whose protocol column still says imap and
// which has no IMAP host at all.
func graphFixture(t *testing.T, s *store.Store) (accountID, inboxID, trashID, userID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("graph-writeback-%d@plmail.test", time.Now().UnixNano())

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Graph', 'Write', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, oauth_provider, oauth_access_token, created_at,
		                     updated_at, usr_id, is_primary, graph_delta_links, incoming_protocol)
		VALUES ($1, 'oauth2', 'microsoft', 'token-abc', now(), now(), $2, true, '{}', 'imap')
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
		VALUES ('Deleted Items', 'Deleted Items', '\Trash', true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&trashID); err != nil {
		t.Fatalf("insert trash: %v", err)
	}
	return accountID, inboxID, trashID, userID
}

// seedGraphMessage writes the row an Exchange import writes: the provider's id on
// the message, and one location in the folder it arrived in with no IMAP UID,
// because Exchange has none.
func seedGraphMessage(t *testing.T, s *store.Store, accountID, mailboxID int32, graphID string) int32 {
	t.Helper()
	ctx := context.Background()

	var id int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO message (account_id, mailbox_id, graph_id, subject, has_attachments,
		                     flags, cancelled, created_at, updated_at)
		VALUES ($1, $2, $3, 'seeded', false, '[]'::json, false, now(), now()) RETURNING id`,
		accountID, mailboxID, graphID).Scan(&id); err != nil {
		t.Fatalf("insert message %s: %v", graphID, err)
	}
	if _, err := s.DB().Exec(ctx, `
		INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
		VALUES ($1, NULL, $2, '[]'::json)`, mailboxID, id); err != nil {
		t.Fatalf("insert location of %s: %v", graphID, err)
	}
	return id
}

// TestGraphPushesSeenAndStarred: the state Exchange is asked for is the one local
// truth describes, and the marker clears only because the provider answered.
func TestGraphPushesSeenAndStarred(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _, _ := graphFixture(t, s)
	id := seedGraphMessage(t, s, accountID, inboxID, "gr-1")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.SetStarred(ctx, accountID, id, true); err != nil {
		t.Fatalf("set starred: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeGraph{status: http.StatusOK, body: `{"id":"gr-1"}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Flags != 1 || len(result.Refusals) != 0 {
		t.Fatalf("result = %+v, want 1 flag and no refusal", result)
	}
	if fake.requests != 1 {
		t.Fatalf("Exchange was asked %d times, want 1", fake.requests)
	}
	var body struct {
		IsRead bool `json:"isRead"`
		Flag   struct {
			FlagStatus string `json:"flagStatus"`
		} `json:"flag"`
	}
	if err := json.Unmarshal(fake.bodies[0], &body); err != nil {
		t.Fatalf("the body is not a message request: %q", string(fake.bodies[0]))
	}
	if !body.IsRead || body.Flag.FlagStatus != "flagged" {
		t.Fatalf("request = %q, want isRead true and flagged", string(fake.bodies[0]))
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
		t.Fatalf("second run pushed %d flags and asked Exchange %d times, want 0 and 1", again.Flags, fake.requests)
	}
}

// TestGraphMoveToTrashNamesTheWellKnownFolder: a folder the folder sync has not
// bound still has a destination, because Exchange fixes its own standard folders by
// name and deleteditems is the trash.
func TestGraphMoveToTrashNamesTheWellKnownFolder(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, trashID, _ := graphFixture(t, s)
	id := seedGraphMessage(t, s, accountID, inboxID, "gr-2")

	if _, err := s.MoveMessage(ctx, accountID, id, trashID); err != nil {
		t.Fatalf("move to trash: %v", err)
	}
	if err := s.MarkMovePending(ctx, accountID, id); err != nil {
		t.Fatalf("mark move pending: %v", err)
	}

	fake := &fakeGraph{status: http.StatusCreated, body: `{"id":"gr-2-after"}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Moves != 1 {
		t.Fatalf("moves = %d, want 1", result.Moves)
	}
	if want := "/v1.0/me/messages/gr-2/move"; fake.address[0] != want {
		t.Fatalf("address = %q, want %q", fake.address[0], want)
	}
	var body struct {
		DestinationID string `json:"destinationId"`
	}
	if err := json.Unmarshal(fake.bodies[0], &body); err != nil {
		t.Fatalf("the body is not a move request: %q", string(fake.bodies[0]))
	}
	if body.DestinationID != "deleteditems" {
		t.Fatalf("destination = %q, want deleteditems", body.DestinationID)
	}

	// The id the mailbox answered stands on the row, and the folder with it.
	var (
		mailboxID int32
		graphID   string
	)
	if err := s.DB().QueryRow(ctx, `SELECT mailbox_id, graph_id FROM message WHERE id = $1`, id).
		Scan(&mailboxID, &graphID); err != nil {
		t.Fatalf("read the message back: %v", err)
	}
	if mailboxID != trashID {
		t.Fatalf("message sits in mailbox %d, want the trash %d", mailboxID, trashID)
	}
	if graphID != "gr-2-after" {
		t.Fatalf("graph_id = %q, want the id Exchange answered", graphID)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after the move = %d, err %v, want 0", pending, err)
	}
}

// TestGraphMoveUsesTheBoundFolder: a folder the folder sync bound is the mailbox's
// own, whatever it is called, so the move names that id rather than a well-known
// name.
func TestGraphMoveUsesTheBoundFolder(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _, userID := graphFixture(t, s)
	id := seedGraphMessage(t, s, accountID, inboxID, "gr-3")

	var archiveID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('Archive', 'Archive', true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&archiveID); err != nil {
		t.Fatalf("insert archive: %v", err)
	}
	var labelID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO label (name, created_at, updated_at, usr_id)
		VALUES ('Archive', now(), now(), $1) RETURNING id`, userID).Scan(&labelID); err != nil {
		t.Fatalf("insert label: %v", err)
	}
	if _, err := s.DB().Exec(ctx, `
		INSERT INTO label_binding (account_id, label_id, mailbox_id, graph_folder_id, created_at, updated_at)
		VALUES ($1, $2, $3, 'AAMkAGI2-archive', now(), now())`,
		accountID, labelID, archiveID); err != nil {
		t.Fatalf("bind the archive folder: %v", err)
	}

	if _, err := s.MoveMessage(ctx, accountID, id, archiveID); err != nil {
		t.Fatalf("move to archive: %v", err)
	}
	if err := s.MarkMovePending(ctx, accountID, id); err != nil {
		t.Fatalf("mark move pending: %v", err)
	}

	fake := &fakeGraph{status: http.StatusCreated, body: `{"id":"gr-3"}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	if _, err := push.Push(ctx, accountID); err != nil {
		t.Fatalf("write-back: %v", err)
	}
	var body struct {
		DestinationID string `json:"destinationId"`
	}
	if err := json.Unmarshal(fake.bodies[0], &body); err != nil {
		t.Fatalf("the body is not a move request: %q", string(fake.bodies[0]))
	}
	if body.DestinationID != "AAMkAGI2-archive" {
		t.Fatalf("destination = %q, want the bound folder id", body.DestinationID)
	}
}

// TestGraphRefusalKeepsTheMarker: Exchange's refusal is reported as its own
// sentence and nothing is cleared, so the next tick tries again and the screen can
// say what is waiting.
func TestGraphRefusalKeepsTheMarker(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _, _ := graphFixture(t, s)
	id := seedGraphMessage(t, s, accountID, inboxID, "gr-4")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeGraph{status: http.StatusNotFound,
		body: `{"error":{"code":"ErrorItemNotFound","message":"The specified object was not found in the store."}}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	result, err := push.Push(ctx, accountID)
	if err != nil {
		t.Fatalf("a refusal ended the pass: %v", err)
	}
	if len(result.Refusals) != 1 {
		t.Fatalf("refusals = %v, want 1", result.Refusals)
	}
	want := "ErrorItemNotFound: The specified object was not found in the store."
	if result.Refusals[0].Err.Error() != want {
		t.Fatalf("refusal = %q, want Exchange's own sentence %q", result.Refusals[0].Err, want)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 1 {
		t.Fatalf("pending after a refusal = %d, err %v, want 1 (retryable)", pending, err)
	}
}

// TestGraphUnauthorizedKeepsEveryMarker: a 401 is this server's token, not a
// decision about one message. The pass stops, every marker stays, and nothing is
// written down as refused.
func TestGraphUnauthorizedKeepsEveryMarker(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _, _ := graphFixture(t, s)
	id := seedGraphMessage(t, s, accountID, inboxID, "gr-5")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeGraph{status: http.StatusUnauthorized,
		body: `{"error":{"code":"InvalidAuthenticationToken","message":"Access token has expired."}}`}
	push := &Pusher{Store: s, Base: fake.server(t).URL}

	result, err := push.Push(ctx, accountID)
	if err == nil {
		t.Fatal("a 401 ended the pass without an error")
	}
	if len(result.Refusals) != 0 {
		t.Fatalf("refusals = %v, want none: a dead token says nothing about one message", result.Refusals)
	}
	if pending, perr := s.PendingWriteback(ctx, accountID); perr != nil || pending != 1 {
		t.Fatalf("pending after a 401 = %d, err %v, want 1", pending, perr)
	}
}

// TestAMicrosoftAccountIsMarkedForTheWriteback: the marker means "a pass can carry
// this", and graph has one now, so the guard admits the account — the other half of
// the rule #234 wrote when it did not.
func TestAMicrosoftAccountIsMarkedForTheWriteback(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _, _ := graphFixture(t, s)
	id := seedGraphMessage(t, s, accountID, inboxID, "gr-6")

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
		t.Fatalf("pending for a Microsoft account = %d, want 1", pending)
	}
	provider, err := s.WritebackProvider(ctx, accountID)
	if err != nil {
		t.Fatalf("provider: %v", err)
	}
	if provider != store.ProviderGraph {
		t.Fatalf("provider = %q, want %q", provider, store.ProviderGraph)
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

// TestGraphPassIsTheSyncProvider: the scheduler's interface is what the tick and
// the button share, so the Graph pass answers it and not a parallel one.
func TestGraphPassIsTheSyncProvider(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	var provider sync.Provider = &Pusher{Store: s}
	if provider == nil {
		t.Fatal("the Graph pass does not answer the write-back's provider interface")
	}
}

// TestSweepCarriesAGraphAccount: the tick, not the button, is the mechanism. The
// sweep finds the account by its markers through the store and lands on the Graph
// pass, which is the join #233 asks for.
func TestSweepCarriesAGraphAccount(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	accountID, inboxID, _, _ := graphFixture(t, s)
	id := seedGraphMessage(t, s, accountID, inboxID, "gr-7")

	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	fake := &fakeGraph{status: http.StatusOK, body: `{"id":"gr-7"}`}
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
	if fake.requests < 1 {
		t.Fatalf("Exchange was asked %d times, want at least the one pass this test needs", fake.requests)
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
