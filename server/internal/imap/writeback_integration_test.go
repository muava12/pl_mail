//go:build integration

package imap

import (
	"context"
	"errors"
	"fmt"
	"net"
	"testing"
	"time"

	goimap "github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The write-back: what the person changed here must reach the server (#141).
//
// These tests use the reference's frozen schema and a real IMAP server in the
// process, because the behaviour worth proving is the one that emerges from the
// two together: a local move files a message by mailbox id, the write-back
// speaks UIDs to a server, and the uid the server answers with is what makes the
// next write possible. A fake target would assert all of that into existence.

// startMemServerWithTrash runs an in-process IMAP server holding n plain
// messages in INBOX and an empty Trash, so a move has somewhere to go. Extra
// folders are created after the Trash, for a test that needs a second
// destination.
func startMemServerWithTrash(t *testing.T, n int, extra ...string) string {
	t.Helper()

	user := imapmemserver.NewUser("writeback@plmail.test", "secret")
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatalf("create INBOX: %v", err)
	}
	if err := user.Create("Trash", nil); err != nil {
		t.Fatalf("create Trash: %v", err)
	}
	for _, folder := range extra {
		if err := user.Create(folder, nil); err != nil {
			t.Fatalf("create %s: %v", folder, err)
		}
	}
	for i := 0; i < n; i++ {
		body := fmt.Sprintf("Subject: message %d\r\n\r\nbody of message %d\r\n", i+1, i+1)
		if _, err := user.Append("INBOX", newLiteral([]byte(body)), &goimap.AppendOptions{}); err != nil {
			t.Fatalf("append %d: %v", i, err)
		}
	}

	srv := imapserver.New(&imapserver.Options{
		InsecureAuth: true,
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return imapmemserver.NewUserSession(user), nil, nil
		},
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	return ln.Addr().String()
}

// writebackFixture makes a user with one IMAP account holding an INBOX and a
// Trash, so the store can be asked for pending work by account id.
func writebackFixture(t *testing.T, s *store.Store, host string, port int) (accountID, inboxID, trashID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("writeback-%d@plmail.test", time.Now().UnixNano())

	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Write', 'Back', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol, imap_host, imap_port,
		                     imap_encryption, password)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap', $3, $4, 'none', 'x')
		RETURNING id`, email, userID, host, port).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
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

// readFixture imports the in-process server's INBOX and answers the account row
// plus a client still pointed at INBOX.
func readFixture(t *testing.T, addr string, s *store.Store) (int32, int32, int32, *Client) {
	t.Helper()
	ctx := context.Background()

	_, portText, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %s: %v", addr, err)
	}
	var port int
	if _, err := fmt.Sscanf(portText, "%d", &port); err != nil {
		t.Fatalf("port %s: %v", portText, err)
	}

	accountID, inboxID, trashID := writebackFixture(t, s, "127.0.0.1", port)

	client, err := Dial(addr, "writeback@plmail.test", "secret", "INBOX")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	im := &sync.Importer{Store: s, Source: client, PageSize: 50}
	if err := im.Run(ctx, inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}
	return accountID, inboxID, trashID, client
}

// messageIDByUID is the row the importer wrote for one uid.
func messageIDByUID(t *testing.T, s *store.Store, mailboxID int32, uid uint32) int32 {
	t.Helper()
	var id int32
	if err := s.DB().QueryRow(context.Background(),
		`SELECT id FROM message WHERE mailbox_id = $1 AND imap_uid = $2`,
		mailboxID, uid).Scan(&id); err != nil {
		t.Fatalf("find message uid %d: %v", uid, err)
	}
	return id
}

// TestWritebackPushesSeenAndStarred: a read and a star change made here reach
// the server, and a second run has nothing left to carry.
func TestWritebackPushesSeenAndStarred(t *testing.T) {
	addr := startMemServerWithTrash(t, 3)
	ctx := context.Background()

	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	accountID, inboxID, _, client := readFixture(t, addr, s)

	id := messageIDByUID(t, s, inboxID, 2)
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

	push := &sync.Pusher{Store: s, Target: client}
	result, err := push.Run(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Flags != 1 {
		t.Fatalf("flags pushed = %d, want 1", result.Flags)
	}
	if len(result.Refusals) != 0 {
		t.Fatalf("refusals = %v, want none", result.Refusals)
	}

	fetched, err := client.Fetch(ctx, 2)
	if err != nil {
		t.Fatalf("fetch after write-back: %v", err)
	}
	if !hasFlag(fetched.Flags, `\Seen`) {
		t.Fatalf("server flags after write-back = %v, want \\Seen", fetched.Flags)
	}
	if !hasFlag(fetched.Flags, `\Flagged`) {
		t.Fatalf("server flags after write-back = %v, want \\Flagged", fetched.Flags)
	}

	pending, err := s.PendingWriteback(ctx, accountID)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending after a successful push = %d, want 0", pending)
	}

	// Idempotent: the second run finds nothing to send.
	again, err := push.Run(ctx, accountID)
	if err != nil {
		t.Fatalf("second write-back: %v", err)
	}
	if again.Flags != 0 {
		t.Fatalf("second run pushed %d flag changes, want 0", again.Flags)
	}
}

func hasFlag(flags []string, want string) bool {
	for _, flag := range flags {
		if flag == want {
			return true
		}
	}
	return false
}

// TestWritebackMovesTheMessageOnTheServer: a local move is a local write, so the
// message has to leave the server's INBOX and arrive in its Trash, and the uid
// the server answers with is what the next write needs.
func TestWritebackMovesTheMessageOnTheServer(t *testing.T) {
	addr := startMemServerWithTrash(t, 3)
	ctx := context.Background()

	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	accountID, inboxID, trashID, client := readFixture(t, addr, s)

	id := messageIDByUID(t, s, inboxID, 2)
	if _, err := s.MoveMessage(ctx, accountID, id, trashID); err != nil {
		t.Fatalf("move to trash: %v", err)
	}
	if err := s.MarkMovePending(ctx, accountID, id); err != nil {
		t.Fatalf("mark move pending: %v", err)
	}

	push := &sync.Pusher{Store: s, Target: client}
	result, err := push.Run(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Moves != 1 {
		t.Fatalf("moves pushed = %d, want 1", result.Moves)
	}

	if err := client.Select("INBOX"); err != nil {
		t.Fatalf("select INBOX: %v", err)
	}
	inboxUIDs, err := client.UIDs(ctx, 1, ^uint32(0), 0)
	if err != nil {
		t.Fatalf("inbox uids: %v", err)
	}
	for _, uid := range inboxUIDs {
		if uid == 2 {
			t.Fatalf("uid 2 is still in the server's INBOX: %v", inboxUIDs)
		}
	}

	if err := client.Select("Trash"); err != nil {
		t.Fatalf("select Trash: %v", err)
	}
	trashUIDs, err := client.UIDs(ctx, 1, ^uint32(0), 0)
	if err != nil {
		t.Fatalf("trash uids: %v", err)
	}
	if len(trashUIDs) != 1 {
		t.Fatalf("server Trash holds %d messages, want 1", len(trashUIDs))
	}
	moved, err := client.Fetch(ctx, trashUIDs[0])
	if err != nil {
		t.Fatalf("fetch moved: %v", err)
	}
	if want := "body of message 2"; !containsBytes(moved.Raw, want) {
		t.Fatalf("server Trash holds the wrong message: %q", string(moved.Raw))
	}

	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after the move = %d, err %v, want 0", pending, err)
	}

	// The destination copy carries the uid the server assigned, so a second move
	// from Trash can name it.
	var uid *int32
	if err := s.DB().QueryRow(ctx, `
		SELECT imap_uid FROM message_location WHERE message_id = $1 AND mailbox_id = $2`,
		id, trashID).Scan(&uid); err != nil {
		t.Fatalf("read destination location: %v", err)
	}
	if uid == nil || uint32(*uid) != trashUIDs[0] {
		t.Fatalf("destination uid = %v, want %d", uid, trashUIDs[0])
	}

	// Idempotent: the second run finds nothing to send.
	again, err := push.Run(ctx, accountID)
	if err != nil {
		t.Fatalf("second write-back: %v", err)
	}
	if again.Moves != 0 {
		t.Fatalf("second run pushed %d moves, want 0", again.Moves)
	}
}

func containsBytes(haystack []byte, needle string) bool {
	return len(needle) == 0 || indexBytes(haystack, []byte(needle)) >= 0
}

func indexBytes(haystack, needle []byte) int {
	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true
		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

// refusing is a provider that answers the write with a refusal, which is the
// state the person has to be able to see.
type refusing struct {
	sync.Target
}

// errProviderRefused is the server's own answer, a NO with the protocol's own
// type, because that distinction is what tells a refusal from a dead connection.
var errProviderRefused = &goimap.Error{Type: goimap.StatusResponseTypeNo, Text: "[ALERT] mailbox is full"}

func (refusing) StoreFlags(uint32, []string, []string) error { return errProviderRefused }

// TestWritebackReportsAProviderRefusal: a refusal is answered as a refusal and
// the change stays pending, so the next run tries again and the person is told.
func TestWritebackReportsAProviderRefusal(t *testing.T) {
	addr := startMemServerWithTrash(t, 2)
	ctx := context.Background()

	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	accountID, inboxID, _, client := readFixture(t, addr, s)

	id := messageIDByUID(t, s, inboxID, 1)
	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	push := &sync.Pusher{Store: s, Target: refusing{Target: client}}
	result, err := push.Run(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if len(result.Refusals) != 1 {
		t.Fatalf("refusals = %v, want 1", result.Refusals)
	}
	var refused *goimap.Error
	if !errors.As(result.Refusals[0].Err, &refused) || refused.Text != errProviderRefused.Text {
		t.Fatalf("refusal = %v, want %v", result.Refusals[0].Err, errProviderRefused)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 1 {
		t.Fatalf("pending after a refusal = %d, err %v, want 1 (retryable)", pending, err)
	}

	// The server was not told, so its flags are unchanged.
	fetched, err := client.Fetch(ctx, 1)
	if err != nil {
		t.Fatalf("fetch after refusal: %v", err)
	}
	if hasFlag(fetched.Flags, `\Seen`) {
		t.Fatalf("server flags = %v, want unchanged", fetched.Flags)
	}
}

// TestWritebackIsNotMarkedForAnAccountWithNoPass: a marker means "a pass can
// carry this". POP3 can neither flag nor move a message, so a marker there would be
// a count that never reaches zero and a person told about work no pass can do.
//
// A Gmail or Microsoft account is marked since #225, which is why this test no
// longer proves the guard by putting one here: that case lives in
// internal/gmail, beside the pass that drains it.
func TestWritebackIsNotMarkedForAnAccountWithNoPass(t *testing.T) {
	addr := startMemServerWithTrash(t, 2)
	ctx := context.Background()

	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	accountID, inboxID, _, _ := readFixture(t, addr, s)

	// The account becomes a POP3 one: same row, a protocol with no write-back path.
	if _, err := s.DB().Exec(ctx, `
		UPDATE account SET incoming_protocol = 'pop3', imap_host = NULL WHERE id = $1`,
		accountID); err != nil {
		t.Fatalf("make the account a POP3 one: %v", err)
	}

	id := messageIDByUID(t, s, inboxID, 1)
	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}
	if err := s.MarkMovePending(ctx, accountID, id); err != nil {
		t.Fatalf("mark move pending: %v", err)
	}

	pending, err := s.PendingWriteback(ctx, accountID)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	if pending != 0 {
		t.Fatalf("pending for a POP3 account = %d, want 0", pending)
	}
}

// TestTheSweepCarriesAnImapAccount: since #225 the button is a convenience and the
// tick is the mechanism, so a change has to reach the server without anybody
// pressing anything. The sweep finds the account through its markers and runs this
// package's own pass over a connection the pass dials itself.
func TestTheSweepCarriesAnImapAccount(t *testing.T) {
	addr := startMemServerWithTrash(t, 2)
	ctx := context.Background()

	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	accountID, inboxID, _, client := readFixture(t, addr, s)

	id := messageIDByUID(t, s, inboxID, 1)
	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	// The pass dials from the account row, not from the client readFixture already
	// holds, so the row has to name the in-process server's own login.
	if _, err := s.DB().Exec(ctx, `
		UPDATE account SET username = 'writeback@plmail.test', password = 'secret' WHERE id = $1`,
		accountID); err != nil {
		t.Fatalf("point the account at the in-process server: %v", err)
	}

	runner := &Runner{Store: s}
	writer := &sync.Writer{
		Accounts: s,
		Claims:   sync.NewClaims(),
		Dial: func(context.Context, int32) (sync.Provider, sync.Closer, error) {
			return runner, nil, nil
		},
	}

	result, err := writer.Sweep(ctx)
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.Flags < 1 {
		t.Fatalf("the sweep carried %d flags, want at least this test's one: %+v", result.Flags, result)
	}

	fetched, err := client.Fetch(ctx, 1)
	if err != nil {
		t.Fatalf("fetch after the sweep: %v", err)
	}
	if !hasFlag(fetched.Flags, `\Seen`) {
		t.Fatalf("server flags after the sweep = %v, want \\Seen", fetched.Flags)
	}
	if pending, err := s.PendingWriteback(ctx, accountID); err != nil || pending != 0 {
		t.Fatalf("pending after the sweep = %d, err %v, want 0", pending, err)
	}
}
