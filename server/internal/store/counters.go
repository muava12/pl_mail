package store

import (
	"context"
	"fmt"
)

// RefreshMailboxCounts recomputes a mailbox's stored counters from its messages.
//
// The reference keeps total_messages and unread_messages on the mailbox row and
// updates them while syncing, so Mailbox/get is one query instead of an
// aggregate over the whole table (Mailbox.php columns, MailboxSyncer.php). The
// port mirrors that: write a message, mark one read, then recompute.
func (s *Store) RefreshMailboxCounts(ctx context.Context, mailboxID int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE mailbox m SET
			total_messages = (SELECT count(*) FROM message x
			                  WHERE x.mailbox_id = m.id AND x.vanished_at IS NULL),
			unread_messages = (SELECT count(*) FROM message x
			                   WHERE x.mailbox_id = m.id AND x.vanished_at IS NULL AND x.seen_at IS NULL),
			updated_at = now()
		WHERE m.id = $1`, mailboxID)
	if err != nil {
		return fmt.Errorf("refresh mailbox %d counts: %w", mailboxID, err)
	}
	return nil
}

// SetSeen marks one message read or unread and keeps the counter in step.
// It returns the mailbox the message lives in, so the caller can refresh the
// right row.
func (s *Store) SetSeen(ctx context.Context, accountID, messageID int32, seen bool) (int32, error) {
	var mailboxID int32
	var seenAt any
	if seen {
		seenAt = "now()"
	}
	// The timestamp is set in SQL, not bound as text, so the column keeps its
	// type and the trigger-free schema stays the source of truth.
	query := `UPDATE message SET seen_at = NULL, updated_at = now()
	          WHERE account_id = $1 AND id = $2 RETURNING mailbox_id`
	if seen {
		query = `UPDATE message SET seen_at = now(), updated_at = now()
		         WHERE account_id = $1 AND id = $2 RETURNING mailbox_id`
	}
	_ = seenAt
	if err := s.pool.QueryRow(ctx, query, accountID, messageID).Scan(&mailboxID); err != nil {
		return 0, fmt.Errorf("set seen on message %d: %w", messageID, err)
	}
	if err := s.RefreshMailboxCounts(ctx, mailboxID); err != nil {
		return mailboxID, err
	}
	return mailboxID, nil
}

// SetStarred pins or unpins the $flagged keyword. It does not touch counters:
// starring is not a count the sibling clients show on the mailbox row.
func (s *Store) SetStarred(ctx context.Context, accountID, messageID int32, starred bool) error {
	query := `UPDATE message SET starred_at = NULL, updated_at = now() WHERE account_id = $1 AND id = $2`
	if starred {
		query = `UPDATE message SET starred_at = now(), updated_at = now() WHERE account_id = $1 AND id = $2`
	}
	if _, err := s.pool.Exec(ctx, query, accountID, messageID); err != nil {
		return fmt.Errorf("set starred on message %d: %w", messageID, err)
	}
	return nil
}
