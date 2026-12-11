// Package sendqueue turns recorded send requests into transmitted mail.
//
// The split is deliberate: EmailSubmission/set records intent, this worker acts on
// it, and internal/smtp only speaks SMTP. Each side is testable on its own.
package sendqueue

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Worker drains pending submissions once per RunOnce.
type Worker struct {
	Store  *store.Store
	Sender smtp.Sender
	Limit  int

	// Decrypt opens an account's stored credential. Nil means the reference's
	// enc:v1 format via APP_ENCRYPTION_KEY; a test can pass its own.
	Decrypt func(string) (string, error)
}

// Result is what one pass did, so a caller can log or assert it.
type Result struct {
	Sent    int
	Failed  int
	Skipped int
}

// RunOnce sends every pending submission it finds. A failure marks the row and
// leaves it pending: the next pass retries it, which is the behaviour an operator
// wants from a queue that has no separate retry table.
func (w *Worker) RunOnce(ctx context.Context) (Result, error) {
	var result Result
	limit := w.Limit
	if limit <= 0 {
		limit = 20
	}

	pending, err := w.Store.PendingSubmissions(ctx, limit)
	if err != nil {
		return result, err
	}

	for _, p := range pending {
		if p.SMTPHost == "" || p.SMTPPort == 0 {
			// No submission server for this account: leave it pending rather than
			// pretending it went out.
			_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, "no submission server")
			result.Skipped++
			continue
		}

		password := p.SMTPPass
		if enc.HasPrefix(password) {
			decrypt := w.Decrypt
			if decrypt == nil {
				decrypt = enc.Open
			}
			opened, derr := decrypt(password)
			if derr != nil {
				// A credential we cannot open must stop the send and say why: the
				// alternative is an auth failure every 30 seconds forever.
				_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, "cannot open credential: "+derr.Error())
				result.Failed++
				continue
			}
			password = opened
		}

		raw := BuildRaw(p)
		cfg := smtp.Config{
			Host:       p.SMTPHost,
			Port:       p.SMTPPort,
			Username:   p.SMTPUser,
			Password:   password,
			Encryption: p.SMTPMode,
			From:       p.From,
			To:         p.To,
		}
		if err := w.Sender.Send(ctx, cfg, raw); err != nil {
			_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, err.Error())
			result.Failed++
			continue
		}
		if err := w.Store.MarkSubmissionAccepted(ctx, p.MessageID); err != nil {
			return result, err
		}
		result.Sent++
	}
	return result, nil
}

// BuildRaw composes the RFC 5322 message the transport hands over. It is a
// minimal build on purpose: headers a submission server needs, then the stored
// text body. MIME structure, signatures and attachments belong to the compose
// slice.
func BuildRaw(p store.PendingSubmission) []byte {
	var b strings.Builder
	b.WriteString("From: " + p.From + "\r\n")
	if len(p.To) > 0 {
		b.WriteString("To: " + strings.Join(p.To, ", ") + "\r\n")
	}
	b.WriteString("Subject: " + p.Subject + "\r\n")
	b.WriteString("Date: " + time.Now().UTC().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(strings.ReplaceAll(p.Body, "\n", "\r\n"))
	b.WriteString("\r\n")
	return []byte(b.String())
}

var _ = fmt.Sprintf
