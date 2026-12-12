package smtp

import (
	"bufio"
	"context"
	"encoding/base64"
	"net"
	"strings"
	"testing"
	"time"
)

// startPasswordServer is a submission server that really checks a password: EHLO
// advertises AUTH PLAIN, the right credential answers 235, and anything else
// answers the 535 a provider sends. A Test connection button has to be proven
// against that, not against a mock (#93).
func startPasswordServer(t *testing.T, username, password string) (addr string, offered *bool) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	advertised := true

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go func(conn net.Conn) {
				defer conn.Close()
				_ = conn.SetDeadline(time.Now().Add(10 * time.Second))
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
					upper := strings.ToUpper(cmd)
					switch {
					case strings.HasPrefix(upper, "EHLO"), strings.HasPrefix(upper, "HELO"):
						write("250-fake")
						if advertised {
							write("250-AUTH PLAIN LOGIN")
						}
						write("250 8BITMIME")
					case strings.HasPrefix(upper, "AUTH PLAIN"):
						fields := strings.Fields(cmd)
						if len(fields) < 3 {
							write("501 5.5.4 no credential")
							continue
						}
						raw, err := base64.StdEncoding.DecodeString(fields[2])
						if err != nil {
							write("501 5.5.2 bad base64")
							continue
						}
						parts := strings.Split(string(raw), "\x00")
						user, pass := parts[1], parts[2]
						if user == username && pass == password {
							write("235 2.7.0 Authentication successful")
							continue
						}
						write("535 5.7.8 Authentication credentials invalid")
					case upper == "NOOP":
						write("250 2.0.0 ok")
					case upper == "QUIT":
						write("221 2.0.0 bye")
						return
					default:
						write("250 2.0.0 ok")
					}
				}
			}(conn)
		}
	}()
	return ln.Addr().String(), &advertised
}

func TestVerifyProvesTheLogin(t *testing.T) {
	addr, _ := startPasswordServer(t, "owner@example.test", "s3cret")
	host, n := port(t, addr)

	if err := (Client{}).Verify(context.Background(), Config{
		Host: host, Port: n, Username: "owner@example.test", Password: "s3cret",
	}); err != nil {
		t.Fatalf("verify: %v, want the login to succeed", err)
	}
}

// A refused password keeps the server's code and text, which is what the screen
// prints. A made-up sentence here would be a lie about somebody's mail server.
func TestVerifyReportsTheServersRefusal(t *testing.T) {
	addr, _ := startPasswordServer(t, "owner@example.test", "s3cret")
	host, n := port(t, addr)

	err := (Client{}).Verify(context.Background(), Config{
		Host: host, Port: n, Username: "owner@example.test", Password: "wrong",
	})
	if err == nil {
		t.Fatal("a wrong password was accepted")
	}
	if !strings.Contains(err.Error(), "535") {
		t.Fatalf("error = %q, want the server's own 535 text", err)
	}
	if code := CodeOf(err); code != CodeAuth {
		t.Fatalf("code = %q, want %q: a refused password is an auth failure", code, CodeAuth)
	}
}

// A server with no AUTH cannot prove a login, and saying so is the honest answer
// when a username was typed.
func TestVerifyRefusesAServerWithNoAuth(t *testing.T) {
	addr, advertised := startPasswordServer(t, "owner@example.test", "s3cret")
	*advertised = false
	host, n := port(t, addr)

	err := (Client{}).Verify(context.Background(), Config{
		Host: host, Port: n, Username: "owner@example.test", Password: "s3cret",
	})
	if err == nil {
		t.Fatal("a server with no AUTH answered a login")
	}
	if !strings.Contains(err.Error(), "does not offer AUTH") {
		t.Fatalf("error = %q, want it to name the missing extension", err)
	}
}

func TestVerifyReportsARefusedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()
	host, n := port(t, addr)

	err = (Client{}).Verify(context.Background(), Config{Host: host, Port: n, Username: "u", Password: "p"})
	if err == nil {
		t.Fatal("a closed port answered a login")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %q, want the transport saying the port is closed", err)
	}
	if code := CodeOf(err); code != CodeRefused {
		t.Fatalf("code = %q, want %q", code, CodeRefused)
	}
}
