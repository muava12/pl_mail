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
	// Counted from folder membership, not from message.mailbox_id: a message can be
	// in a folder without having arrived there (a move, a label), and the move
	// slice would otherwise never move a counter. DISTINCT because the unique
	// index on message_location keys on imap_uid, which is NULL after a move, so
	// nothing stops a duplicate row that this count must not double.
	_, err := s.pool.Exec(ctx, `
		UPDATE mailbox m SET
			total_messages = (SELECT count(DISTINCT l.message_id) FROM message_location l
			                  JOIN message x ON x.id = l.message_id
			                  WHERE l.mailbox_id = m.id AND x.vanished_at IS NULL),
			unread_messages = (SELECT count(DISTINCT l.message_id) FROM message_location l
			                   JOIN message x ON x.id = l.message_id
			                   WHERE l.mailbox_id = m.id AND x.vanished_at IS NULL AND x.seen_at IS NULL),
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

// MoveMessage replaces a message's folder membership, and enforces the rule that
// message_location's unique index cannot: its key is (mailbox_id, imap_uid), and a
// moved copy has no UID in the new folder, so NULLs never collide. One message,
// one location per folder, is kept here.
//
// message.mailbox_id is untouched: it is the folder the copy arrived in, and
// changing it collides with uniq_message_mailbox_imap_uid.
func (s *Store) MoveMessage(ctx context.Context, accountID, messageID, toMailboxID int32) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin move: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var exists bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM message_location WHERE message_id = $1 AND mailbox_id = $2)`,
		messageID, toMailboxID).Scan(&exists); err != nil {
		return 0, fmt.Errorf("check target location: %w", err)
	}
	if !exists {
		if _, err := tx.Exec(ctx, `
			INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
			VALUES ($1, NULL, $2, '[]'::json)`, toMailboxID, messageID); err != nil {
			return 0, fmt.Errorf("add target location: %w", err)
		}
	}

	tag, err := tx.Exec(ctx, `
		DELETE FROM message_location WHERE message_id = $1 AND mailbox_id <> $2`,
		messageID, toMailboxID)
	if err != nil {
		return 0, fmt.Errorf("drop other locations: %w", err)
	}
	removed := int(tag.RowsAffected())

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit move: %w", err)
	}
	return removed, s.RefreshAccountCounts(ctx, accountID)
}

// RefreshAccountCounts recomputes every mailbox counter of one account; a move
// changes two rows and this avoids deciding which before the fact.
func (s *Store) RefreshAccountCounts(ctx context.Context, accountID int32) error {
	rows, err := s.pool.Query(ctx, `SELECT id FROM mailbox WHERE account_id = $1`, accountID)
	if err != nil {
		return fmt.Errorf("list mailboxes for counters: %w", err)
	}
	var ids []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return err
		}
		ids = append(ids, id)
	}
	rows.Close()
	for _, id := range ids {
		if err := s.RefreshMailboxCounts(ctx, id); err != nil {
			return err
		}
	}
	return nil
}
