//go:build integration

package store

import (
	"context"
	"testing"
)

// The account's own row is the one a rule files into, however it got there:
// created here by the store, or made by the UI without a role.
func TestEnsureTrashMailboxMakesTheRow(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	_, accountID := fixtureMailboxWithAccount(t, s)

	id, err := s.EnsureTrashMailbox(ctx, accountID)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	var role, sync string
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(special_use, ''), is_sync_enabled::text
		FROM mailbox WHERE id = $1`, id).Scan(&role, &sync); err != nil {
		t.Fatalf("read created row: %v", err)
	}
	if role != `\Trash` {
		t.Fatalf("created row carries %q, want the provider's trash role", role)
	}
	if sync != "true" {
		t.Fatalf("created row syncs = %s, want true: the trash is a provider folder", sync)
	}

	// The second call finds the first row, not a second.
	again, err := s.EnsureTrashMailbox(ctx, accountID)
	if err != nil {
		t.Fatalf("second ensure: %v", err)
	}
	if again != id {
		t.Fatalf("second ensure answered %d, want the first row %d", again, id)
	}
}

// A folder the UI created is named Trash and carries no special_use; the rule
// must use it rather than make a second one.
func TestEnsureTrashMailboxFindsAFolderWithoutTheRole(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	_, accountID := fixtureMailboxWithAccount(t, s)

	var ui int32
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('Trash', 'Trash', false, false, now(), now(), $1)
		RETURNING id`, accountID).Scan(&ui); err != nil {
		t.Fatalf("insert roleless trash folder: %v", err)
	}

	id, err := s.EnsureTrashMailbox(ctx, accountID)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	if id != ui {
		t.Fatalf("ensure answered %d, want the roleless folder %d", id, ui)
	}
}

// One account's trash is not another account's: the lookup is scoped by account,
// so a rule on this account cannot file into that one's bin.
func TestEnsureTrashMailboxIsScopedToTheAccount(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	_, accountID := fixtureMailboxWithAccount(t, s)

	other, err := s.EnsureTrashMailbox(ctx, accountID)
	if err != nil {
		t.Fatalf("ensure: %v", err)
	}
	_, foreign := fixtureMailboxWithAccount(t, s)
	if got, err := s.EnsureTrashMailbox(ctx, foreign); err != nil || got == other {
		t.Fatalf("foreign account answered %d (%v), want a row of its own", got, err)
	}
}
