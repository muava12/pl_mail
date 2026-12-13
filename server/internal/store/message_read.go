package store

import (
	"context"
	"strconv"
	"time"
)

// Email/get reads over the frozen schema: the rows behind a page of ids, the
// mailboxes those rows sit in, and the state token the response carries.

// MessageRow is one `message` row as Email/get reads it. Nullable columns are
// pointers so the protocol layer can tell "no subject" from "empty subject":
// the reference emits null for both a null column and an empty list
// (src/Jmap/Mapper/EmailMapper.php:102-151).
type MessageRow struct {
	ID          int32
	ThreadID    *int32
	Subject     *string
	FromAddress *string
	FromName    *string
	ToAddresses []byte // the json column, decoded by the protocol layer
	ReceivedAt  *time.Time
	SentAt      *time.Time
	CreatedAt   time.Time
	Preview     *string
	// HasAttachments is NOT NULL in the frozen schema, so it is a plain bool.
	HasAttachments bool
	SeenAt         *time.Time
	StarredAt      *time.Time
	Flags          []byte // the json column: the IMAP mirror of $draft/$answered
	// What the message is wrapped in and what checking its signature found.
	// Null for a plain message and for one no check has run on, which is the
	// one distinction the frozen schema makes (SignatureState's own docblock).
	Crypto         *string
	SignatureState *string
	Signer         *string
}

// messagesByIDQuery is the Email/get read. It is scoped to the account, so a
// foreign id can never resolve (src/Repository/Mail/Message/
// MessageJmapRepository.php:347-363). The reference fetch-joins labels and
// parts here; this slice reads labels in MailboxIDsByMessage and has no parts
// yet. ORDER BY m.id is added because the reference's order is whatever the
// planner returns and a stable list is easier to check.
const messagesByIDQuery = `
	SELECT id, thread_id, subject, from_address, from_name, to_addresses,
	       received_at, sent_at, created_at, preview, has_attachments,
	       seen_at, starred_at, flags, crypto, signature_state, signer
	  FROM message
	 WHERE account_id = $1 AND id = ANY($2)
	 ORDER BY id`

// MessagesByID reads the rows behind a set of ids on one account. Ids the
// account does not hold are simply absent from the result, which is what the
// protocol layer turns into "notFound".
func (s *Store) MessagesByID(ctx context.Context, accountID int32, ids []int32) ([]MessageRow, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	rows, err := s.pool.Query(ctx, messagesByIDQuery, accountID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	messages := make([]MessageRow, 0, len(ids))
	for rows.Next() {
		var m MessageRow
		if err := rows.Scan(&m.ID, &m.ThreadID, &m.Subject, &m.FromAddress, &m.FromName,
			&m.ToAddresses, &m.ReceivedAt, &m.SentAt, &m.CreatedAt, &m.Preview,
			&m.HasAttachments, &m.SeenAt, &m.StarredAt, &m.Flags,
			&m.Crypto, &m.SignatureState, &m.Signer); err != nil {
			return nil, err
		}
		messages = append(messages, m)
	}

	return messages, rows.Err()
}

// mailboxIDsQuery translates a message's labels into the account's binding ids.
// The join is the reference's: message_label holds the per-message assignment,
// and a JMAP Mailbox id is a label binding id, not a label id
// (src/Jmap/Mapper/EmailMapper.php:172-191). A label with no binding on this
// account is dropped rather than emitted as an id the client cannot resolve.
const mailboxIDsQuery = `
	SELECT ml.message_id, lb.id
	  FROM message_label ml
	  JOIN label_binding lb ON lb.label_id = ml.label_id AND lb.account_id = $1
	 WHERE ml.message_id = ANY($2)
	 ORDER BY ml.message_id, lb.id`

// MailboxIDsByMessage maps a message id to the mailbox ids it belongs to. There
// is one read for the whole page, as in the reference, where the label to
// binding map is resolved once per account (EmailGetMethod.php:144-147).
func (s *Store) MailboxIDsByMessage(ctx context.Context, accountID int32, messageIDs []int32) (map[int32][]string, error) {
	byMessage := make(map[int32][]string, len(messageIDs))
	if len(messageIDs) == 0 {
		return byMessage, nil
	}

	rows, err := s.pool.Query(ctx, mailboxIDsQuery, accountID, messageIDs)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var messageID, bindingID int32
		if err := rows.Scan(&messageID, &bindingID); err != nil {
			return nil, err
		}
		byMessage[messageID] = append(byMessage[messageID], strconv.FormatInt(int64(bindingID), 10))
	}

	return byMessage, rows.Err()
}

// emailStateQuery is StateManager::stateFor() for Emails: the highest sequence
// recorded for this account and object type, or 0 when nothing ever was
// (src/Repository/Jmap/ChangeLog/ChangeLogRepository.php:32-48).
const emailStateQuery = `
	SELECT COALESCE(MAX(sequence), 0)
	  FROM jmap_change_log
	 WHERE account_id = $1 AND object_type = 'Email'`

// EmailState is the opaque state token an Email/get or Email/query response
// carries in "state" and "queryState". Two calls that saw no change return the
// same token.
func (s *Store) EmailState(ctx context.Context, accountID int32) (string, error) {
	var sequence int64
	if err := s.pool.QueryRow(ctx, emailStateQuery, accountID).Scan(&sequence); err != nil {
		return "", err
	}

	return strconv.FormatInt(sequence, 10), nil
}
