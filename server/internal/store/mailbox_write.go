package store

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A folder is a row in mailbox, and the frozen schema has no parent_id: a
// folder's place in the tree is its full_path, the way IMAP names one
// ("Work/Invoices"). The three writes below keep that path, and the children
// whose path starts with it, in step.
//
// A folder these writes create exists on no IMAP server. It is therefore stored
// with is_sync_enabled and is_idle_enabled false, like the Drafts row
// (draft.go:66-80): the importer must not go looking for it on the server, and a
// message filed into it is the person's own filing.

// MailboxDelimiter is the hierarchy separator this port mints for a folder it
// creates. A folder the importer read keeps the delimiter the server named.
const MailboxDelimiter = "/"

// MailboxNameWidth is the width of the name column (varchar(255)).
const MailboxNameWidth = 255

// The refusals the three writes answer with. Each one is a state the client can
// see, so the handler turns it into a JMAP SetError rather than a serverFail.
var (
	// ErrMailboxNotFound means the id names no folder of this account.
	ErrMailboxNotFound = errors.New("no such folder in this account")
	// ErrMailboxRole means the folder carries a role (INBOX, Trash, Drafts, Sent).
	// Renaming or destroying one would break the account's own reference to it.
	ErrMailboxRole = errors.New("a folder with a role cannot be renamed or destroyed")
	// ErrMailboxHasEmail means the folder still holds messages.
	ErrMailboxHasEmail = errors.New("the folder still holds messages")
	// ErrMailboxHasChild means the folder still holds other folders.
	ErrMailboxHasChild = errors.New("the folder still holds other folders")
	// ErrMailboxName means the name cannot be stored: empty, too long, carrying
	// the separator, or already taken by a sibling.
	ErrMailboxName = errors.New("the name cannot be stored")
	// ErrMailboxParent means the named parent is not a folder of this account.
	ErrMailboxParent = errors.New("the parent is not a folder of this account")
)

// cleanMailboxName trims a folder name and refuses the ones a path cannot hold.
//
// The separator is refused because full_path uses it: a name carrying one would
// be read back as a nested folder that nobody created.
func cleanMailboxName(name string) (string, error) {
	clean := strings.TrimSpace(name)
	if clean == "" {
		return "", ErrMailboxName
	}
	if utf8.RuneCountInString(clean) > MailboxNameWidth {
		return "", ErrMailboxName
	}
	if strings.Contains(clean, MailboxDelimiter) || strings.ContainsAny(clean, `\`) {
		return "", ErrMailboxName
	}
	for _, r := range clean {
		if unicode.IsControl(r) {
			return "", ErrMailboxName
		}
	}
	return clean, nil
}

// CreateMailbox makes a folder, inside parentID when that is not zero, and
// answers its id. An empty parentID makes one at the top of the tree.
func (s *Store) CreateMailbox(ctx context.Context, accountID int32, name string, parentID int32) (int32, error) {
	clean, err := cleanMailboxName(name)
	if err != nil {
		return 0, err
	}

	parentPath, delimiter := "", MailboxDelimiter
	if parentID != 0 {
		if err := s.pool.QueryRow(ctx, `
			SELECT full_path, COALESCE(delimiter, $3)
			  FROM mailbox WHERE id = $1 AND account_id = $2`,
			parentID, accountID, MailboxDelimiter).Scan(&parentPath, &delimiter); err != nil {
			if isNoRows(err) {
				return 0, ErrMailboxParent
			}
			return 0, fmt.Errorf("read parent folder %d: %w", parentID, err)
		}
		parentPath = strings.TrimSuffix(parentPath, delimiter)
		if parentPath == "" {
			return 0, ErrMailboxParent
		}
	}

	path := clean
	if parentPath != "" {
		path = parentPath + delimiter + clean
	}

	var taken bool
	if err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM mailbox WHERE account_id = $1 AND full_path = $2)`,
		accountID, path).Scan(&taken); err != nil {
		return 0, fmt.Errorf("check folder path %q: %w", path, err)
	}
	if taken {
		return 0, ErrMailboxName
	}

	var id int32
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, delimiter, total_messages, unread_messages,
		                     is_sync_enabled, is_idle_enabled, is_selectable,
		                     created_at, updated_at, account_id)
		VALUES ($1, $2, $3, 0, 0, false, false, true, now(), now(), $4)
		RETURNING id`, clean, path, delimiter, accountID).Scan(&id); err != nil {
		return 0, fmt.Errorf("create folder %q: %w", path, err)
	}

	if err := s.RefreshAccountCounts(ctx, accountID); err != nil {
		return id, err
	}
	return id, nil
}

// RenameMailbox gives a folder another name and moves its whole subtree with it:
// a child's path keeps its own tail and takes the new prefix, so "Work/Invoices"
// becomes "Job/Invoices" rather than a folder outside the tree.
//
// A folder with a role is refused. The reference reads INBOX by its role, and
// the list view here also matches its name (inbox.go:20), so renaming one would
// hide the account's inbox.
func (s *Store) RenameMailbox(ctx context.Context, accountID, mailboxID int32, name string) error {
	clean, err := cleanMailboxName(name)
	if err != nil {
		return err
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin rename: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var path, role, delimiter string
	if err := tx.QueryRow(ctx, `
		SELECT full_path, COALESCE(special_use, ''), COALESCE(delimiter, $3)
		  FROM mailbox WHERE id = $1 AND account_id = $2 FOR UPDATE`,
		mailboxID, accountID, MailboxDelimiter).Scan(&path, &role, &delimiter); err != nil {
		if isNoRows(err) {
			return ErrMailboxNotFound
		}
		return fmt.Errorf("read folder %d: %w", mailboxID, err)
	}
	if role != "" {
		return ErrMailboxRole
	}

	parent := ""
	if index := strings.LastIndex(path, delimiter); index > 0 {
		parent = path[:index]
	}
	newPath := clean
	if parent != "" {
		newPath = parent + delimiter + clean
	}

	var taken bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM mailbox WHERE account_id = $1 AND full_path = $2 AND id <> $3)`,
		accountID, newPath, mailboxID).Scan(&taken); err != nil {
		return fmt.Errorf("check folder path %q: %w", newPath, err)
	}
	if taken {
		return ErrMailboxName
	}

	if _, err := tx.Exec(ctx, `
		UPDATE mailbox SET name = $3, full_path = $4, updated_at = now()
		 WHERE id = $1 AND account_id = $2`, mailboxID, accountID, clean, newPath); err != nil {
		return fmt.Errorf("rename folder %d: %w", mailboxID, err)
	}

	// The subtree: every descendant's path is this folder's path, the separator
	// and its own tail. substr() keeps the tail, so one statement moves them all.
	if newPath != path {
		if _, err := tx.Exec(ctx, `
			UPDATE mailbox
			   SET full_path = $3 || substr(full_path, length($4) + 1), updated_at = now()
			 WHERE account_id = $1 AND id <> $2 AND starts_with(full_path, $5)`,
			accountID, mailboxID, newPath, path, path+delimiter); err != nil {
			return fmt.Errorf("move the children of folder %d: %w", mailboxID, err)
		}
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit rename: %w", err)
	}
	return nil
}

// DestroyMailbox removes a folder and answers how many messages went with it.
//
// A folder that still holds messages, or other folders, is refused unless the
// caller says it may empty them: a folder is a filing, and a filing that
// disappears takes what was put in it. The refusal is the default so a client
// has to mean it (RFC 8621 §2.5, onDestroyRemoveEmails).
func (s *Store) DestroyMailbox(ctx context.Context, accountID, mailboxID int32, removeEmails bool) (int, error) {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin destroy: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var path, role, delimiter string
	if err := tx.QueryRow(ctx, `
		SELECT full_path, COALESCE(special_use, ''), COALESCE(delimiter, $3)
		  FROM mailbox WHERE id = $1 AND account_id = $2 FOR UPDATE`,
		mailboxID, accountID, MailboxDelimiter).Scan(&path, &role, &delimiter); err != nil {
		if isNoRows(err) {
			return 0, ErrMailboxNotFound
		}
		return 0, fmt.Errorf("read folder %d: %w", mailboxID, err)
	}
	if role != "" {
		return 0, ErrMailboxRole
	}

	var children int
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FROM mailbox
		 WHERE account_id = $1 AND id <> $2 AND starts_with(full_path, $3)`,
		accountID, mailboxID, path+delimiter).Scan(&children); err != nil {
		return 0, fmt.Errorf("count the children of folder %d: %w", mailboxID, err)
	}
	if children > 0 {
		return 0, ErrMailboxHasChild
	}

	// What the folder holds: the messages filed into it, and the ones that
	// arrived there. The second set matters because message.mailbox_id is the
	// arrival folder and its foreign key deletes the message with the row
	// (schema.sql:6351-6355), so a message that moved away would vanish too.
	const heldQuery = `
		SELECT count(*) FROM message m
		 WHERE m.account_id = $1 AND (
		       m.mailbox_id = $2
		       OR EXISTS (SELECT 1 FROM message_location l
		                   WHERE l.message_id = m.id AND l.mailbox_id = $2))`

	var held int
	if err := tx.QueryRow(ctx, heldQuery, accountID, mailboxID).Scan(&held); err != nil {
		return 0, fmt.Errorf("count the messages of folder %d: %w", mailboxID, err)
	}
	if held > 0 && !removeEmails {
		return 0, ErrMailboxHasEmail
	}

	removed := 0
	if held > 0 {
		tag, err := tx.Exec(ctx, `
			DELETE FROM message m
			 WHERE m.account_id = $1 AND (
			       m.mailbox_id = $2
			       OR EXISTS (SELECT 1 FROM message_location l
			                   WHERE l.message_id = m.id AND l.mailbox_id = $2))`,
			accountID, mailboxID)
		if err != nil {
			return 0, fmt.Errorf("empty folder %d: %w", mailboxID, err)
		}
		removed = int(tag.RowsAffected())
	}

	if _, err := tx.Exec(ctx, `DELETE FROM message_location WHERE mailbox_id = $1`, mailboxID); err != nil {
		return 0, fmt.Errorf("drop the locations of folder %d: %w", mailboxID, err)
	}
	if _, err := tx.Exec(ctx, `DELETE FROM mailbox WHERE id = $1 AND account_id = $2`, mailboxID, accountID); err != nil {
		return 0, fmt.Errorf("destroy folder %d: %w", mailboxID, err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit destroy: %w", err)
	}

	if err := s.RefreshAccountCounts(ctx, accountID); err != nil {
		return removed, err
	}
	return removed, nil
}
