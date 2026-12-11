package store

import (
	"context"
	"fmt"
)

// MarkVanished stamps vanished_at on every message of the mailbox whose IMAP uid
// is not in keep. A message that disappeared from the server is not deleted
// here: the reference marks it vanished and lets the UI decide, and a message
// whose bytes we already parsed is worth keeping for search.
//
// It returns the number of messages newly marked.
func (s *Store) MarkVanished(ctx context.Context, mailboxID int32, keep map[uint32]struct{}) (int, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, imap_uid
		FROM message
		WHERE mailbox_id = $1 AND vanished_at IS NULL AND imap_uid IS NOT NULL`, mailboxID)
	if err != nil {
		return 0, fmt.Errorf("list uids: %w", err)
	}
	type row struct {
		id  int32
		uid uint32
	}
	var gone []row
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.uid); err != nil {
			rows.Close()
			return 0, fmt.Errorf("scan uid: %w", err)
		}
		if _, ok := keep[r.uid]; !ok {
			gone = append(gone, r)
		}
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return 0, fmt.Errorf("list uids: %w", err)
	}
	if len(gone) == 0 {
		return 0, nil
	}

	ids := make([]int32, 0, len(gone))
	for _, g := range gone {
		ids = append(ids, g.id)
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE message SET vanished_at = now()
		WHERE id = ANY($1) AND vanished_at IS NULL`, ids); err != nil {
		return 0, fmt.Errorf("mark vanished: %w", err)
	}
	return len(ids), nil
}

// SetSeenByUID records the server's read state for one message of the mailbox.
// The sweep and refresh need this by IMAP uid, which is what the server speaks.
func (s *Store) SetSeenByUID(ctx context.Context, mailboxID int32, uid uint32, seen bool) error {
	var err error
	if seen {
		_, err = s.pool.Exec(ctx, `
			UPDATE message SET seen_at = now()
			WHERE mailbox_id = $1 AND imap_uid = $2 AND seen_at IS NULL`, mailboxID, uid)
	} else {
		_, err = s.pool.Exec(ctx, `
			UPDATE message SET seen_at = NULL
			WHERE mailbox_id = $1 AND imap_uid = $2 AND seen_at IS NOT NULL`, mailboxID, uid)
	}
	return err
}
