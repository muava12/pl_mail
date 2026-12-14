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
	CcAddresses []byte // the json column, decoded by the protocol layer
	// InReplyTo and References are json columns holding bare Message-IDs.
	InReplyTo  []byte
	References []byte
	// Size is the octets of the message as it arrived. Nullable in the frozen
	// schema, and a message imported without one keeps NULL.
	Size       *int32
	ReceivedAt *time.Time
	SentAt     *time.Time
	CreatedAt  time.Time
	Preview    *string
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
	       cc_addresses, in_reply_to, thread_references, size,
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
			&m.ToAddresses, &m.CcAddresses, &m.InReplyTo, &m.References, &m.Size,
			&m.ReceivedAt, &m.SentAt, &m.CreatedAt, &m.Preview,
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

// MessagePart is one `message_part` row as Email/get's bodyStructure reads it:
// a part of the message that is not its flattened body, whether or not a file
// was kept for it.
type MessagePart struct {
	ID          int32
	ContentType string
	Filename    *string
	ContentID   *string
	Disposition string
	// Size is nullable in the frozen schema: a part the sender declared without
	// a length has none.
	Size   *int32
	Inline bool
}

// messagePartsQuery lists every stored part of a page of messages. Unlike
// messageAttachmentsQuery it keeps a part with no file, and one with no name:
// bodyStructure describes the parts the message holds, and a reader's download
// link is a different question.
const messagePartsQuery = `
	SELECT p.message_id, p.id, p.content_type, p.filename, p.content_id,
	       p.disposition, p.size, p.is_inline
	  FROM message_part p
	  JOIN message m ON m.id = p.message_id
	 WHERE m.account_id = $1 AND p.message_id = ANY($2)
	 ORDER BY p.id`

// MessageParts maps each message id to its stored parts, in the order the
// ingest wrote them, scoped to the account the way every read here is.
func (s *Store) MessageParts(ctx context.Context, accountID int32, ids []int32) (map[int32][]MessagePart, error) {
	byMessage := make(map[int32][]MessagePart, len(ids))
	if len(ids) == 0 {
		return byMessage, nil
	}

	rows, err := s.pool.Query(ctx, messagePartsQuery, accountID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var messageID int32
		var part MessagePart
		if err := rows.Scan(&messageID, &part.ID, &part.ContentType, &part.Filename,
			&part.ContentID, &part.Disposition, &part.Size, &part.Inline); err != nil {
			return nil, err
		}
		byMessage[messageID] = append(byMessage[messageID], part)
	}

	return byMessage, rows.Err()
}

// objectStateQuery is StateManager::stateFor(): the highest sequence recorded
// for this account and object type, or 0 when nothing ever was
// (src/Repository/Jmap/ChangeLog/ChangeLogRepository.php:32-48).
const objectStateQuery = `
	SELECT COALESCE(MAX(sequence), 0)
	  FROM jmap_change_log
	 WHERE account_id = $1 AND object_type = $2`

// ObjectState is the opaque state token a response carries in "state" and
// "queryState", for one JMAP object type: "Email", "Thread", "Mailbox",
// "EmailSubmission" or "Identity". Two calls that saw no change return the same
// token.
//
// The Go server writes no rows to jmap_change_log yet, so the answer is "0"
// until something does. Every /changes method built on it therefore reports the
// empty state as "everything is new" and any other state as
// cannotCalculateChanges rather than inventing a delta (handler.go, changes.go).
func (s *Store) ObjectState(ctx context.Context, accountID int32, objectType string) (string, error) {
	var sequence int64
	if err := s.pool.QueryRow(ctx, objectStateQuery, accountID, objectType).Scan(&sequence); err != nil {
		return "", err
	}

	return strconv.FormatInt(sequence, 10), nil
}

// EmailState is ObjectState for Emails.
func (s *Store) EmailState(ctx context.Context, accountID int32) (string, error) {
	return s.ObjectState(ctx, accountID, "Email")
}

// MessageBody is the stored body of one message, as the read view draws it.
//
// Text and HTML are the two columns the importer filled. HTML is the sanitised
// one (body_html_safe) and never body_html: the raw column is what the sender
// wrote, and handing that to a browser would hand over the XSS the sanitizer
// exists to stop. A message whose safe column is empty has no HTML body, so the
// view has to draw Text instead.
type MessageBody struct {
	Text string
	HTML string
}

// messageBodiesQuery reads the two body columns of a page of messages on one
// account. Empty and null are the same answer here: a body that is not there is
// not drawn.
const messageBodiesQuery = `
	SELECT id,
	       COALESCE(body_text, ''),
	       COALESCE(body_html_safe, '')
	  FROM message
	 WHERE account_id = $1 AND id = ANY($2)`

// MessageBodies reads the bodies behind a set of ids on one account. Scoped like
// MessagesByID, so a foreign id is absent rather than readable.
func (s *Store) MessageBodies(ctx context.Context, accountID int32, ids []int32) (map[int32]MessageBody, error) {
	bodies := make(map[int32]MessageBody, len(ids))
	if len(ids) == 0 {
		return bodies, nil
	}

	rows, err := s.pool.Query(ctx, messageBodiesQuery, accountID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var id int32
		var body MessageBody
		if err := rows.Scan(&id, &body.Text, &body.HTML); err != nil {
			return nil, err
		}
		bodies[id] = body
	}

	return bodies, rows.Err()
}

// MessageAttachment is one part of a message that the reader can download.
//
// ID is the part id, which is also what a sanitised body names after the cid
// rewrite: `<img src="/mail/attachment/31">` is part 31. Name is the sender's
// filename, Size the sender's byte count.
type MessageAttachment struct {
	ID          int32
	ContentType string
	Name        string
	Size        int64
	Inline      bool
}

// messageAttachmentsQuery lists the parts of a page of messages that a reader
// can open. A part with no stored file is left out: a link that answers 404 is
// worse than no link, and the row itself still says the message has one.
const messageAttachmentsQuery = `
	SELECT p.message_id, p.id, p.content_type, COALESCE(p.filename, ''),
	       COALESCE(p.size, 0), p.is_inline
	  FROM message_part p
	  JOIN message m ON m.id = p.message_id
	 WHERE m.account_id = $1 AND p.message_id = ANY($2)
	   AND COALESCE(p.storage_path, '') <> ''
	 ORDER BY p.id`

// MessageAttachments maps each message id to the parts a reader may download,
// scoped to the account the way every read here is.
func (s *Store) MessageAttachments(ctx context.Context, accountID int32, ids []int32) (map[int32][]MessageAttachment, error) {
	byMessage := make(map[int32][]MessageAttachment, len(ids))
	if len(ids) == 0 {
		return byMessage, nil
	}

	rows, err := s.pool.Query(ctx, messageAttachmentsQuery, accountID, ids)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	for rows.Next() {
		var messageID int32
		var part MessageAttachment
		if err := rows.Scan(&messageID, &part.ID, &part.ContentType, &part.Name, &part.Size, &part.Inline); err != nil {
			return nil, err
		}
		byMessage[messageID] = append(byMessage[messageID], part)
	}

	return byMessage, rows.Err()
}
