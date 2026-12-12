package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"time"
)

// The reads behind the compose window: the message a reply or a forward answers,
// the account's own addresses, and the files hanging off a draft.
//
// They live here with every other query because a reply that reads a row some
// other way is a second interpretation of the frozen schema, and the address
// columns already have one (addressesOf, draft.go).

// ErrNoMessage means the message is absent or belongs to another account. The two
// are one answer on purpose, the same way ErrNoDraft is.
var ErrNoMessage = errors.New("no such message")

// ComposeAddress is one address of a message being answered.
type ComposeAddress struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// ComposeSource is what a reply or a forward needs from the message it answers.
// Nothing about the answering account is in here: the caller adds its own
// addresses, because "own" is a property of who is answering and not of the mail.
type ComposeSource struct {
	MessageID  int32
	Subject    string
	From       ComposeAddress
	ReplyTo    []ComposeAddress
	To         []ComposeAddress
	Cc         []ComposeAddress
	ReceivedAt time.Time
	Body       string
}

// ComposeSourceOf reads the message a reply or a forward answers.
//
// The body is body_text, the column this port composes in: a reply quotes what
// the reader was shown, and for a message that arrived with both a text and an
// HTML part the text is the one the reader was shown.
func (s *Store) ComposeSourceOf(ctx context.Context, accountID, messageID int32) (ComposeSource, error) {
	var (
		source  ComposeSource
		subject *string
		from    *string
		fromNam *string
		to, cc  []byte
		headers []byte
		body    *string
		gotAt   *time.Time
	)

	err := s.pool.QueryRow(ctx, `
		SELECT subject, from_address, from_name, to_addresses, cc_addresses, headers,
		       received_at, body_text
		  FROM message
		 WHERE account_id = $1 AND id = $2`, accountID, messageID).
		Scan(&subject, &from, &fromNam, &to, &cc, &headers, &gotAt, &body)
	if err != nil {
		if isNoRows(err) {
			return ComposeSource{}, ErrNoMessage
		}
		return ComposeSource{}, fmt.Errorf("read message %d on account %d: %w", messageID, accountID, err)
	}

	source.MessageID = messageID
	source.Subject = textOrEmpty(subject)
	source.From = ComposeAddress{Name: textOrEmpty(fromNam), Email: textOrEmpty(from)}
	source.To = composeAddresses(to)
	source.Cc = composeAddresses(cc)
	source.ReplyTo = replyToFromHeaders(headers)
	source.Body = textOrEmpty(body)
	if gotAt != nil {
		source.ReceivedAt = *gotAt
	}
	return source, nil
}

// OwnAddresses lists every address the account may send as or receive at, in
// lowercase: the account's own address, its login name, the person's login
// address, and the aliases the reference keeps for it.
//
// All of them, because reply-all compares against this list: an address missing
// from it puts the person answering into their own Cc, or answers a colleague at a
// shared domain instead of the sender.
func (s *Store) OwnAddresses(ctx context.Context, accountID int32) ([]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT address FROM (
			SELECT COALESCE(a.email, '') AS address FROM account a WHERE a.id = $1
			UNION ALL SELECT a.username FROM account a WHERE a.id = $1
			UNION ALL SELECT u.email FROM account a JOIN "user" u ON u.id = a.usr_id WHERE a.id = $1
			UNION ALL SELECT e.address FROM email_alias e WHERE e.account_id = $1
		) AS own
		WHERE address <> ''`, accountID)
	if err != nil {
		return nil, fmt.Errorf("own addresses of account %d: %w", accountID, err)
	}
	defer rows.Close()

	seen := make(map[string]bool)
	out := make([]string, 0, 4)
	for rows.Next() {
		var address string
		if err := rows.Scan(&address); err != nil {
			return nil, err
		}
		lower := strings.ToLower(strings.TrimSpace(address))
		if lower == "" || seen[lower] {
			continue
		}
		seen[lower] = true
		out = append(out, lower)
	}
	return out, rows.Err()
}

// replyToFromHeaders reads the stored header bag for Reply-To, which is the one
// header a reply must obey (RFC 5322 3.6.2).
func replyToFromHeaders(raw []byte) []ComposeAddress {
	if len(raw) == 0 {
		return nil
	}
	var headers map[string]string
	if err := json.Unmarshal(raw, &headers); err != nil {
		return nil
	}

	value := ""
	for name, held := range headers {
		if strings.EqualFold(name, "reply-to") {
			value = held
			break
		}
	}
	if strings.TrimSpace(value) == "" {
		return nil
	}

	parsed, err := mail.ParseAddressList(value)
	if err != nil {
		// A header the parser cannot read is not an instruction: falling back to
		// From is what the sender asked for by writing it badly.
		return nil
	}
	out := make([]ComposeAddress, 0, len(parsed))
	for _, address := range parsed {
		if address.Address == "" {
			continue
		}
		out = append(out, ComposeAddress{Name: address.Name, Email: address.Address})
	}
	return out
}

// composeAddresses decodes a stored recipient column into the compose shape. The
// column is the same json the draft list reads, so a row written by the import
// holding bare strings is read rather than refused.
func composeAddresses(raw []byte) []ComposeAddress {
	stored := addressesOf(raw)
	out := make([]ComposeAddress, 0, len(stored))
	for _, address := range stored {
		out = append(out, ComposeAddress{Name: address.Name, Email: address.Address})
	}
	return out
}

// DraftAttachment is one file hanging off a draft before it is sent.
type DraftAttachment struct {
	PartID      int32  `json:"partId"`
	Filename    string `json:"name"`
	ContentType string `json:"contentType"`
	Size        int32  `json:"size"`
}

// DraftAttachments lists what a draft carries. Only the parts a client may see as
// attachments are returned: an inline part is an image the body references, not a
// file in the strip.
func (s *Store) DraftAttachments(ctx context.Context, accountID, messageID int32) ([]DraftAttachment, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT p.id, COALESCE(p.filename, ''), p.content_type, COALESCE(p.size, 0)
		  FROM message_part p
		  JOIN message m ON m.id = p.message_id
		 WHERE p.message_id = $2 AND m.account_id = $1
		   AND m.flags::jsonb @> '["\\Draft"]'::jsonb
		   AND p.is_inline = false
		 ORDER BY p.id`, accountID, messageID)
	if err != nil {
		return nil, fmt.Errorf("list attachments of draft %d: %w", messageID, err)
	}
	defer rows.Close()

	out := []DraftAttachment{}
	for rows.Next() {
		var part DraftAttachment
		if err := rows.Scan(&part.PartID, &part.Filename, &part.ContentType, &part.Size); err != nil {
			return nil, err
		}
		out = append(out, part)
	}
	return out, rows.Err()
}

// AddDraftAttachment hangs an uploaded file off a draft and answers the part row
// it made.
//
// The upload is the blob route's row (uploaded_blob): this copies the path, size
// and type into a message_part, which is the table a sent message's files are read
// from. The filename is the one the browser sent, because the frozen
// uploaded_blob table keeps no name — the reference stores the uploaded file's
// original name on the part for the same reason.
//
// A message that is not a draft of this account is ErrNoDraft: an attachment must
// never appear on mail that has already arrived or left.
func (s *Store) AddDraftAttachment(ctx context.Context, accountID, messageID, uploadID int32, filename string) (DraftAttachment, error) {
	var (
		path, contentType string
		size              int32
	)
	if err := s.pool.QueryRow(ctx, `
		SELECT path, content_type, size FROM uploaded_blob
		WHERE id = $1 AND account_id = $2`, uploadID, accountID).
		Scan(&path, &contentType, &size); err != nil {
		if isNoRows(err) {
			return DraftAttachment{}, ErrNoMessage
		}
		return DraftAttachment{}, fmt.Errorf("upload %d on account %d: %w", uploadID, accountID, err)
	}

	var part DraftAttachment
	err := s.pool.QueryRow(ctx, `
		INSERT INTO message_part (message_id, content_type, filename, disposition, size,
		                          storage_path, is_inline)
		SELECT m.id, $3, $4, 'attachment', $5, $6, false
		  FROM message m
		 WHERE m.account_id = $1 AND m.id = $2
		   AND m.flags::jsonb @> '["\\Draft"]'::jsonb
		RETURNING id, COALESCE(filename, ''), content_type, COALESCE(size, 0)`,
		accountID, messageID, contentType, strings.TrimSpace(filename), size, path).
		Scan(&part.PartID, &part.Filename, &part.ContentType, &part.Size)
	if err != nil {
		if isNoRows(err) {
			return DraftAttachment{}, ErrNoDraft
		}
		return DraftAttachment{}, fmt.Errorf("attach upload %d to draft %d: %w", uploadID, messageID, err)
	}

	if err := s.markDraftAttachments(ctx, accountID, messageID); err != nil {
		return DraftAttachment{}, err
	}
	return part, nil
}

// RemoveDraftAttachment takes one file off a draft. The uploaded row stays: the
// bytes are the upload's, and a second draft may point at the same file.
func (s *Store) RemoveDraftAttachment(ctx context.Context, accountID, messageID, partID int32) error {
	tag, err := s.pool.Exec(ctx, `
		DELETE FROM message_part p
		 USING message m
		 WHERE p.id = $3 AND p.message_id = m.id AND m.account_id = $1 AND m.id = $2
		   AND m.flags::jsonb @> '["\\Draft"]'::jsonb`, accountID, messageID, partID)
	if err != nil {
		return fmt.Errorf("remove part %d from draft %d: %w", partID, messageID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoDraft
	}
	return s.markDraftAttachments(ctx, accountID, messageID)
}

// markDraftAttachments keeps message.has_attachments true exactly while the draft
// carries a part a client lists, so a list that draws a paperclip and the strip
// agree.
func (s *Store) markDraftAttachments(ctx context.Context, accountID, messageID int32) error {
	if _, err := s.pool.Exec(ctx, `
		UPDATE message m SET has_attachments = EXISTS (
			SELECT 1 FROM message_part p
			 WHERE p.message_id = m.id AND p.is_inline = false)
		 WHERE m.account_id = $1 AND m.id = $2`, accountID, messageID); err != nil {
		return fmt.Errorf("mark attachments of draft %d: %w", messageID, err)
	}
	return nil
}
