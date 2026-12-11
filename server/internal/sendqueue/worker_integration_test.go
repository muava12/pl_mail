//go:build integration

package sendqueue

import (
	"context"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
)

func testDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
}

// fakeSender records what the worker tried to send, and can be told to fail.
type fakeSender struct {
	mu      sync.Mutex
	sent    []string
	failAll bool
}

func (f *fakeSender) Send(_ context.Context, cfg smtp.Config, raw []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAll {
		return fmt.Errorf("transport refused")
	}
	f.sent = append(f.sent, cfg.From+"->"+string(raw))
	return nil
}

func fixture(t *testing.T, s *store.Store) (mailboxID, accountID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("sendqueue-%d@plmail.test", time.Now().UnixNano())

	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Q', 'T', now(), now()) RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	t.Cleanup(func() { _, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id=$1`, userID) })

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol, smtp_host, smtp_port, smtp_username)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}', 'imap', 'smtp.example.test', 587, $1)
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("account: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', true, true, now(), now(), $1) RETURNING id`, accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("mailbox: %v", err)
	}
	return mailboxID, accountID
}

func TestWorkerSendsPendingAndNeverResends(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)

	// Two messages: one queued for sending, one queued then cancelled.
	queued, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject: "Ready to go", To: []string{"you@example.test"}, Text: "hello",
		Date: time.Now(),
	})
	if err != nil {
		t.Fatalf("save queued: %v", err)
	}
	cancelled, err := s.SaveMessage(ctx, mailbox, accountID, 2, mailparse.Parsed{
		Subject: "Never mind", To: []string{"you@example.test"}, Text: "gone",
		Date: time.Now(),
	})
	if err != nil {
		t.Fatalf("save cancelled: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, queued, 0); err != nil {
		t.Fatalf("mark queued: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, cancelled, 0); err != nil {
		t.Fatalf("mark cancelled: %v", err)
	}
	if err := s.CancelSubmission(ctx, accountID, cancelled); err != nil {
		t.Fatalf("cancel: %v", err)
	}

	sender := &fakeSender{}
	w := &Worker{Store: s, Sender: sender}
	first, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if first.Sent != 1 {
		t.Fatalf("first pass sent %d, want 1 (the cancelled one must not go)", first.Sent)
	}
	if len(sender.sent) != 1 {
		t.Fatalf("transport saw %d messages, want 1", len(sender.sent))
	}

	second, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("second run: %v", err)
	}
	if second.Sent != 0 {
		t.Fatalf("second pass sent %d, want 0 (accepted rows must not resend)", second.Sent)
	}
}

func TestWorkerLeavesFailedPending(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)
	id, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject: "Will fail", To: []string{"you@example.test"}, Text: "x", Date: time.Now(),
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
		t.Fatalf("mark: %v", err)
	}

	w := &Worker{Store: s, Sender: &fakeSender{failAll: true}}
	res, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Failed != 1 {
		t.Fatalf("failed = %d, want 1", res.Failed)
	}

	// Still pending: the next pass, with a working transport, sends it.
	w.Sender = &fakeSender{}
	res, err = w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if res.Sent != 1 {
		t.Fatalf("retry sent %d, want 1", res.Sent)
	}
}

func TestWorkerOpensAnEncryptedCredential(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)
	// The reference stores enc:v1:... ; this row gets a value the stub can open.
	if _, err := s.DB().Exec(ctx,
		`UPDATE account SET smtp_password = 'enc:v1:stub' WHERE id = $1`, accountID); err != nil {
		t.Fatalf("set password: %v", err)
	}
	id, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject: "Encrypted credential", To: []string{"you@example.test"}, Text: "x", Date: time.Now(),
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
		t.Fatalf("mark: %v", err)
	}

	seen := ""
	w := &Worker{
		Store:  s,
		Sender: &captureSender{onSend: func(pw string) { seen = pw }},
		Decrypt: func(v string) (string, error) {
			if v != "enc:v1:stub" {
				t.Fatalf("worker asked to open %q", v)
			}
			return "opened-password", nil
		},
	}
	res, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Sent != 1 {
		t.Fatalf("sent = %d, want 1", res.Sent)
	}
	if seen != "opened-password" {
		t.Fatalf("transport saw password %q, want the opened one", seen)
	}
}

type captureSender struct{ onSend func(password string) }

func (c *captureSender) Send(_ context.Context, cfg smtp.Config, _ []byte) error {
	c.onSend(cfg.Password)
	return nil
}
