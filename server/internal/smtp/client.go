// Package smtp sends one already-composed message to a submission server.
//
// It does one thing on purpose: the queue decides what to send and what to record;
// this file only speaks SMTP. That split is what makes the queue testable without
// a mail provider and the transport testable without a database.
package smtp

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/smtp"
	"strings"
	"syscall"
	"time"
)

// Config is one account's submission server.
type Config struct {
	Host       string
	Port       int
	Username   string
	Password   string
	Encryption string // "ssl", "starttls" or "" for a local relay
	From       string
	To         []string
}

// Sender hands one raw RFC 5322 message to a server.
type Sender interface {
	Send(ctx context.Context, cfg Config, raw []byte) error
}

// Code is a short, stable reason a send did not happen. The frozen schema stores
// message.send_failure as varchar(20), so a provider's own sentence arrives cut
// in half and diagnoses nothing (#49). These are the stages an operator can act
// on: a credential to fix, a host or port to correct, nothing listening, a
// handshake that will not agree, or a server that took the connection and then
// refused the mail.
type Code string

const (
	CodeAuth    Code = "auth"
	CodeConnect Code = "connect"
	CodeRefused Code = "refused"
	CodeTLS     Code = "tls"
	CodeSend    Code = "send"
)

// Maximum is the width of send_failure. A code longer than this is a code that
// was never checked, so a test reads it back from the column and compares.
const Maximum = 20

// Failure is a send error that carries its own code. The cause is kept whole for
// the log; only the code goes to the database.
type Failure struct {
	Code Code
	Err  error
}

func (f *Failure) Error() string { return f.Err.Error() }

func (f *Failure) Unwrap() error { return f.Err }

// CodeOf reports the code for err. An unclassified error answers CodeSend: the
// caller already reached the transport and it answered badly, and a guess at a
// finer stage would be worse than the honest one.
func CodeOf(err error) Code {
	var f *Failure
	if errors.As(err, &f) {
		return f.Code
	}
	return CodeSend
}

// dialFailure names the two ways a socket can fail to open, because they need
// different answers: nothing listening means the host or port is wrong, and
// anything else means the network or the name is.
func dialFailure(err error) *Failure {
	if errors.Is(err, syscall.ECONNREFUSED) {
		return &Failure{Code: CodeRefused, Err: err}
	}
	return &Failure{Code: CodeConnect, Err: err}
}

// Client is the real transport.
type Client struct{}

// Connect opens the socket and negotiates TLS. It is shared by Send and Verify so
// the Test connection button dials, upgrades and authenticates exactly what the
// queue will, instead of a second implementation that agrees until one changes.
func connect(ctx context.Context, cfg Config) (*smtp.Client, error) {
	if cfg.Host == "" || cfg.Port == 0 {
		return nil, &Failure{Code: CodeConnect, Err: errors.New("smtp: no host or port for the account")}
	}
	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port))

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if strings.EqualFold(cfg.Encryption, "ssl") {
		// The socket and the handshake are told apart here on purpose: a refused
		// port answers refused, and only a handshake that fails answers tls.
		var raw net.Conn
		if raw, err = dialer.DialContext(ctx, "tcp", addr); err != nil {
			return nil, dialFailure(err)
		}
		tlsConn := tls.Client(raw, &tls.Config{ServerName: cfg.Host})
		if err := tlsConn.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return nil, &Failure{Code: CodeTLS, Err: err}
		}
		conn = tlsConn
	} else {
		if conn, err = dialer.DialContext(ctx, "tcp", addr); err != nil {
			return nil, dialFailure(err)
		}
	}

	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return nil, &Failure{Code: CodeConnect, Err: err}
	}

	if strings.EqualFold(cfg.Encryption, "starttls") {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			_ = c.Close()
			return nil, &Failure{Code: CodeTLS, Err: errors.New("smtp: server does not offer STARTTLS")}
		}
		if err := c.StartTLS(&tls.Config{ServerName: cfg.Host}); err != nil {
			_ = c.Close()
			return nil, &Failure{Code: CodeTLS, Err: err}
		}
	}
	return c, nil
}

// authenticate is the login half, shared for the same reason: a Test connection
// button that proved a different credential than the queue uses would be worse
// than none.
func authenticate(c *smtp.Client, cfg Config) error {
	if cfg.Username == "" {
		return nil
	}
	if ok, _ := c.Extension("AUTH"); !ok {
		return nil
	}
	if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
		return &Failure{Code: CodeAuth, Err: err}
	}
	return nil
}

// Verify proves the credential and sends nothing: one dial, the same TLS
// negotiation Send makes, one AUTH and one NOOP. A server that offers no AUTH is
// a failure here when a username was typed, because the question this answers is
// whether that login works.
func (Client) Verify(ctx context.Context, cfg Config) error {
	c, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	if cfg.Username != "" {
		if ok, _ := c.Extension("AUTH"); !ok {
			return &Failure{Code: CodeAuth, Err: errors.New("smtp: server does not offer AUTH")}
		}
	}
	if err := authenticate(c, cfg); err != nil {
		return err
	}
	if err := c.Noop(); err != nil {
		return &Failure{Code: CodeSend, Err: err}
	}
	// A failing QUIT is not a failed login.
	_ = c.Quit()
	return nil
}

// Send dials, authenticates when a username is set, and hands over the message.
// STARTTLS is required when Encryption says so: a plaintext credential on a
// submission port is worse than a failed send.
func (Client) Send(ctx context.Context, cfg Config, raw []byte) error {
	c, err := connect(ctx, cfg)
	if err != nil {
		return err
	}
	defer func() { _ = c.Close() }()

	if err := authenticate(c, cfg); err != nil {
		return err
	}

	if err := c.Mail(cfg.From); err != nil {
		return &Failure{Code: CodeSend, Err: err}
	}
	for _, rcpt := range cfg.To {
		if err := c.Rcpt(rcpt); err != nil {
			return &Failure{Code: CodeSend, Err: fmt.Errorf("%s: %w", rcpt, err)}
		}
	}
	w, err := c.Data()
	if err != nil {
		return &Failure{Code: CodeSend, Err: err}
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return &Failure{Code: CodeSend, Err: err}
	}
	// Close returns the server's answer to the message itself. Once it is nil the
	// message is on the server.
	if err := w.Close(); err != nil {
		return &Failure{Code: CodeSend, Err: err}
	}

	// So a failing QUIT is not a failed send. It was, and the queue would retry
	// it, which delivers the message twice.
	_ = c.Quit()
	return nil
}
