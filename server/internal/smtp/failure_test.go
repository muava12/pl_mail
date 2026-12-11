package smtp

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"testing"
)

// The stored reason is a code, so a test has to show that every code a send can
// produce fits the frozen column. A code that grew past it would arrive cut in
// half, which is the bug #49 is about.
func TestEveryCodeFitsTheFrozenColumn(t *testing.T) {
	for _, code := range []Code{CodeAuth, CodeConnect, CodeRefused, CodeTLS, CodeSend} {
		if len(code) > Maximum {
			t.Fatalf("code %q is %d bytes, column is %d", code, len(code), Maximum)
		}
		if string(code) == "" {
			t.Fatal("a code must never be empty: an empty send_failure reads as no failure")
		}
	}
}

func TestCodeOfKeepsTheCauseOutOfTheColumn(t *testing.T) {
	cause := errors.New("smtp auth: unencrypted connection is not allowed for this account")
	cases := []struct {
		name string
		err  error
		want Code
	}{
		{"wrapped", fmt.Errorf("queue: %w", &Failure{Code: CodeAuth, Err: cause}), CodeAuth},
		{"direct", &Failure{Code: CodeTLS, Err: cause}, CodeTLS},
		{"unknown", cause, CodeSend},
	}
	for _, tc := range cases {
		if got := CodeOf(tc.err); got != tc.want {
			t.Fatalf("%s: code = %q, want %q", tc.name, got, tc.want)
		}
	}
	if len(CodeOf(cause)) > Maximum {
		t.Fatalf("a stored code must fit %d bytes, got %q", Maximum, CodeOf(cause))
	}
}

// port returns the number of a listening address, so a test can close it and
// then dial a port nothing answers on.
func port(t *testing.T, addr string) (string, int) {
	t.Helper()
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %q: %v", addr, err)
	}
	var n int
	if _, err := fmt.Sscanf(portStr, "%d", &n); err != nil {
		t.Fatalf("port %q: %v", portStr, err)
	}
	return host, n
}

func TestClosedPortReportsRefused(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	host, n := port(t, ln.Addr().String())
	_ = ln.Close()

	err = Client{}.Send(context.Background(), Config{Host: host, Port: n, From: "a@plmail.test", To: []string{"b@plmail.test"}}, []byte("x"))
	if got := CodeOf(err); got != CodeRefused {
		t.Fatalf("code = %q, want %q (err: %v)", got, CodeRefused, err)
	}
}

func TestUnknownHostReportsConnect(t *testing.T) {
	// .invalid is reserved by RFC 2606 and never resolves, so this fails before a
	// socket exists and must not be reported as a refused port.
	err := Client{}.Send(context.Background(), Config{Host: "no-such-host.plmail.invalid", Port: 587, From: "a@plmail.test"}, []byte("x"))
	if got := CodeOf(err); got != CodeConnect {
		t.Fatalf("code = %q, want %q (err: %v)", got, CodeConnect, err)
	}
}

// startAuthServer greets, offers AUTH, and rejects the credential: the client has
// to reach the auth step to fail there.
func startAuthServer(t *testing.T) (host string, n int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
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
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				write("250-fake")
				write("250-AUTH PLAIN")
				write("250 8BITMIME")
			case strings.HasPrefix(cmd, "AUTH"):
				write("535 5.7.8 credentials rejected")
			default:
				write("250 ok")
			}
		}
	}()
	host, n = port(t, ln.Addr().String())
	return host, n
}

func TestRejectedCredentialReportsAuth(t *testing.T) {
	host, n := startAuthServer(t)
	err := Client{}.Send(context.Background(), Config{
		Host: host, Port: n, Username: "me", Password: "wrong", From: "me@plmail.test",
	}, []byte("From: me@plmail.test\r\n\r\nbody\r\n"))
	if got := CodeOf(err); got != CodeAuth {
		t.Fatalf("code = %q, want %q (err: %v)", got, CodeAuth, err)
	}
}

func TestServerWithoutStartTLSReportsTLS(t *testing.T) {
	// The plain fake server does not advertise STARTTLS, and a plaintext
	// credential is worse than a failed send.
	addr, _ := startFakeServer(t)
	host, n := port(t, addr)
	err := Client{}.Send(context.Background(), Config{
		Host: host, Port: n, Encryption: "starttls", From: "me@plmail.test",
	}, []byte("x"))
	if got := CodeOf(err); got != CodeTLS {
		t.Fatalf("code = %q, want %q (err: %v)", got, CodeTLS, err)
	}
}

// startHangUpServer accepts the message and then drops the connection on QUIT.
// A server that says nothing more must not turn a delivered message into a retry.
func startHangUpServer(t *testing.T) (host string, n int) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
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
			cmd := strings.ToUpper(strings.TrimSpace(line))
			switch {
			case strings.HasPrefix(cmd, "EHLO"), strings.HasPrefix(cmd, "HELO"):
				write("250 fake")
			case cmd == "DATA":
				write("354 go ahead")
				for {
					l, err := r.ReadString('\n')
					if err != nil {
						return
					}
					if strings.TrimSpace(l) == "." {
						break
					}
				}
				write("250 queued")
			case cmd == "QUIT":
				// Hang up without the 221 the client waits for.
				return
			default:
				write("250 ok")
			}
		}
	}()
	host, n = port(t, ln.Addr().String())
	return host, n
}

func TestFailingQuitDoesNotUnsend(t *testing.T) {
	host, n := startHangUpServer(t)
	err := Client{}.Send(context.Background(), Config{
		Host: host, Port: n, From: "me@plmail.test", To: []string{"you@example.test"},
	}, []byte("From: me@plmail.test\r\nSubject: once\r\n\r\nbody\r\n"))
	if err != nil {
		t.Fatalf("the server took the message, so the send succeeded; got %v (code %q)", err, CodeOf(err))
	}
}
