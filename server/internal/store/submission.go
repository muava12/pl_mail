package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Submission is one queued send. The frozen schema has no submission table: the
// reference records the intent on the message row (submission_send_at,
// submission_cancelled_at) and hands delivery to its queue, so the port does the
// same and leaves SMTP to the transport slice.
type Submission struct {
	ID        int32 // the message id; a submission is identified by its message
	MessageID int32
	SendAt    string
	Cancelled bool
}

// MarkSubmission records a send request for one message, due after window. A
// window of zero is due at once, which is what a test and a retry want; the
// composer passes UndoWindow so a person can still take the message back.
func (s *Store) MarkSubmission(ctx context.Context, accountID, messageID int32, window time.Duration) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE message SET submission_send_at = date_trunc('second', now()) + $3::interval,
		                   submission_cancelled_at = NULL, updated_at = now()
		WHERE account_id = $1 AND id = $2`, accountID, messageID, window.String())
	if err != nil {
		return fmt.Errorf("mark submission: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("message %d not found", messageID)
	}
	return nil
}

// ErrNotPending means there is nothing to cancel: no send request, or one that
// already left. A client that is told the send was cancelled and was not is the
// failure this error exists to prevent.
var ErrNotPending = errors.New("no pending submission")

// CancelSubmission withdraws a send request that has not left yet.
func (s *Store) CancelSubmission(ctx context.Context, accountID, messageID int32) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE message SET submission_cancelled_at = now(), updated_at = now()
		WHERE account_id = $1 AND id = $2 AND submission_send_at IS NOT NULL
		  AND submission_cancelled_at IS NULL`, accountID, messageID)
	if err != nil {
		return fmt.Errorf("cancel submission: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNotPending
	}
	return nil
}

// Submissions lists the messages carrying a send request, newest first.
func (s *Store) Submissions(ctx context.Context, accountID int32) ([]Submission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(to_char(submission_send_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		       submission_cancelled_at IS NOT NULL
		FROM message
		WHERE account_id = $1 AND submission_send_at IS NOT NULL
		ORDER BY submission_send_at DESC, id DESC`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list submissions: %w", err)
	}
	defer rows.Close()

	var out []Submission
	for rows.Next() {
		var sub Submission
		if err := rows.Scan(&sub.MessageID, &sub.SendAt, &sub.Cancelled); err != nil {
			return nil, err
		}
		sub.ID = sub.MessageID
		out = append(out, sub)
	}
	return out, rows.Err()
}

// PendingSubmission is one send request the worker should act on.
type PendingSubmission struct {
	MessageID int32
	AccountID int32
	From      string
	To        []string
	Cc        []string
	Subject   string
	Body      string
	// Signature is the account owner's sign-off. The queue appends it once when
	// it assembles the message, so the stored draft never carries it and an edit
	// cannot add a second copy.
	Signature string
	// AutoSubmitted is the row's own Auto-Submitted value, empty when it carries
	// none. A vacation reply stores "auto-replied" there, and RFC 3834 requires
	// that header on the wire, so the queue writes what the row says rather than
	// deciding on its own that a message is automated.
	AutoSubmitted string
	// Attachments are the files hanging off the row, one MIME part each.
	Attachments []PendingAttachment
	// InReplyTo names the message this one answers, and References is the chain
	// above it, both read from the columns the composer stored on the draft. A
	// message written from scratch and a forward carry neither, because a forward
	// starts its own conversation instead of continuing one (#91).
	InReplyTo  []string
	References []string
	SMTPHost   string
	SMTPPort   int
	SMTPUser   string
	SMTPPass   string
	SMTPMode   string
}

// PendingAttachment is one stored part the assembled message carries.
type PendingAttachment struct {
	// Path is the blob store's relative name, empty when the part has no bytes.
	Path        string
	Filename    string
	ContentType string
}

// PendingSubmissions lists send requests nobody has accepted yet and whose undo
// window has passed. Cancelled ones are excluded here, not filtered by the
// caller: a cancelled send must never reach a transport.
func (s *Store) PendingSubmissions(ctx context.Context, limit int) ([]PendingSubmission, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, m.account_id, COALESCE(a.email, a.username),
		       COALESCE(m.to_addresses, '[]'::json), COALESCE(m.cc_addresses, '[]'::json),
		       COALESCE(m.subject, ''), COALESCE(m.body_text, ''), COALESCE(u.signature, ''),
		       m.in_reply_to, m.thread_references,
		       COALESCE(a.smtp_host, ''), COALESCE(a.smtp_port, 0),
		       COALESCE(a.smtp_username, a.username), COALESCE(a.smtp_password, ''),
		       COALESCE(a.smtp_encryption, ''), COALESCE(m.headers->>'auto-submitted', '')
		FROM message m
		JOIN account a ON a.id = m.account_id
		JOIN "user" u ON u.id = a.usr_id
		WHERE m.submission_send_at IS NOT NULL
		  AND m.submission_send_at <= now()
		  AND m.submission_cancelled_at IS NULL
		  AND m.provider_accepted_at IS NULL
		ORDER BY m.submission_send_at, m.id
		LIMIT $1`, limit)
	if err != nil {
		return nil, fmt.Errorf("pending submissions: %w", err)
	}
	defer rows.Close()

	var out []PendingSubmission
	for rows.Next() {
		var p PendingSubmission
		var toJSON, ccJSON, inReplyJSON, refsJSON []byte
		if err := rows.Scan(&p.MessageID, &p.AccountID, &p.From, &toJSON, &ccJSON, &p.Subject, &p.Body,
			&p.Signature, &inReplyJSON, &refsJSON,
			&p.SMTPHost, &p.SMTPPort, &p.SMTPUser, &p.SMTPPass, &p.SMTPMode,
			&p.AutoSubmitted); err != nil {
			return nil, err
		}
		p.To = recipientStrings(toJSON)
		p.Cc = recipientStrings(ccJSON)
		p.InReplyTo = idsOf(inReplyJSON)
		p.References = idsOf(refsJSON)
		out = append(out, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}

	// The files are read in one query for the whole batch: a page of twenty
	// messages would otherwise cost twenty more round trips before the first
	// byte reached a transport.
	ids := make([]int32, 0, len(out))
	for _, p := range out {
		ids = append(ids, p.MessageID)
	}
	attachments, err := s.PendingAttachments(ctx, ids)
	if err != nil {
		return nil, err
	}
	for index := range out {
		out[index].Attachments = attachments[out[index].MessageID]
	}
	return out, nil
}

// recipientStrings decodes a stored recipient column into bare addresses.
//
// The column holds objects ({"name":…,"address":…}), which is what a draft
// writes and what the import writes for a parsed message, and a row from an older
// import holds bare strings. Reading it as []string only worked for the second
// shape, so a composed draft went out with an empty To header (#87).
func recipientStrings(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}

	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		var plain string
		if err := json.Unmarshal(entry, &plain); err == nil {
			if plain != "" {
				out = append(out, plain)
			}
			continue
		}
		var address struct {
			Email   string `json:"email"`
			Address string `json:"address"`
		}
		if err := json.Unmarshal(entry, &address); err != nil {
			continue
		}
		value := address.Address
		if value == "" {
			value = address.Email
		}
		if value != "" {
			out = append(out, value)
		}
	}
	return out
}

// PendingAttachments maps each message to the parts it sends as files, in the
// order they were attached. An inline part is left out: it is an image the body
// references, and sending it a second time as a file doubles the message.
func (s *Store) PendingAttachments(ctx context.Context, messageIDs []int32) (map[int32][]PendingAttachment, error) {
	byMessage := make(map[int32][]PendingAttachment, len(messageIDs))
	if len(messageIDs) == 0 {
		return byMessage, nil
	}

	rows, err := s.pool.Query(ctx, `
		SELECT message_id, COALESCE(storage_path, ''), COALESCE(filename, ''), content_type
		FROM message_part
		WHERE message_id = ANY($1) AND is_inline = false
		ORDER BY message_id, id`, messageIDs)
	if err != nil {
		return nil, fmt.Errorf("pending attachments: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var messageID int32
		var part PendingAttachment
		if err := rows.Scan(&messageID, &part.Path, &part.Filename, &part.ContentType); err != nil {
			return nil, err
		}
		byMessage[messageID] = append(byMessage[messageID], part)
	}
	return byMessage, rows.Err()
}

// MarkSubmissionAccepted records that the transport took the message, so a second
// pass never sends it again.
//
// The failure it may have carried is cleared in the same statement: a failure
// left beside provider_accepted_at reads as "delivered, but broken", which is
// what #49 found an operator staring at. The condition keeps a repeated call from
// moving provider_accepted_at forward, so the moment of delivery stays true.
func (s *Store) MarkSubmissionAccepted(ctx context.Context, messageID int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET provider_accepted_at = now(), submission_send_at = NULL,
		                   send_failure = NULL, send_failed_at = NULL, updated_at = now()
		WHERE id = $1 AND provider_accepted_at IS NULL`, messageID)
	if err != nil {
		return fmt.Errorf("mark accepted: %w", err)
	}
	return nil
}

// MarkSubmissionFailed leaves the row pending but records why, which is what an
// operator needs before retrying. reason must be a short stable code: the column
// is varchar(20) and the schema is frozen, so a whole error message arrives as
// its first twenty characters. truncateB stays as the last guard at the database
// boundary, not as the plan.
func (s *Store) MarkSubmissionFailed(ctx context.Context, messageID int32, reason string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET send_failure = $2, send_failed_at = now(), updated_at = now()
		WHERE id = $1`, messageID, truncateB(reason, 20))
	if err != nil {
		return fmt.Errorf("mark failed: %w", err)
	}
	return nil
}

func truncateB(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
