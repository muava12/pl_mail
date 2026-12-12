package store

import (
	"context"
	"fmt"
)

// EnsureInboxMailbox returns the account's INBOX row, making it when the account
// has none, and answers its id.
//
// The row is the import's ledger: a page commits its floor only after every
// message in it is stored, so the row must exist before the first page is
// fetched. Setup creates no mailbox, and an installation set up before #75 has
// none at all, so the import asks for the row rather than assuming the reference
// already made it. Same shape as EnsureDraftMailbox, for the same reason.
func (s *Store) EnsureInboxMailbox(ctx context.Context, accountID int32) (int32, error) {
	var id int32
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM mailbox
		 WHERE account_id = $1 AND full_path = 'INBOX'
		 ORDER BY id LIMIT 1`, accountID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !isNoRows(err) {
		return 0, fmt.Errorf("find inbox mailbox: %w", err)
	}

	// is_sync_enabled and is_idle_enabled are true here and false for Drafts:
	// this folder is fetched from the server, a draft folder is written locally.
	err = s.pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', '\Inbox', true, true, now(), now(), $1)
		RETURNING id`, accountID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create inbox mailbox: %w", err)
	}
	return id, nil
}
