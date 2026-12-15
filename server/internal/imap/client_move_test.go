package imap

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"strings"
	"sync"
	"testing"
)

// Which command a move is, asserted on the wire (#141).
//
// A server that advertises MOVE gets one UID MOVE. One that does not gets the
// library's fallback — UID COPY, UID STORE +FLAGS.SILENT \Deleted, UID EXPUNGE —
// and both end in the same place. The fallback is proven against a real
// in-process server in writeback_commands_integration_test.go; this file proves
// the MOVE form, because that is the one a real mailbox server (mail.inbox.lt
// answers MOVE) actually sees, and no in-process server here advertises it.
//
// The server below is a fake on purpose: it answers the six commands one move
// needs and records every line it was sent, so the test can say what went out.

// fakeMoveServer is an IMAP server that advertises MOVE and answers one move.
type fakeMoveServer struct {
	mu    sync.Mutex
	lines []string
	// destUID is the UID the server answers with in COPYUID.
	destUID uint32
}

func (f *fakeMoveServer) record(line string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lines = append(f.lines, line)
}

func (f *fakeMoveServer) sent() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]string(nil), f.lines...)
}

// startFakeMoveServer serves one connection at a time until the test ends.
func startFakeMoveServer(t *testing.T) (string, *fakeMoveServer) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("fake listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	f := &fakeMoveServer{destUID: 718}
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go f.serve(conn)
		}
	}()
	return ln.Addr().String(), f
}

func (f *fakeMoveServer) serve(conn net.Conn) {
	defer conn.Close()

	// The greeting carries the capabilities, so the client never has to ask.
	if _, err := io.WriteString(conn,
		"* OK [CAPABILITY IMAP4rev1 MOVE UIDPLUS] plmail fake server\r\n"); err != nil {
		return
	}

	reader := bufio.NewReader(conn)
	for {
		line, err := reader.ReadString('\n')
		if err != nil {
			return
		}
		line = strings.TrimRight(line, "\r\n")
		f.record(line)

		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		tag, command := fields[0], strings.ToUpper(fields[1])
		if command == "UID" && len(fields) > 2 {
			command = "UID " + strings.ToUpper(fields[2])
		}

		var reply string
		switch command {
		case "CAPABILITY":
			reply = "* CAPABILITY IMAP4rev1 MOVE UIDPLUS\r\n"
		case "LOGIN":
			reply = ""
		case "SELECT":
			reply = "* 3 EXISTS\r\n* OK [UIDVALIDITY 1] 1\r\n" +
				"* FLAGS (\\Seen \\Flagged \\Deleted)\r\n* OK [UIDNEXT 4] 4\r\n"
		case "UID MOVE":
			reply = fmt.Sprintf("* OK [COPYUID 1 2 %d] moved\r\n", f.destUID)
		case "LOGOUT":
			_, _ = io.WriteString(conn, "* BYE fake server\r\n"+tag+" OK LOGOUT completed\r\n")
			return
		}
		answer := reply + tag + " OK " + strings.ToLower(command) + " completed\r\n"
		if _, err := io.WriteString(conn, answer); err != nil {
			return
		}
	}
}

// TestClientMoveSendsOneUidMove: a move is one UID MOVE naming the source UID and
// the destination folder, and the UID the server answers with is what the client
// returns, because the next write speaks that number.
func TestClientMoveSendsOneUidMove(t *testing.T) {
	addr, fake := startFakeMoveServer(t)

	client, err := Dial(addr, "writeback@plmail.test", "secret", "INBOX")
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	uid, err := client.Move(2, "Archive")
	if err != nil {
		t.Fatalf("move: %v", err)
	}
	if uid != fake.destUID {
		t.Fatalf("destination uid = %d, want %d", uid, fake.destUID)
	}

	// The tag and the server's own quoting of a mailbox name are not the
	// command: "T4 UID MOVE 2 \"Archive\"" is a UID MOVE of 2 to Archive.
	var moves []string
	for _, line := range fake.sent() {
		plain := strings.ReplaceAll(strings.TrimPrefix(line, line[:strings.Index(line, " ")+1]), `"`, "")
		if strings.HasPrefix(plain, "UID MOVE ") {
			moves = append(moves, plain)
		}
	}
	if len(moves) != 1 {
		t.Fatalf("MOVE commands = %q, want exactly one (all: %q)", moves, fake.sent())
	}
	if want := "UID MOVE 2 Archive"; moves[0] != want {
		t.Fatalf("move command = %q, want %q", moves[0], want)
	}
	for _, line := range fake.sent() {
		if strings.Contains(line, "COPY") && !strings.Contains(line, "MOVE") {
			t.Fatalf("a MOVE-capable server must not also be sent a COPY, got %q", line)
		}
	}
}
