package store

import (
	"context"
	"fmt"
)

// MailboxRow is one mailbox as Mailbox/get needs it.
type MailboxRow struct {
	ID       int32
	Name     string
	Role     string // special_use, e.g. \inbox; empty when the server set none
	Total    int
	Unread   int
	ParentID int32 // 0 when the mailbox has no parent

	// Path is full_path, the folder's place in the tree: "Work/Invoices". The
	// frozen schema has no parent_id, so a tree is built from this and the
	// delimiter (mailbox_write.go:15-19).
	Path string
	// Delimiter is the separator Path uses. A folder the importer read keeps the
	// one the IMAP server named; a folder made here gets MailboxDelimiter.
	Delimiter string
}

// Mailboxes lists an account's mailboxes. Counters are the stored ones: the
// reference keeps them on the row rather than counting per request.
func (s *Store) Mailboxes(ctx context.Context, accountID int32) ([]MailboxRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, COALESCE(special_use, ''), COALESCE(total_messages, 0),
		       COALESCE(unread_messages, 0), COALESCE(full_path, ''),
		       COALESCE(delimiter, '')
		FROM mailbox WHERE account_id = $1 ORDER BY id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list mailboxes: %w", err)
	}
	defer rows.Close()

	var out []MailboxRow
	for rows.Next() {
		var m MailboxRow
		if err := rows.Scan(&m.ID, &m.Name, &m.Role, &m.Total, &m.Unread, &m.Path, &m.Delimiter); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// EmailIDsByThread returns the messages of one thread, oldest first, which is
// the order Thread/get hands a client.
func (s *Store) EmailIDsByThread(ctx context.Context, accountID, threadID int32) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM message
		WHERE account_id = $1 AND thread_id = $2
		ORDER BY received_at NULLS LAST, id`, accountID, threadID)
	if err != nil {
		return nil, fmt.Errorf("thread emails: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, itoa32(id))
	}
	return out, rows.Err()
}

// AllMessageIDs is what Email/changes answers when the client presents the empty
// state: every object is new to it.
func (s *Store) AllMessageIDs(ctx context.Context, accountID int32) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM message WHERE account_id = $1 ORDER BY id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("all message ids: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, itoa32(id))
	}
	return out, rows.Err()
}

// AllThreadIDs is what Thread/changes answers when the client presents the
// empty state: every conversation is new to it. A message with no thread has no
// conversation to report, so it contributes nothing.
func (s *Store) AllThreadIDs(ctx context.Context, accountID int32) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT thread_id FROM message
		WHERE account_id = $1 AND thread_id IS NOT NULL
		ORDER BY thread_id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("all thread ids: %w", err)
	}
	defer rows.Close()

	var out []string
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, itoa32(id))
	}
	return out, rows.Err()
}

func itoa32(v int32) string { return fmt.Sprintf("%d", v) }
