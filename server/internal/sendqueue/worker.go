// Package sendqueue turns recorded send requests into transmitted mail.
//
// The split is deliberate: EmailSubmission/set records intent, this worker acts on
// it, and internal/smtp only speaks SMTP. Each side is testable on its own. The
// message itself — headers, signature, one part per attachment — is assembled by
// message.go, so the transport is handed bytes and nothing else.
package sendqueue

import (
	"context"
	"log"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Worker drains pending submissions once per RunOnce.
type Worker struct {
	Store  *store.Store
	Sender smtp.Sender
	Limit  int

	// Blobs reads an attached file's bytes. A message that carries attachments
	// cannot be assembled without it, so the send fails and says so rather than
	// going out without the file the sender attached.
	Blobs blobReader

	// Decrypt opens an account's stored credential. Nil means the reference's
	// enc:v1 format via APP_ENCRYPTION_KEY; a test can pass its own.
	Decrypt func(string) (string, error)

	// Seal decides what a send goes out as and wraps it when its recipients'
	// policies demand it, the write path's one place the bytes meet the keys.
	// Nil means the send goes out as it was assembled, which is what an install
	// without a keyring does, and a send whose seal is refused is marked
	// failed with the refusal's word, not sent in the clear it must not be.
	Seal func(ctx context.Context, p store.PendingSubmission, raw []byte) ([]byte, error)
}

// Result is what one pass did, so a caller can log or assert it.
type Result struct {
	Sent    int
	Failed  int
	Skipped int
}

// The reasons the queue can give without asking the transport, in the same short
// vocabulary it uses. message.send_failure is varchar(20), so a stored reason is a
// word an operator can act on and never a sentence cut in half (#49).
const (
	reasonNoServer   = "no_server"
	reasonCredential = "credential"
	reasonAttachment = "attachment"
)

// failureReason is the one place a send error becomes a stored word, so the
// column cannot collect a second vocabulary. The cause itself is not kept: it
// does not fit twenty characters, and half of it diagnoses nothing (#49).
func failureReason(err error) string { return string(smtp.CodeOf(err)) }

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
			_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, reasonNoServer)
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
				// alternative is an auth failure every 30 seconds forever. The stored
				// word is the stage, which points at APP_ENCRYPTION_KEY; the cause is
				// too long for the column and is not kept.
				_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, reasonCredential)
				result.Failed++
				continue
			}
			password = opened
		}

		raw, buildErr := BuildMessage(p, w.Blobs)
		if buildErr != nil {
			// A message that cannot be assembled has no bytes to hand over. The row
			// stays pending and says which step stopped it, like any other failure.
			log.Printf("sendqueue: message %d could not be assembled: %v", p.MessageID, buildErr)
			_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, reasonAttachment)
			result.Failed++
			continue
		}

		// The seal, when the send carries one: the policy it settles and the wrap
		// it puts on, decided against the recipients and keys the send carries
		// now, not the bytes as they were built. A refusal is the row's word, and
		// the send never goes out unsealed when its policy said it must not.
		if w.Seal != nil {
			sealed, sealErr := w.Seal(ctx, p, raw)
			if sealErr != nil {
				log.Printf("sendqueue: message %d will not be sealed (%s): %s",
					p.MessageID, RefusalCode(sealErr), RefusalDetail(sealErr))
				_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, RefusalCode(sealErr))
				result.Failed++
				continue
			}
			raw = sealed
		}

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
			_ = w.Store.MarkSubmissionFailed(ctx, p.MessageID, failureReason(err))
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
