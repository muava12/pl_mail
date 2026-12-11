// Package smtp sends one already-composed message to a submission server.
//
// It does one thing on purpose: the queue decides what to send and what to record;
// this file only speaks SMTP. That split is what makes the queue testable without
// a mail provider and the transport testable without a database.
package smtp

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/smtp"
	"strings"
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

// Client is the real transport.
type Client struct{}

// Send dials, authenticates when a username is set, and hands over the message.
// STARTTLS is required when Encryption says so: a plaintext credential on a
// submission port is worse than a failed send.
func (Client) Send(ctx context.Context, cfg Config, raw []byte) error {
	if cfg.Host == "" || cfg.Port == 0 {
		return fmt.Errorf("smtp: no host or port for the account")
	}
	addr := net.JoinHostPort(cfg.Host, fmt.Sprintf("%d", cfg.Port))

	dialer := &net.Dialer{Timeout: 15 * time.Second}
	var conn net.Conn
	var err error
	if strings.EqualFold(cfg.Encryption, "ssl") {
		conn, err = tls.DialWithDialer(dialer, "tcp", addr, &tls.Config{ServerName: cfg.Host})
	} else {
		conn, err = dialer.DialContext(ctx, "tcp", addr)
	}
	if err != nil {
		return fmt.Errorf("smtp dial %s: %w", addr, err)
	}

	c, err := smtp.NewClient(conn, cfg.Host)
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("smtp handshake: %w", err)
	}
	defer func() { _ = c.Close() }()

	if strings.EqualFold(cfg.Encryption, "starttls") {
		if ok, _ := c.Extension("STARTTLS"); !ok {
			return fmt.Errorf("smtp: server does not offer STARTTLS")
		}
		if err := c.StartTLS(&tls.Config{ServerName: cfg.Host}); err != nil {
			return fmt.Errorf("smtp starttls: %w", err)
		}
	}

	if cfg.Username != "" {
		if ok, _ := c.Extension("AUTH"); ok {
			if err := c.Auth(smtp.PlainAuth("", cfg.Username, cfg.Password, cfg.Host)); err != nil {
				return fmt.Errorf("smtp auth: %w", err)
			}
		}
	}

	if err := c.Mail(cfg.From); err != nil {
		return fmt.Errorf("smtp mail from: %w", err)
	}
	for _, rcpt := range cfg.To {
		if err := c.Rcpt(rcpt); err != nil {
			return fmt.Errorf("smtp rcpt %s: %w", rcpt, err)
		}
	}
	w, err := c.Data()
	if err != nil {
		return fmt.Errorf("smtp data: %w", err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return fmt.Errorf("smtp write: %w", err)
	}
	if err := w.Close(); err != nil {
		return fmt.Errorf("smtp close data: %w", err)
	}
	return c.Quit()
}
