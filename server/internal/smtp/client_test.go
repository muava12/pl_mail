package smtp

import (
	"bufio"
	"context"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"
)

// A minimal submission server: enough of RFC 5321 to prove the client really puts
// a message on a socket, which no mock can show.
func startFakeServer(t *testing.T) (addr string, got *[]string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	received := make([]string, 0, 8)
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		r := bufio.NewReader(conn)
		w := bufio.NewWriter(conn)
		write := func(s string) { _, _ = w.WriteString(s + "\r\n"); _ = w.Flush() }

		write("220 fake ESMTP")
		for {
			line, err := r.ReadString('\n')
			if err != nil {
				return
			}
			cmd := strings.TrimSpace(line)
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				write("250-fake")
				write("250 8BITMIME")
			case strings.HasPrefix(cmd, "MAIL FROM:"):
				received = append(received, cmd)
				write("250 ok")
			case strings.HasPrefix(cmd, "RCPT TO:"):
				received = append(received, cmd)
				write("250 ok")
			case cmd == "DATA":
				write("354 go ahead")
				var body strings.Builder
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if strings.TrimSpace(l) == "." {
						break
					}
					body.WriteString(l)
				}
				received = append(received, body.String())
				write("250 queued")
			case cmd == "QUIT":
				write("221 bye")
				return
			default:
				write("250 ok")
			}
		}
	}()

	return ln.Addr().String(), &received
}

func TestSendPutsTheMessageOnTheWire(t *testing.T) {
	addr, got := startFakeServer(t)
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split: %v", err)
	}
	var portNum int
	if _, err := fmt.Sscanf(port, "%d", &portNum); err != nil {
		t.Fatalf("port: %v", err)
	}

	raw := []byte("From: me@plmail.test\r\nTo: you@example.test\r\nSubject: hello\r\n\r\nbody\r\n")
	err = Client{}.Send(context.Background(), Config{
		Host: host, Port: portNum, From: "me@plmail.test", To: []string{"you@example.test"},
	}, raw)
	if err != nil {
		t.Fatalf("send: %v", err)
	}

	deadline := time.Now().Add(2 * time.Second)
	for len(*got) < 3 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if len(*got) < 3 {
		t.Fatalf("server received %d items, want MAIL FROM, RCPT TO and DATA: %v", len(*got), *got)
	}
	if !strings.Contains((*got)[0], "me@plmail.test") {
		t.Fatalf("MAIL FROM wrong: %q", (*got)[0])
	}
	if !strings.Contains((*got)[1], "you@example.test") {
		t.Fatalf("RCPT TO wrong: %q", (*got)[1])
	}
	if !strings.Contains((*got)[2], "Subject: hello") {
		t.Fatalf("message body not transmitted: %q", (*got)[2])
	}
}

func TestSendWithoutHostFails(t *testing.T) {
	if err := (Client{}).Send(context.Background(), Config{}, []byte("x")); err == nil {
		t.Fatal("want an error when the account has no submission server")
	}
}
