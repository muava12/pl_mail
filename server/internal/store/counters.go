package store

import (
	"context"
	"errors"
	"fmt"
)

// ErrNoMailbox means the folder named by a move is not a mailbox of this
// account. The handler turns it into invalidProperties: the value cannot be
// stored.
var ErrNoMailbox = errors.New("no such mailbox in this account")

// MoveLockClass is the advisory-lock class for one message's folder membership.
// message_location's unique index keys on (mailbox_id, imap_uid) and a moved
// copy has no UID, so nothing in the schema stops a second row for the same
// folder; MoveMessage serialises writes on the message instead.
const MoveLockClass int32 = 8302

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

// SetSeen marks one message read or unread and keeps the counters of the folders
// it sits in step. It returns the mailbox the message arrived in.
func (s *Store) SetSeen(ctx context.Context, accountID, messageID int32, seen bool) (int32, error) {
	var mailboxID int32
	// The timestamp is set in SQL, not bound as text, so the column keeps its
	// type and the trigger-free schema stays the source of truth.
	query := `UPDATE message SET seen_at = NULL, updated_at = now()
	          WHERE account_id = $1 AND id = $2 RETURNING mailbox_id`
	if seen {
		query = `UPDATE message SET seen_at = now(), updated_at = now()
		         WHERE account_id = $1 AND id = $2 RETURNING mailbox_id`
	}
	if err := s.pool.QueryRow(ctx, query, accountID, messageID).Scan(&mailboxID); err != nil {
		return 0, fmt.Errorf("set seen on message %d: %w", messageID, err)
	}
	for _, id := range s.locationMailboxes(ctx, messageID, mailboxID) {
		if err := s.RefreshMailboxCounts(ctx, id); err != nil {
			return mailboxID, err
		}
	}
	return mailboxID, nil
}

// locationMailboxes lists the folders whose counters a change to one message
// moves. It is message_location, not message.mailbox_id: after a move the row
// still points at the folder the copy arrived in, and the unread count belongs
// to the folder the message is in now.
func (s *Store) locationMailboxes(ctx context.Context, messageID, arrival int32) []int32 {
	rows, err := s.pool.Query(ctx, `
		SELECT mailbox_id FROM message_location WHERE message_id = $1`, messageID)
	if err != nil {
		// A counter is a cache; the message itself is written, so a failed
		// lookup must not fail the caller. The arrival folder is what the
		// delete left behind when there is no location row.
		return []int32{arrival}
	}
	defer rows.Close()

	ids := make([]int32, 0, 1)
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return []int32{arrival}
		}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return []int32{arrival}
	}
	return ids
}

// SetDraft writes the $draft keyword. It has no column of its own: the frozen
// schema keeps it in flags, the IMAP mirror the reference reads for the two
// keywords without one (EmailMapper.php:192-235).
func (s *Store) SetDraft(ctx context.Context, accountID, messageID int32, draft bool) error {
	// The array is rebuilt rather than patched so a repeated write cannot leave
	// the flag in twice, and json_agg of no rows is NULL, which COALESCE turns
	// back into the empty list the column expects.
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET flags = (
			SELECT COALESCE(json_agg(flag), '[]'::json) FROM (
				SELECT DISTINCT value AS flag
				FROM json_array_elements_text(flags) AS value
				WHERE value <> '\Draft'
				UNION ALL
				SELECT '\Draft' AS flag WHERE $3::boolean
			) AS kept
		), updated_at = now()
		WHERE account_id = $1 AND id = $2`, accountID, messageID, draft)
	if err != nil {
		return fmt.Errorf("set draft on message %d: %w", messageID, err)
	}
	return nil
}

// MessageExists reports whether the account owns the message, so Email/set can
// answer notFound for an id that is not there instead of failing a write.
func (s *Store) MessageExists(ctx context.Context, accountID, messageID int32) (bool, error) {
	var found bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM message WHERE id = $1 AND account_id = $2)`,
		messageID, accountID).Scan(&found); err != nil {
		return false, fmt.Errorf("check message %d: %w", messageID, err)
	}
	return found, nil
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
// The target is any mailbox the account owns, Trash included: a folder is a row,
// and filing into one is the same write as filing into any other.
//
// message.mailbox_id is untouched: it is the folder the copy arrived in, and
// changing it collides with uniq_message_mailbox_imap_uid.
func (s *Store) MoveMessage(ctx context.Context, accountID, messageID, toMailboxID int32) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin move: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// One move at a time per message. Two concurrent moves would otherwise each
	// find no location in their target folder and each insert one.
	if _, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock($1, $2)`, MoveLockClass, messageID); err != nil {
		return 0, fmt.Errorf("lock move: %w", err)
	}

	// Filing into another account's folder would hand that account the message.
	var owned bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM mailbox WHERE id = $1 AND account_id = $2)`,
		toMailboxID, accountID).Scan(&owned); err != nil {
		return 0, fmt.Errorf("check target mailbox: %w", err)
	}
	if !owned {
		return 0, ErrNoMailbox
	}

	// A move replaces folder membership: everything outside the target goes.
	tag, err := tx.Exec(ctx, `
		DELETE FROM message_location WHERE message_id = $1 AND mailbox_id <> $2`,
		messageID, toMailboxID)
	if err != nil {
		return 0, fmt.Errorf("drop other locations: %w", err)
	}
	removed := int(tag.RowsAffected())

	// One location per folder, including a move to the folder the message is
	// already in. The keeper is the oldest row, so a replay converges instead of
	// growing the table.
	if _, err := tx.Exec(ctx, `
		DELETE FROM message_location
		WHERE message_id = $1 AND mailbox_id = $2
		  AND id > (SELECT min(id) FROM message_location WHERE message_id = $1 AND mailbox_id = $2)`,
		messageID, toMailboxID); err != nil {
		return 0, fmt.Errorf("collapse target locations: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
		SELECT $1, NULL, $2, '[]'::json
		WHERE NOT EXISTS (SELECT 1 FROM message_location WHERE mailbox_id = $1 AND message_id = $2)`,
		toMailboxID, messageID); err != nil {
		return 0, fmt.Errorf("add target location: %w", err)
	}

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
