package store

import (
	"context"
	"fmt"
)

// EnsureTrashMailbox returns the account's Trash mailbox, making it when the
// account has none.
//
// A folder is a row, and the port knows the trash by the role: whatever carries
// \Trash in special_use, or a folder named Trash, is the account's trash, and
// the two readings agree because a provider names its own trash folder that.
// The name match is case folded: a folder the UI created for the account is
// spelled "Trash" but carries no special_use.
//
// The row is made with is_sync_enabled and is_idle_enabled true, like the
// inbox, because the trash is a provider folder, not a local one like Drafts:
// when the sync loop grows past INBOX, the provider's own bin is where its
// contents belong.
func (s *Store) EnsureTrashMailbox(ctx context.Context, accountID int32) (int32, error) {
	var id int32
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM mailbox
		 WHERE account_id = $1 AND (special_use = '\Trash' OR lower(name) = 'trash')
		 ORDER BY id LIMIT 1`, accountID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !isNoRows(err) {
		return 0, fmt.Errorf("find trash mailbox: %w", err)
	}

	err = s.pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('Trash', 'Trash', '\Trash', true, true, now(), now(), $1)
		RETURNING id`, accountID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create trash mailbox: %w", err)
	}
	return id, nil
}
