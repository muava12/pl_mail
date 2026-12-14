//go:build integration

package sendqueue

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// fakeSender records what the worker tried to send, and can be told to fail.

type fakeSender struct {
	mu       sync.Mutex
	sent     []string
	failWith error
}

func (f *fakeSender) Send(_ context.Context, cfg smtp.Config, raw []byte) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWith != nil {
		return f.failWith
	}
	f.sent = append(f.sent, cfg.From+"->"+string(raw))
	return nil
}

// queueRow is the four columns the queue and the draft warning read.
type queueRow struct {
	Pending  bool    // submission_send_at is still set: the worker will try again
	Accepted bool    // the transport took it
	Failure  *string // the stored code, nil when nothing failed
	FailedAt *string
}

func readRow(t *testing.T, s *store.Store, id int32) queueRow {
	t.Helper()
	var r queueRow
	if err := s.DB().QueryRow(context.Background(), `
		SELECT submission_send_at IS NOT NULL, provider_accepted_at IS NOT NULL,
		       send_failure, send_failed_at::text
		FROM message WHERE id = $1`, id).Scan(&r.Pending, &r.Accepted, &r.Failure, &r.FailedAt); err != nil {
		t.Fatalf("read row %d: %v", id, err)
	}
	return r
}

// countMessages is how the test sees a second row: a queue that inserted one per
// attempt would deliver the message twice.
func countMessages(t *testing.T, s *store.Store, accountID int32) int {
	t.Helper()
	var n int
	if err := s.DB().QueryRow(context.Background(),
		`SELECT count(*) FROM message WHERE account_id = $1`, accountID).Scan(&n); err != nil {
		t.Fatalf("count messages: %v", err)
	}
	return n
}

// clearQueue empties the pending queue before a fixture builds its own rows.
//
// The worker reads every pending row in the database, not one account's, so a
// test that asserts on "sent", "failed" or on the password the transport was
// handed sees whatever an earlier run left behind. Clearing the fixture namespace
// at the start is what makes those counts a statement about this test, and the
// LIKE keeps a run pointed at a real database from emptying its queue.
func clearQueue(t *testing.T, s *store.Store) {
	t.Helper()
	tag, err := s.DB().Exec(context.Background(), `
		UPDATE message SET submission_send_at = NULL
		WHERE submission_send_at IS NOT NULL
		  AND account_id IN (SELECT id FROM account WHERE email LIKE 'sendqueue-%@plmail.test')`)
	if err != nil {
		t.Fatalf("clear queue: %v", err)
	}
	t.Logf("cleared %d pending submissions left by an earlier run", tag.RowsAffected())
}

func fixture(t *testing.T, s *store.Store) (mailboxID, accountID int32) {
	t.Helper()
	clearQueue(t, s)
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
	s, err := store.Open(ctx, testdb.DSN(t))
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
	s, err := store.Open(ctx, testdb.DSN(t))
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

	// A rejection the transport can name. The cause is longer than the column, so
	// a worker that stored the message would store a fragment of it (#49).
	cause := errors.New("smtp auth: unencrypted connection is not allowed for this account")
	broken := &fakeSender{failWith: &smtp.Failure{Code: smtp.CodeAuth, Err: cause}}
	w := &Worker{Store: s, Sender: broken}
	res, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Failed != 1 {
		t.Fatalf("failed = %d, want 1", res.Failed)
	}
	if len(broken.sent) != 0 {
		t.Fatalf("a failing transport recorded %d sends, want 0", len(broken.sent))
	}

	failed := readRow(t, s, id)
	if !failed.Pending {
		t.Fatal("a failed send must stay pending: submission_send_at was cleared")
	}
	if failed.Accepted {
		t.Fatal("a failed send must not be marked accepted")
	}
	if failed.Failure == nil {
		t.Fatal("send_failure is unset, so an operator cannot see why it is stuck")
	}
	if *failed.Failure != "auth" {
		t.Fatalf("send_failure = %q, want the code %q, not the cause", *failed.Failure, "auth")
	}
	if failed.FailedAt == nil {
		t.Fatal("send_failed_at is unset")
	}
	if n := countMessages(t, s, accountID); n != 1 {
		t.Fatalf("account holds %d messages after one failed send, want 1", n)
	}

	// Next pass with a working transport: it goes, and the failure goes with it.
	working := &fakeSender{}
	w.Sender = working
	res, err = w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("retry: %v", err)
	}
	if res.Sent != 1 {
		t.Fatalf("retry sent %d, want 1", res.Sent)
	}
	if len(working.sent) != 1 {
		t.Fatalf("transport saw %d messages, want 1", len(working.sent))
	}

	sent := readRow(t, s, id)
	if sent.Pending {
		t.Fatal("an accepted send must leave the queue, but submission_send_at is still set")
	}
	if !sent.Accepted {
		t.Fatal("provider_accepted_at is unset after a successful send")
	}
	if sent.Failure != nil {
		t.Fatalf("send_failure = %q, want nil: the send that stored it succeeded", *sent.Failure)
	}
	if sent.FailedAt != nil {
		t.Fatalf("send_failed_at = %q, want nil beside provider_accepted_at", *sent.FailedAt)
	}
	if n := countMessages(t, s, accountID); n != 1 {
		t.Fatalf("account holds %d messages, want 1: a retry must not insert a row", n)
	}

	// And a third pass delivers nothing again.
	res, err = w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("third run: %v", err)
	}
	if res.Sent != 0 || res.Failed != 0 {
		t.Fatalf("third pass sent=%d failed=%d, want 0 and 0", res.Sent, res.Failed)
	}
	if len(working.sent) != 1 {
		t.Fatalf("transport saw %d messages after a third pass, want 1: the message went twice", len(working.sent))
	}
}

// A credential the server cannot open is a stage, not a sentence: the stored word
// has to point an operator at APP_ENCRYPTION_KEY.
func TestWorkerRecordsACredentialItCannotOpen(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)
	if _, err := s.DB().Exec(ctx,
		`UPDATE account SET smtp_password = 'enc:v1:sealed' WHERE id = $1`, accountID); err != nil {
		t.Fatalf("set password: %v", err)
	}
	// This test leaves a submission pending on purpose, and the worker reads every
	// pending row in the database: a leftover here would hand its sealed password
	// to the next test's worker. The fixture deletes the user, not the message.
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM message WHERE account_id = $1`, accountID)
	})
	id, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject: "Sealed", To: []string{"you@example.test"}, Text: "x", Date: time.Now(),
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
		t.Fatalf("mark: %v", err)
	}

	sender := &fakeSender{}
	w := &Worker{Store: s, Sender: sender, Decrypt: func(string) (string, error) {
		return "", errors.New("cipher: message authentication failed for this key")
	}}
	res, err := w.RunOnce(ctx)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if res.Failed != 1 {
		t.Fatalf("failed = %d, want 1", res.Failed)
	}
	if len(sender.sent) != 0 {
		t.Fatal("a credential that will not open must not reach the transport")
	}

	row := readRow(t, s, id)
	if !row.Pending {
		t.Fatal("the submission must stay pending for the next pass")
	}
	if row.Failure == nil || *row.Failure != reasonCredential {
		t.Fatalf("send_failure = %v, want %q", row.Failure, reasonCredential)
	}
}

func TestWorkerOpensAnEncryptedCredential(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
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

// A reply stored with the chain it answers goes out carrying it: the columns the
// composer writes on the draft reach In-Reply-To and References, so another mail
// client files the reply in the conversation instead of a new one (#91).
func TestWorkerSendsTheChainTheDraftStores(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	mailbox, accountID := fixture(t, s)
	id, err := s.SaveMessage(ctx, mailbox, accountID, 1, mailparse.Parsed{
		Subject:    "Re: Quarterly numbers",
		To:         []string{"priya@example.test"},
		Text:       "Thanks.\n\nOn Wed, Mar 4, 2026 at 3:07 pm, Priya wrote:\n> numbers",
		Date:       time.Now(),
		InReplyTo:  []string{"parent@example.test"},
		References: []string{"root@example.test", "parent@example.test"},
	})
	if err != nil {
		t.Fatalf("save: %v", err)
	}
	if err := s.MarkSubmission(ctx, accountID, id, 0); err != nil {
		t.Fatalf("mark: %v", err)
	}

	pending, err := s.PendingSubmissions(ctx, 10)
	if err != nil {
		t.Fatalf("pending: %v", err)
	}
	// The queue is the whole database, so the row is found by id: another test's
	// pending send is not this test's business.
	mine, found := store.PendingSubmission{}, false
	for _, p := range pending {
		if p.MessageID == id {
			mine, found = p, true
		}
	}
	if !found {
		t.Fatalf("message %d is not pending", id)
	}
	if got := strings.Join(mine.InReplyTo, " "); got != "parent@example.test" {
		t.Errorf("stored InReplyTo = %q, want parent@example.test", got)
	}
	if got := strings.Join(mine.References, " "); got != "root@example.test parent@example.test" {
		t.Errorf("stored References = %q, want root@example.test parent@example.test", got)
	}

	sender := &fakeSender{}
	if _, err := (&Worker{Store: s, Sender: sender}).RunOnce(ctx); err != nil {
		t.Fatalf("run: %v", err)
	}
	sent := ""
	for _, raw := range sender.sent {
		if strings.Contains(raw, "Subject: Re: Quarterly numbers") {
			sent = raw
		}
	}
	if sent == "" {
		t.Fatalf("the reply reached the transport in none of %d messages", len(sender.sent))
	}
	parsed, err := mailparse.Parse([]byte(sent[strings.Index(sent, "From:"):]))
	if err != nil {
		t.Fatalf("parse sent message: %v", err)
	}
	if got := strings.Join(parsed.InReplyTo, " "); got != "parent@example.test" {
		t.Errorf("sent In-Reply-To = %q, want parent@example.test", got)
	}
	if got := strings.Join(parsed.References, " "); got != "root@example.test parent@example.test" {
		t.Errorf("sent References = %q, want root@example.test parent@example.test", got)
	}
}

// Main states once per package whether this run has a database, instead of every
// test in it failing with a dial error (#178).
func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
