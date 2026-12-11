package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Submission is one queued send. The frozen schema has no submission table: the
// reference records the intent on the message row (submission_send_at,
// submission_cancelled_at) and hands delivery to its queue, so the port does the
// same and leaves SMTP to the transport slice.
type Submission struct {
	ID        int32 // the message id; a submission is identified by its message
	MessageID int32
	SendAt    string
	Cancelled bool
}

// MarkSubmission records a send request for one message, due after window. A
// window of zero is due at once, which is what a test and a retry want; the
// composer passes UndoWindow so a person can still take the message back.
func (s *Store) MarkSubmission(ctx context.Context, accountID, messageID int32, window time.Duration) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE message SET submission_send_at = date_trunc('second', now()) + $3::interval,
		                   submission_cancelled_at = NULL, updated_at = now()
		WHERE account_id = $1 AND id = $2`, accountID, messageID, window.String())
	if err != nil {
		return fmt.Errorf("mark submission: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("message %d not found", messageID)
	}
	return nil
}

// ErrNotPending means there is nothing to cancel: no send request, or one that
// already left. A client that is told the send was cancelled and was not is the
// failure this error exists to prevent.
var ErrNotPending = errors.New("no pending submission")

// CancelSubmission withdraws a send request that has not left yet.
func (s *Store) CancelSubmission(ctx context.Context, accountID, messageID int32) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE message SET submission_cancelled_at = now(), updated_at = now()
		WHERE account_id = $1 AND id = $2 AND submission_send_at IS NOT NULL
		  AND submission_cancelled_at IS NULL`, accountID, messageID)
	if err != nil {
		return fmt.Errorf("cancel submission: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotPending
	}
	return nil
}

// Submissions lists the messages carrying a send request, newest first.
func (s *Store) Submissions(ctx context.Context, accountID int32) ([]Submission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(to_char(submission_send_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		       submission_cancelled_at IS NOT NULL
		FROM message
		WHERE account_id = $1 AND submission_send_at IS NOT NULL
		ORDER BY submission_send_at DESC, id DESC`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list submissions: %w", err)
	}
	defer rows.Close()

	var out []Submission
	for rows.Next() {
		var sub Submission
		if err := rows.Scan(&sub.MessageID, &sub.SendAt, &sub.Cancelled); err != nil {
			return nil, err
		}
		sub.ID = sub.MessageID
		out = append(out, sub)
	}
	return out, rows.Err()
}

// PendingSubmission is one send request the worker should act on.
type PendingSubmission struct {
	MessageID int32
	AccountID int32
	From      string
	To        []string
	Subject   string
	Body      string
	SMTPHost  string
	SMTPPort  int
	SMTPUser  string
	SMTPPass  string
	SMTPMode  string
}

// PendingSubmissions lists send requests nobody has accepted yet and whose undo
// window has passed. Cancelled ones are excluded here, not filtered by the
// caller: a cancelled send must never reach a transport.
func (s *Store) PendingSubmissions(ctx context.Context, limit int) ([]PendingSubmission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, m.account_id, COALESCE(a.email, a.username),
		       COALESCE(m.to_addresses, '[]'::json), COALESCE(m.subject, ''),
		       COALESCE(m.body_text, ''),
		       COALESCE(a.smtp_host, ''), COALESCE(a.smtp_port, 0),
		       COALESCE(a.smtp_username, a.username), COALESCE(a.smtp_password, ''),
		       COALESCE(a.smtp_encryption, '')
		FROM message m JOIN account a ON a.id = m.account_id
		WHERE m.submission_send_at IS NOT NULL
		  AND m.submission_send_at <= now()
		  AND m.submission_cancelled_at IS NULL
		  AND m.provider_accepted_at IS NULL
		ORDER BY m.submission_send_at, m.id
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("pending submissions: %w", err)
	}
	defer rows.Close()

	var out []PendingSubmission
	for rows.Next() {
		var p PendingSubmission
		var toJSON []byte
		if err := rows.Scan(&p.MessageID, &p.AccountID, &p.From, &toJSON, &p.Subject, &p.Body,
			&p.SMTPHost, &p.SMTPPort, &p.SMTPUser, &p.SMTPPass, &p.SMTPMode); err != nil {
			return nil, err
		}
		_ = json.Unmarshal(toJSON, &p.To)
		out = append(out, p)
	}
	return out, rows.Err()
}

// MarkSubmissionAccepted records that the transport took the message, so a second
// pass never sends it again.
//
// The failure it may have carried is cleared in the same statement: a failure
// left beside provider_accepted_at reads as "delivered, but broken", which is
// what #49 found an operator staring at. The condition keeps a repeated call from
// moving provider_accepted_at forward, so the moment of delivery stays true.
func (s *Store) MarkSubmissionAccepted(ctx context.Context, messageID int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET provider_accepted_at = now(), submission_send_at = NULL,
		                   send_failure = NULL, send_failed_at = NULL, updated_at = now()
		WHERE id = $1 AND provider_accepted_at IS NULL`, messageID)
	if err != nil {
		return fmt.Errorf("mark accepted: %w", err)
	}
	return nil
}

// MarkSubmissionFailed leaves the row pending but records why, which is what an
// operator needs before retrying. reason must be a short stable code: the column
// is varchar(20) and the schema is frozen, so a whole error message arrives as
// its first twenty characters. truncateB stays as the last guard at the database
// boundary, not as the plan.
func (s *Store) MarkSubmissionFailed(ctx context.Context, messageID int32, reason string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET send_failure = $2, send_failed_at = now(), updated_at = now()
		WHERE id = $1`, messageID, truncateB(reason, 20))
	if err != nil {
		return fmt.Errorf("mark failed: %w", err)
	}
	return nil
}

func truncateB(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
