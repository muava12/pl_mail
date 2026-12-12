package store

import (
	"context"
	"fmt"
	"strconv"
)

// folderMembershipQuery reads which mailboxes a page of messages sits in.
//
// Membership is message_location, the table the mailbox counters count from
// (counters.go:15-40), not message.mailbox_id: after a move the row's arrival
// folder is still the old one (counters.go:150-157). A message the importer
// wrote without a location row keeps its arrival folder as the fallback, which
// is what the row's mailbox_id names.
//
// It exists because Email/get answers mailboxIds from message_label/label_binding
// (message_read.go:76-93), and an IMAP import writes neither: on the box the Go
// server runs, label_binding holds no row, so every message would answer an
// empty mailbox set. The counter tables are the ones that do hold the answer.
const folderMembershipQuery = `
	SELECT m.id, m.mailbox_id, l.mailbox_id
	  FROM message m
	  LEFT JOIN message_location l ON l.message_id = m.id
	 WHERE m.account_id = $1 AND m.id = ANY($2)`

// MailboxIDsForMessages maps each message to the mailbox ids it sits in, as JMAP
// mailbox ids (the decimal string of the mailbox row's id).
func (s *Store) MailboxIDsForMessages(ctx context.Context, accountID int32, ids []int32) (map[int32][]string, error) {
	found := make(map[int32][]string, len(ids))
	if len(ids) == 0 {
		return found, nil
	}

	rows, err := s.pool.Query(ctx, folderMembershipQuery, accountID, ids)
	if err != nil {
		return nil, fmt.Errorf("read folder membership: %w", err)
	}
	defer rows.Close()

	// One message contributes one row per location, so a mailbox is added once.
	seen := make(map[int32]map[int32]bool, len(ids))
	for rows.Next() {
		var messageID int32
		var arrival, location *int32
		if err := rows.Scan(&messageID, &arrival, &location); err != nil {
			return nil, fmt.Errorf("read folder membership: %w", err)
		}

		box := arrival
		if location != nil {
			box = location
		}
		if box == nil {
			continue
		}

		if seen[messageID] == nil {
			seen[messageID] = map[int32]bool{}
		}
		if seen[messageID][*box] {
			continue
		}
		seen[messageID][*box] = true
		found[messageID] = append(found[messageID], strconv.FormatInt(int64(*box), 10))
	}

	return found, rows.Err()
}
