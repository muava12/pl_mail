package store

import (
	"context"
	"encoding/json"
	"fmt"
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

// MarkSubmission records a send request for one message.
func (s *Store) MarkSubmission(ctx context.Context, accountID, messageID int32) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE message SET submission_send_at = now(), submission_cancelled_at = NULL, updated_at = now()
		WHERE account_id = $1 AND id = $2`, accountID, messageID)
	if err != nil {
		return fmt.Errorf("mark submission: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("message %d not found", messageID)
	}
	return nil
}

// CancelSubmission withdraws a send request that has not left yet.
func (s *Store) CancelSubmission(ctx context.Context, accountID, messageID int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET submission_cancelled_at = now(), updated_at = now()
		WHERE account_id = $1 AND id = $2 AND submission_send_at IS NOT NULL
		  AND submission_cancelled_at IS NULL`, accountID, messageID)
	if err != nil {
		return fmt.Errorf("cancel submission: %w", err)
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

// PendingSubmissions lists send requests nobody has accepted yet. Cancelled ones
// are excluded here, not filtered by the caller: a cancelled send must never reach
// a transport.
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
func (s *Store) MarkSubmissionAccepted(ctx context.Context, messageID int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET provider_accepted_at = now(), submission_send_at = NULL, updated_at = now()
		WHERE id = $1`, messageID)
	if err != nil {
		return fmt.Errorf("mark accepted: %w", err)
	}
	return nil
}

// MarkSubmissionFailed leaves the row pending but records why, which is what an
// operator needs before retrying.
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
