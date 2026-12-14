package imap

import (
	"bufio"
	"net"
	"strings"
	"testing"
	"time"
)

// fakeServer is enough of an IMAP server to answer one LOGIN: the connection
// test's whole question. A real socket is used because a stub cannot show that a
// wrong host, a closed port and a refused password arrive as three different
// sentences on a person's screen (#93).
func fakeServer(t *testing.T, password string) (addr string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	t.Cleanup(func() { _ = ln.Close() })

	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			go serveIMAP(conn, password)
		}
	}()
	return ln.Addr().String()
}

func serveIMAP(conn net.Conn, password string) {
	defer conn.Close()
	_ = conn.SetDeadline(deadline())
	r := bufio.NewReader(conn)
	w := bufio.NewWriter(conn)
	write := func(s string) { _, _ = w.WriteString(s + "\r\n"); _ = w.Flush() }

	write("* OK fake IMAP ready")
	for {
		line, err := r.ReadString('\n')
		if err != nil {
			return
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		tag, command := fields[0], strings.ToUpper(fields[1])
		switch {
		case command == "CAPABILITY":
			write("* CAPABILITY IMAP4rev1")
			write(tag + " OK done")
		case command == "LOGIN":
			// The password sits in the last quoted argument.
			if strings.Contains(line, `"`+password+`"`) {
				write(tag + " OK LOGIN completed")
				continue
			}
			write(tag + " NO [AUTHENTICATIONFAILED] invalid credentials")
		case command == "LOGOUT":
			write("* BYE logging out")
			write(tag + " OK LOGOUT completed")
		default:
			write(tag + " BAD not in this fake")
		}
	}
}

func TestVerifyProvesTheLogin(t *testing.T) {
	addr := fakeServer(t, "s3cret")
	if err := Verify(addr, "owner@example.test", "s3cret", EncryptionNone); err != nil {
		t.Fatalf("verify: %v, want the login to succeed", err)
	}
}

// A refused password must arrive with the server's own sentence, because that is
// what the settings screen prints.
func TestVerifyReportsTheServersRefusal(t *testing.T) {
	addr := fakeServer(t, "s3cret")
	err := Verify(addr, "owner@example.test", "wrong", EncryptionNone)
	if err == nil {
		t.Fatal("a wrong password was accepted")
	}
	if !strings.Contains(err.Error(), "AUTHENTICATIONFAILED") {
		t.Fatalf("error = %q, want the server's own status text", err)
	}
}

// A port nothing answers on is the other half of the same screen: "connection
// refused" points at the port, and "invalid credentials" points at the password.
func TestVerifyReportsARefusedPort(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	addr := ln.Addr().String()
	_ = ln.Close()

	err = Verify(addr, "owner@example.test", "s3cret", EncryptionNone)
	if err == nil {
		t.Fatal("a closed port answered a login")
	}
	if !strings.Contains(err.Error(), "connection refused") {
		t.Fatalf("error = %q, want the transport saying the port is closed", err)
	}
	if !strings.Contains(err.Error(), addr) {
		t.Fatalf("error = %q, want it to name %s", err, addr)
	}
}

// An address that does not resolve never reaches a socket, and the sentence has
// to say so rather than blame the password.
func TestVerifyReportsAnUnknownHost(t *testing.T) {
	err := Verify(net.JoinHostPort("mail example.test", "993"), "owner@example.test", "s3cret", EncryptionNone)
	if err == nil {
		t.Fatal("an invalid host name answered a login")
	}
	if !strings.Contains(err.Error(), "mail example.test") {
		t.Fatalf("error = %q, want it to name the host that was typed", err)
	}
}

// deadline is the same bound the settings screen waits: a fake that hangs would
// hang the suite instead of failing it.
func deadline() time.Time { return time.Now().Add(10 * time.Second) }

// The stored column is read as the transport it names, and a row written before
// the screen asked for one is dialled the way it always was: implicit TLS.
func TestEncryptionOfReadsTheStoredMode(t *testing.T) {
	for _, call := range []struct {
		stored string
		want   Encryption
	}{
		{"ssl", EncryptionTLS},
		{"SSL", EncryptionTLS},
		{"", EncryptionTLS},
		{"nonsense", EncryptionTLS},
		{"starttls", EncryptionStartTLS},
		{" STARTTLS ", EncryptionStartTLS},
		{"none", EncryptionNone},
		{"plain", EncryptionNone},
	} {
		if got := EncryptionOf(call.stored); got != call.want {
			t.Fatalf("EncryptionOf(%q) = %v, want %v", call.stored, got, call.want)
		}
	}
}
