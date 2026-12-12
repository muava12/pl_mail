//go:build integration

package store

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// folderByPath reads one folder through the read path a client uses.
func folderByPath(t *testing.T, s *Store, accountID int32, path string) (MailboxRow, bool) {
	t.Helper()
	boxes, err := s.Mailboxes(context.Background(), accountID)
	if err != nil {
		t.Fatalf("list mailboxes: %v", err)
	}
	for _, box := range boxes {
		if box.Path == path {
			return box, true
		}
	}
	return MailboxRow{}, false
}

// A folder is created at the top of the tree or inside another, and its
// full_path is the place in the tree: the frozen schema has no parent column.
func TestCreateMailboxBuildsTheTree(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	_, accountID := fixtureMailboxWithAccount(t, s)

	work, err := s.CreateMailbox(ctx, accountID, "  Work  ", 0)
	if err != nil {
		t.Fatalf("create Work: %v", err)
	}
	invoices, err := s.CreateMailbox(ctx, accountID, "Invoices", work)
	if err != nil {
		t.Fatalf("create Work/Invoices: %v", err)
	}

	parent, ok := folderByPath(t, s, accountID, "Work")
	if !ok || parent.ID != work {
		t.Fatalf("Work = %+v, %v, want id %d at path Work", parent, ok, work)
	}
	// The name is stored trimmed: a name is what the person sees in the tree.
	if parent.Name != "Work" {
		t.Errorf("Work name = %q, want %q", parent.Name, "Work")
	}
	if parent.Total != 0 || parent.Unread != 0 {
		t.Errorf("Work counters = %d/%d, want 0/0", parent.Total, parent.Unread)
	}

	child, ok := folderByPath(t, s, accountID, "Work/Invoices")
	if !ok || child.ID != invoices {
		t.Fatalf("Work/Invoices = %+v, %v, want id %d", child, ok, invoices)
	}

	// A folder made here is on no IMAP server, so nothing may go and fetch it.
	var syncEnabled, idleEnabled bool
	if err := s.pool.QueryRow(ctx,
		`SELECT is_sync_enabled, is_idle_enabled FROM mailbox WHERE id = $1`, work).
		Scan(&syncEnabled, &idleEnabled); err != nil {
		t.Fatalf("read the created row: %v", err)
	}
	if syncEnabled || idleEnabled {
		t.Errorf("created folder sync=%v idle=%v, want false and false", syncEnabled, idleEnabled)
	}

	// A name is refused when it cannot be a path segment, and a sibling may not
	// carry it twice.
	for _, name := range []string{"", "   ", "Work/Invoices", "Tab\tName"} {
		if _, err := s.CreateMailbox(ctx, accountID, name, 0); !errors.Is(err, ErrMailboxName) {
			t.Errorf("create %q = %v, want ErrMailboxName", name, err)
		}
	}
	if _, err := s.CreateMailbox(ctx, accountID, "Invoices", work); !errors.Is(err, ErrMailboxName) {
		t.Errorf("duplicate child = %v, want ErrMailboxName", err)
	}

	// A parent that names no folder of this account is refused.
	if _, err := s.CreateMailbox(ctx, accountID, "Stray", 999999); !errors.Is(err, ErrMailboxParent) {
		t.Errorf("create under a missing parent = %v, want ErrMailboxParent", err)
	}
}

// One account may not create a folder inside another account's folder: the
// parent read is scoped, so the other person's tree is not even visible.
func TestCreateMailboxRefusesAnotherAccountsParent(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	_, mine := fixtureMailboxWithAccount(t, s)
	_, theirAccount := fixtureMailboxWithAccount(t, s)
	foreign, err := s.CreateMailbox(ctx, theirAccount, "Theirs", 0)
	if err != nil {
		t.Fatalf("create Theirs: %v", err)
	}

	if _, err := s.CreateMailbox(ctx, mine, "Mine", foreign); !errors.Is(err, ErrMailboxParent) {
		t.Errorf("create inside another account's folder = %v, want ErrMailboxParent", err)
	}
	// The other account's own folder is untouched by the attempt.
	if _, ok := folderByPath(t, s, theirAccount, "Theirs/Mine"); ok {
		t.Errorf("the refused create wrote a row into the other account")
	}
}

// Renaming a folder moves its whole subtree: a child keeps its own tail and
// takes the new prefix, so the tree stays one tree.
func TestRenameMailboxMovesItsChildren(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	_, accountID := fixtureMailboxWithAccount(t, s)

	work, err := s.CreateMailbox(ctx, accountID, "Work", 0)
	if err != nil {
		t.Fatalf("create Work: %v", err)
	}
	if _, err := s.CreateMailbox(ctx, accountID, "Invoices", work); err != nil {
		t.Fatalf("create Work/Invoices: %v", err)
	}
	deep, err := s.CreateMailbox(ctx, accountID, "2026", mustFolderID(t, s, accountID, "Work/Invoices"))
	if err != nil {
		t.Fatalf("create Work/Invoices/2026: %v", err)
	}

	if err := s.RenameMailbox(ctx, accountID, work, "Job"); err != nil {
		t.Fatalf("rename Work to Job: %v", err)
	}

	if _, ok := folderByPath(t, s, accountID, "Work"); ok {
		t.Errorf("Work is still listed after the rename")
	}
	if row, ok := folderByPath(t, s, accountID, "Job"); !ok || row.Name != "Job" {
		t.Errorf("Job = %+v, %v, want a folder named Job", row, ok)
	}
	if _, ok := folderByPath(t, s, accountID, "Job/Invoices"); !ok {
		t.Errorf("the child did not follow the rename")
	}
	if row, ok := folderByPath(t, s, accountID, "Job/Invoices/2026"); !ok || row.ID != deep {
		t.Errorf("the grandchild = %+v, %v, want id %d at Job/Invoices/2026", row, ok, deep)
	}

	// A name a sibling already has is refused, and so is one that cannot be a
	// path segment.
	if err := s.RenameMailbox(ctx, accountID, work, "Job/Invoices"); !errors.Is(err, ErrMailboxName) {
		t.Errorf("rename to a path = %v, want ErrMailboxName", err)
	}
	if err := s.RenameMailbox(ctx, accountID, work, "  "); !errors.Is(err, ErrMailboxName) {
		t.Errorf("rename to blank = %v, want ErrMailboxName", err)
	}
	if err := s.RenameMailbox(ctx, accountID, 999999, "Nowhere"); !errors.Is(err, ErrMailboxNotFound) {
		t.Errorf("rename a missing folder = %v, want ErrMailboxNotFound", err)
	}
}

// A folder with a role is the account's own reference to its inbox or its
// drafts, so neither write may touch it.
func TestRenameAndDestroyRefuseARoleFolder(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	_, accountID := fixtureMailboxWithAccount(t, s)
	var roleFolder int32
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('Drafts', 'Drafts', '\Drafts', false, false, now(), now(), $1)
		RETURNING id`, accountID).Scan(&roleFolder); err != nil {
		t.Fatalf("insert drafts: %v", err)
	}

	if err := s.RenameMailbox(ctx, accountID, roleFolder, "Entwürfe"); !errors.Is(err, ErrMailboxRole) {
		t.Errorf("rename a role folder = %v, want ErrMailboxRole", err)
	}
	if _, err := s.DestroyMailbox(ctx, accountID, roleFolder, true); !errors.Is(err, ErrMailboxRole) {
		t.Errorf("destroy a role folder = %v, want ErrMailboxRole", err)
	}
	if _, ok := folderByPath(t, s, accountID, "Drafts"); !ok {
		t.Errorf("the role folder is gone after the refused writes")
	}
}

// A folder that holds messages is refused by default, and the same write with
// the caller's explicit consent empties it and takes the folder away.
func TestDestroyMailboxEmptiesOnlyWhenAsked(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)

	inbox, accountID := fixtureMailboxWithAccount(t, s)
	folder, err := s.CreateMailbox(ctx, accountID, "Filed", 0)
	if err != nil {
		t.Fatalf("create Filed: %v", err)
	}

	id, err := s.SaveMessage(ctx, inbox, accountID, 1, mailparse.Parsed{
		MessageID: "destroy-1@example.test",
		Subject:   "Filed away",
		Text:      "body",
		Date:      time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC),
	})
	if err != nil {
		t.Fatalf("save message: %v", err)
	}
	if _, err := s.MoveMessage(ctx, accountID, id, folder); err != nil {
		t.Fatalf("file the message: %v", err)
	}
	if total, unread := counters(t, s, accountID, folder); total != 1 || unread != 1 {
		t.Fatalf("Filed counters = %d/%d, want 1/1", total, unread)
	}

	if removed, err := s.DestroyMailbox(ctx, accountID, folder, false); !errors.Is(err, ErrMailboxHasEmail) {
		t.Fatalf("destroy a folder with messages = %v (removed %d), want ErrMailboxHasEmail", err, removed)
	}
	if _, ok := folderByPath(t, s, accountID, "Filed"); !ok {
		t.Fatalf("the folder is gone after the refused destroy")
	}
	if found, err := s.MessageExists(ctx, accountID, id); err != nil || !found {
		t.Fatalf("the message is gone after the refused destroy: %v %v", found, err)
	}

	removed, err := s.DestroyMailbox(ctx, accountID, folder, true)
	if err != nil {
		t.Fatalf("destroy with consent: %v", err)
	}
	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}
	if _, ok := folderByPath(t, s, accountID, "Filed"); ok {
		t.Errorf("the folder is still listed after the destroy")
	}
	if found, err := s.MessageExists(ctx, accountID, id); err != nil || found {
		t.Errorf("the message is still there after the emptying: %v %v", found, err)
	}
	// The folder the message arrived in keeps its own counters honest.
	if total, _ := counters(t, s, accountID, inbox); total != 0 {
		t.Errorf("inbox total = %d after the message went, want 0", total)
	}
}

// A folder that holds other folders is refused: the children would be left
// pointing at a path with no row above them.
func TestDestroyMailboxRefusesAFolderWithChildren(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	_, accountID := fixtureMailboxWithAccount(t, s)

	work, err := s.CreateMailbox(ctx, accountID, "Work", 0)
	if err != nil {
		t.Fatalf("create Work: %v", err)
	}
	if _, err := s.CreateMailbox(ctx, accountID, "Invoices", work); err != nil {
		t.Fatalf("create Work/Invoices: %v", err)
	}

	if _, err := s.DestroyMailbox(ctx, accountID, work, true); !errors.Is(err, ErrMailboxHasChild) {
		t.Fatalf("destroy a folder with children = %v, want ErrMailboxHasChild", err)
	}
	if _, ok := folderByPath(t, s, accountID, "Work/Invoices"); !ok {
		t.Errorf("the child is gone after the refused destroy")
	}

	// An empty folder with no children goes without consent: nothing is lost.
	spare, err := s.CreateMailbox(ctx, accountID, "Spare", 0)
	if err != nil {
		t.Fatalf("create Spare: %v", err)
	}
	if _, err := s.DestroyMailbox(ctx, accountID, spare, false); err != nil {
		t.Fatalf("destroy an empty folder: %v", err)
	}
	if _, ok := folderByPath(t, s, accountID, "Spare"); ok {
		t.Errorf("Spare is still listed after the destroy")
	}
}

// mustFolderID is the id of a folder the test made, read back through the same
// listing a client gets.
func mustFolderID(t *testing.T, s *Store, accountID int32, path string) int32 {
	t.Helper()
	row, ok := folderByPath(t, s, accountID, path)
	if !ok {
		t.Fatalf("folder %q not listed", path)
	}
	return row.ID
}
