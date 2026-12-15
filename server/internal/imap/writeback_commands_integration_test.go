//go:build integration

package imap

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	stdsync "sync"
	"testing"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The write-back's wire commands, asserted as commands (#141).
//
// The other write-back tests ask the server what it holds afterwards, which is
// the behaviour a person sees. This one reads what this port actually sends,
// because three properties are invisible in the resulting state and all three
// are the contract: a move is a UID MOVE and not a COPY with a \Deleted and an
// EXPUNGE behind it, a flag change is one UID STORE with .SILENT carrying both
// flags, and a second pass sends nothing at all. A recording TCP proxy sits
// between the client and the in-process server, so the assertions read the same
// framing a real server does.

// commandLog is what the client sent, one line per command, without the CRLF.
type commandLog struct {
	mu    stdsync.Mutex
	lines []string
}

func (l *commandLog) add(line string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
}

// matching answers the recorded commands that carry every given word, with
// quotes removed so the server's own quoting of a mailbox name cannot make an
// assertion look wrong for the wrong reason.
func (l *commandLog) matching(words ...string) []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	var out []string
	for _, line := range l.lines {
		plain := withoutTag(strings.ReplaceAll(line, `"`, ""))
		all := true
		for _, want := range words {
			if !strings.Contains(plain, want) {
				all = false
				break
			}
		}
		if all {
			out = append(out, plain)
		}
	}
	return out
}

// withoutTag drops the client's own tag, which changes per connection and says
// nothing about the command: "T10 UID STORE 2 ..." is the same command as
// "A4 UID STORE 2 ...".
func withoutTag(line string) string {
	if i := strings.Index(line, " "); i >= 0 {
		return line[i+1:]
	}
	return line
}

// all answers every recorded command, for the "nothing else was sent" checks.
func (l *commandLog) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.lines...)
}

// recordProxy listens in front of upstream and records what each client sends.
func recordProxy(t *testing.T, upstream string) (string, *commandLog) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("proxy listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	log := &commandLog{}
	go func() {
		for {
			client, err := ln.Accept()
			if err != nil {
				return
			}
			server, err := net.Dial("tcp", upstream)
			if err != nil {
				_ = client.Close()
				continue
			}
			go func() {
				defer client.Close()
				defer server.Close()
				var wg stdsync.WaitGroup
				wg.Add(2)
				go func() { defer wg.Done(); recordCopy(server, client, log) }()
				go func() { defer wg.Done(); _, _ = io.Copy(client, server) }()
				wg.Wait()
			}()
		}
	}()
	return ln.Addr().String(), log
}

// recordCopy forwards bytes to the server and keeps the complete client lines.
// A command can arrive across more than one read, so only a CRLF closes a line.
func recordCopy(dst io.Writer, src io.Reader, log *commandLog) {
	buf := make([]byte, 4096)
	var pending []byte
	for {
		n, err := src.Read(buf)
		if n > 0 {
			if _, werr := dst.Write(buf[:n]); werr != nil {
				return
			}
			pending = append(pending, buf[:n]...)
			for {
				i := bytes.Index(pending, []byte("\r\n"))
				if i < 0 {
					break
				}
				log.add(string(pending[:i]))
				pending = pending[i+2:]
			}
		}
		if err != nil {
			return
		}
	}
}

// recordedFixture is startMemServerWithTrash behind the recording proxy, with
// the Archive folder a move needs and an imported INBOX, so the store can be
// asked for pending work by account id.
func recordedFixture(t *testing.T, s *store.Store) (accountID, inboxID int32, target *Client, log *commandLog) {
	t.Helper()

	upstream := startMemServerWithTrash(t, 3, "Archive")
	proxyAddr, log := recordProxy(t, upstream)

	accountID, inboxID, _, client := readFixture(t, proxyAddr, s)
	if _, err := s.DB().Exec(context.Background(),
		`INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled,
		                      created_at, updated_at, account_id)
		 VALUES ('Archive', 'Archive', true, true, now(), now(), $1)`, accountID); err != nil {
		t.Fatalf("insert archive: %v", err)
	}
	return accountID, inboxID, client, log
}

// TestWritebackSendsTheMoveOnce: a local move is one command sequence naming the
// UID and the destination, and the second pass sends none of it again. Both
// ways a message is filed are here: into a folder the person picked, and into
// the account's Trash, which is the same write with a different destination.
//
// The in-process server advertises no MOVE, so what goes out here is the
// library's fallback: UID COPY, UID STORE +FLAGS.SILENT \Deleted, UID EXPUNGE.
// The library sends one UID MOVE instead when the server has it, which is the
// form a real mailbox server sees; client_move_test.go asserts that one, and a
// second fallback of our own would only mean two ways to move a message.
func TestWritebackSendsTheMoveOnce(t *testing.T) {
	for _, destination := range []string{"Archive", "Trash"} {
		t.Run(destination, func(t *testing.T) {
			ctx := context.Background()

			s, err := store.Open(ctx, testdb.DSN(t))
			if err != nil {
				t.Fatalf("open store: %v", err)
			}
			defer s.Close()

			accountID, inboxID, target, log := recordedFixture(t, s)
			var destinationID int32
			if err := s.DB().QueryRow(ctx,
				`SELECT id FROM mailbox WHERE account_id = $1 AND full_path = $2`,
				accountID, destination).Scan(&destinationID); err != nil {
				t.Fatalf("%s id: %v", destination, err)
			}

			const uid uint32 = 2
			id := messageIDByUID(t, s, inboxID, uid)
			if _, err := s.MoveMessage(ctx, accountID, id, destinationID); err != nil {
				t.Fatalf("move to %s: %v", destination, err)
			}
			if err := s.MarkMovePending(ctx, accountID, id); err != nil {
				t.Fatalf("mark move pending: %v", err)
			}

			push := &sync.Pusher{Store: s, Target: target}
			result, err := push.Run(ctx, accountID)
			if err != nil {
				t.Fatalf("write-back: %v", err)
			}
			if result.Moves != 1 {
				t.Fatalf("moves = %d, want 1", result.Moves)
			}

			copies := log.matching("UID COPY")
			if len(copies) != 1 {
				t.Fatalf("UID COPY commands = %q, want exactly one (all: %q)", copies, log.all())
			}
			if want := fmt.Sprintf("UID COPY %d %s", uid, destination); copies[0] != want {
				t.Fatalf("copy command = %q, want %q", copies[0], want)
			}
			if dels := log.matching("UID STORE", `\Deleted`); len(dels) != 1 {
				t.Fatalf("UID STORE \\Deleted commands = %q, want exactly one", dels)
			}
			if expunges := log.matching("EXPUNGE"); len(expunges) != 1 {
				t.Fatalf("EXPUNGE commands = %q, want exactly one", expunges)
			}

			// One move, one sequence: a second run has nothing left to carry.
			again, err := push.Run(ctx, accountID)
			if err != nil {
				t.Fatalf("second write-back: %v", err)
			}
			if again.Moves != 0 {
				t.Fatalf("second run moved %d messages, want 0", again.Moves)
			}
			if got := len(log.matching("UID COPY")); got != 1 {
				t.Fatalf("UID COPY commands after a second run = %d, want 1", got)
			}
			if got := len(log.matching("EXPUNGE")); got != 1 {
				t.Fatalf("EXPUNGE commands after a second run = %d, want 1", got)
			}
		})
	}
}

// TestWritebackSendsOneSilentStore: a read and a star change are one UID STORE
// carrying +FLAGS.SILENT and both flags, and the second pass sends none.
func TestWritebackSendsOneSilentStore(t *testing.T) {
	ctx := context.Background()

	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer s.Close()

	accountID, inboxID, target, log := recordedFixture(t, s)

	const uid uint32 = 2
	id := messageIDByUID(t, s, inboxID, uid)
	if _, err := s.SetSeen(ctx, accountID, id, true); err != nil {
		t.Fatalf("set seen: %v", err)
	}
	if err := s.SetStarred(ctx, accountID, id, true); err != nil {
		t.Fatalf("set starred: %v", err)
	}
	if err := s.MarkFlagsPending(ctx, accountID, id); err != nil {
		t.Fatalf("mark flags pending: %v", err)
	}

	push := &sync.Pusher{Store: s, Target: target}
	result, err := push.Run(ctx, accountID)
	if err != nil {
		t.Fatalf("write-back: %v", err)
	}
	if result.Flags != 1 {
		t.Fatalf("flags pushed = %d, want 1", result.Flags)
	}

	stores := log.matching("UID STORE")
	if len(stores) != 1 {
		t.Fatalf("UID STORE commands = %q, want exactly one", stores)
	}
	if want := fmt.Sprintf("UID STORE %d +FLAGS.SILENT (\\Seen \\Flagged)", uid); stores[0] != want {
		t.Fatalf("store command = %q, want %q", stores[0], want)
	}

	again, err := push.Run(ctx, accountID)
	if err != nil {
		t.Fatalf("second write-back: %v", err)
	}
	if again.Flags != 0 {
		t.Fatalf("second run pushed %d flag changes, want 0", again.Flags)
	}
	if got := len(log.matching("UID STORE")); got != 1 {
		t.Fatalf("UID STORE commands after a second run = %d, want 1", got)
	}
}
