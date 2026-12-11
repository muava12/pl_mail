package store

import (
	"context"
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
