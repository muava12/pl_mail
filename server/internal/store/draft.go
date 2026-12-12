package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// A draft is one message row with \Draft in flags and no bytes from a server:
// this port composes it, so it is stored in the same table every other message
// lives in. The reference does the same (src/Domain/Entity/Mail/Message.php has
// no separate draft type), which is why a draft can be moved, flagged and
// submitted through the ordinary Email methods.

// ErrNoDraft means the row is absent, is not a draft, or belongs to another
// account. The three are one answer on purpose: a client must not learn that a
// message exists from a refusal.
var ErrNoDraft = errors.New("no such draft")

// DraftAddress is one recipient of a draft. It is the shape message.to_addresses
// holds, which is also JMAP's EmailAddress with "email" spelled "address".
type DraftAddress struct {
	Name    string `json:"name"`
	Address string `json:"address"`
}

// Draft is the part of a message a person writes: who it goes to, the subject
// and the body. Everything else about a message comes from a server or from the
// moment it was saved.
type Draft struct {
	Subject string
	To      []DraftAddress
	Cc      []DraftAddress
	Body    string
}

// DraftRow is a draft as the list needs it, without the body.
type DraftRow struct {
	ID      int32
	Subject string
	To      []DraftAddress
	Preview string
}

// EnsureDraftMailbox returns the account's Drafts mailbox, making it when the
// account has none. An installation that has only run setup has no mailbox yet:
// the reference creates the role mailboxes with the account, this port creates
// them when something first needs one.
func (s *Store) EnsureDraftMailbox(ctx context.Context, accountID int32) (int32, error) {
	var id int32
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM mailbox
		 WHERE account_id = $1 AND (special_use = '\Drafts' OR name = 'Drafts')
		 ORDER BY id LIMIT 1`, accountID).Scan(&id)
	if err == nil {
		return id, nil
	}
	if !isNoRows(err) {
		return 0, fmt.Errorf("find drafts mailbox: %w", err)
	}

	err = s.pool.QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('Drafts', 'Drafts', '\Drafts', false, false, now(), now(), $1)
		RETURNING id`, accountID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("create drafts mailbox: %w", err)
	}
	return id, nil
}

// SaveDraft writes a new draft into a mailbox and answers its id. The row is a
// draft from the first moment it exists: flags carries \Draft, so a list that
// filters on the keyword and a list that filters on the mailbox agree.
func (s *Store) SaveDraft(ctx context.Context, accountID, mailboxID int32, d Draft) (int32, error) {
	to, err := json.Marshal(nonNilAddresses(d.To))
	if err != nil {
		return 0, fmt.Errorf("marshal draft to: %w", err)
	}
	cc, err := json.Marshal(nonNilAddresses(d.Cc))
	if err != nil {
		return 0, fmt.Errorf("marshal draft cc: %w", err)
	}

	// imap_uid is the mailbox's next number. A draft is local, so the number is
	// only there to keep the column's uniqueness in one mailbox honest.
	var id int32
	err = s.pool.QueryRow(ctx, `
		INSERT INTO message (mailbox_id, account_id, imap_uid, subject, to_addresses, cc_addresses,
		                     body_text, preview, preview_key, size, rfc822_size, has_attachments,
		                     flags, cancelled, created_at, updated_at, synced_at)
		SELECT $1, $2,
		       COALESCE((SELECT MAX(imap_uid) FROM message WHERE mailbox_id = $1), 0) + 1,
		       $3, $4, $5, $6, $7, $8, $9, $9, false, '["\\Draft"]'::json, false,
		       now(), now(), now()
		RETURNING id`,
		mailboxID, accountID, d.Subject, to, cc, d.Body, previewOf(d.Body), mailparse.PreviewRulesKey,
		len(d.Body)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("save draft: %w", err)
	}
	return id, nil
}

// UpdateDraft rewrites the columns a person edits. A row that is not a draft of
// this account is ErrNoDraft, so an edit can never turn an arrived message into
// something else.
func (s *Store) UpdateDraft(ctx context.Context, accountID, messageID int32, d Draft) error {
	to, err := json.Marshal(nonNilAddresses(d.To))
	if err != nil {
		return fmt.Errorf("marshal draft to: %w", err)
	}
	cc, err := json.Marshal(nonNilAddresses(d.Cc))
	if err != nil {
		return fmt.Errorf("marshal draft cc: %w", err)
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE message SET subject = $3, to_addresses = $4, cc_addresses = $5, body_text = $6,
		                   preview = $7, preview_key = $8, size = $9, rfc822_size = $9, updated_at = now()
		 WHERE account_id = $1 AND id = $2
		   AND flags::jsonb @> '["\\Draft"]'::jsonb`,
		accountID, messageID, d.Subject, to, cc, d.Body, previewOf(d.Body),
		mailparse.PreviewRulesKey, len(d.Body))
	if err != nil {
		return fmt.Errorf("update draft %d: %w", messageID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoDraft
	}
	return nil
}

// ReplyChainOf reads what a reply to this message continues: the message's own
// Message-ID, which In-Reply-To names, and the chain it sits in, oldest first.
//
// A message that carries no Message-ID continues nothing, and the two empty
// answers say so: a reply to it can only be filed by subject, the same way the
// reference files one.
func (s *Store) ReplyChainOf(ctx context.Context, accountID, messageID int32) ([]string, []string, error) {
	var own *string
	var refsJSON, inReplyJSON []byte
	err := s.pool.QueryRow(ctx, `
		SELECT message_id, thread_references, in_reply_to
		  FROM message
		 WHERE account_id = $1 AND id = $2`, accountID, messageID).
		Scan(&own, &refsJSON, &inReplyJSON)
	if err != nil {
		if isNoRows(err) {
			return nil, nil, ErrNoMessage
		}
		return nil, nil, fmt.Errorf("read threading of message %d: %w", messageID, err)
	}

	answered := ""
	if own != nil {
		answered = strings.TrimSpace(strings.Trim(*own, "<>"))
	}
	if answered == "" {
		return nil, nil, nil
	}

	// The chain is what this message already names, then the message itself: the
	// References a reply to it carries. An id is kept once, so a parent named in
	// both In-Reply-To and References does not appear twice.
	chain := append(append(idsOf(refsJSON), idsOf(inReplyJSON)...), answered)
	return []string{answered}, uniqueIDs(chain), nil
}

// SetDraftThreading writes the two columns a reply carries onto the draft row:
// in_reply_to names the message it answers, thread_references the chain up to it.
// The queue assembles In-Reply-To and References from these two (#91), which is
// what keeps a reply written in the browser in the same conversation (#97).
//
// A row that is not a draft of this account is ErrNoDraft, so a reply can never
// rewrite the threading of a message that arrived from a server.
func (s *Store) SetDraftThreading(ctx context.Context, accountID, messageID int32, inReplyTo, references []string) error {
	inReply, err := json.Marshal(inReplyTo)
	if err != nil {
		return fmt.Errorf("marshal in-reply-to: %w", err)
	}
	refs, err := json.Marshal(references)
	if err != nil {
		return fmt.Errorf("marshal references: %w", err)
	}

	tag, err := s.pool.Exec(ctx, `
		UPDATE message SET in_reply_to = $3, thread_references = $4, updated_at = now()
		 WHERE account_id = $1 AND id = $2
		   AND flags::jsonb @> '["\\Draft"]'::jsonb`,
		accountID, messageID, inReply, refs)
	if err != nil {
		return fmt.Errorf("store threading of draft %d: %w", messageID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoDraft
	}
	return nil
}

// uniqueIDs keeps the first mention of each id, so a chain that named an
// ancestor twice is written once.
func uniqueIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

// Draft reads one draft, body included: the composer reopens with the text the
// person typed, not a copy of it.
func (s *Store) Draft(ctx context.Context, accountID, messageID int32) (Draft, error) {
	var d Draft
	var subject, body *string
	var to, cc []byte
	err := s.pool.QueryRow(ctx, `
		SELECT subject, to_addresses, cc_addresses, body_text
		  FROM message
		 WHERE account_id = $1 AND id = $2 AND flags::jsonb @> '["\\Draft"]'::jsonb`,
		accountID, messageID).Scan(&subject, &to, &cc, &body)
	if err != nil {
		if isNoRows(err) {
			return Draft{}, ErrNoDraft
		}
		return Draft{}, fmt.Errorf("read draft %d: %w", messageID, err)
	}
	d.Subject = textOrEmpty(subject)
	d.Body = textOrEmpty(body)
	d.To = addressesOf(to)
	d.Cc = addressesOf(cc)
	return d, nil
}

// Drafts lists one mailbox's drafts, newest first. The body is not read: the
// list draws the stored preview, so opening the mailbox costs one query, not one
// per row.
func (s *Store) Drafts(ctx context.Context, accountID, mailboxID int32, limit int) ([]DraftRow, error) {
	if limit <= 0 {
		limit = 100
	}
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(subject, ''), to_addresses, COALESCE(preview, '')
		  FROM message
		 WHERE account_id = $1 AND mailbox_id = $2 AND flags::jsonb @> '["\\Draft"]'::jsonb
		 ORDER BY COALESCE(sent_at, created_at) DESC, id DESC
		 LIMIT $3`, accountID, mailboxID, limit)
	if err != nil {
		return nil, fmt.Errorf("list drafts: %w", err)
	}
	defer rows.Close()

	out := make([]DraftRow, 0, limit)
	for rows.Next() {
		var row DraftRow
		var to []byte
		if err := rows.Scan(&row.ID, &row.Subject, &to, &row.Preview); err != nil {
			return nil, err
		}
		row.To = addressesOf(to)
		out = append(out, row)
	}
	return out, rows.Err()
}

// previewOf is the one line the list shows under the subject. It follows the
// stored preview rules, so a draft and an arrived message read the same.
func previewOf(body string) string {
	return mailparse.Preview(body, mailparse.PreviewLength)
}

// nonNilAddresses keeps an empty recipient list as [] rather than null, because
// every reader of the column treats null as "no recipients" and an empty list as
// "none yet"; one of the two is a mistake in a draft.
func nonNilAddresses(list []DraftAddress) []DraftAddress {
	if list == nil {
		return []DraftAddress{}
	}
	return list
}

// addressesOf decodes the stored column. Entries that are not an object with an
// address are dropped: a row written by the IMAP import holds bare strings, and
// a draft read must not fail because of it.
func addressesOf(raw []byte) []DraftAddress {
	if len(raw) == 0 {
		return nil
	}
	var out []DraftAddress
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil
	}
	kept := make([]DraftAddress, 0, len(out))
	for _, a := range out {
		if a.Address == "" {
			continue
		}
		kept = append(kept, a)
	}
	return kept
}

// textOrEmpty dereferences a nullable text column.
func textOrEmpty(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
