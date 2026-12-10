package store

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// SaveMessage stores one parsed message and returns its row id.
//
// It is idempotent on (mailbox_id, imap_uid): the unique index
// uniq_message_mailbox_imap_uid turns a replayed page into an update, which is
// what makes the importer safe to restart.
//
// search_vector is NOT written here. The frozen schema fills it with the
// plmail_message_search_vector() trigger, so search behaviour stays the
// reference's, not a second implementation.
func (s *Store) SaveMessage(ctx context.Context, mailboxID, accountID int32, uid uint32, p mailparse.Parsed) (int32, error) {
	to, err := json.Marshal(emptyIfNil(p.To))
	if err != nil {
		return 0, fmt.Errorf("marshal to: %w", err)
	}
	cc, err := json.Marshal(emptyIfNil(p.Cc))
	if err != nil {
		return 0, fmt.Errorf("marshal cc: %w", err)
	}
	refs, err := json.Marshal(emptyIfNil(p.References))
	if err != nil {
		return 0, fmt.Errorf("marshal references: %w", err)
	}
	inReply, err := json.Marshal(emptyIfNil(p.InReplyTo))
	if err != nil {
		return 0, fmt.Errorf("marshal in-reply-to: %w", err)
	}
	headers, err := json.Marshal(p.Headers)
	if err != nil {
		return 0, fmt.Errorf("marshal headers: %w", err)
	}

	var received any
	if !p.Date.IsZero() {
		received = p.Date
	}

	var id int32
	err = s.pool.QueryRow(ctx, `
		INSERT INTO message (
			mailbox_id, account_id, imap_uid, message_id, subject, from_address, from_name,
			to_addresses, cc_addresses, in_reply_to, thread_references, body_text, body_html,
			headers, size, rfc822_size, has_attachments, received_at, sent_at, flags,
			cancelled, created_at, updated_at, synced_at)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$15,$16,$17,$17,
		        '[]'::json,false, now(), now(), now())
		ON CONFLICT (mailbox_id, imap_uid) DO UPDATE SET
			subject = EXCLUDED.subject,
			message_id = EXCLUDED.message_id,
			from_address = EXCLUDED.from_address,
			from_name = EXCLUDED.from_name,
			to_addresses = EXCLUDED.to_addresses,
			cc_addresses = EXCLUDED.cc_addresses,
			body_text = EXCLUDED.body_text,
			body_html = EXCLUDED.body_html,
			headers = EXCLUDED.headers,
			size = EXCLUDED.size,
			rfc822_size = EXCLUDED.rfc822_size,
			has_attachments = EXCLUDED.has_attachments,
			received_at = EXCLUDED.received_at,
			sent_at = EXCLUDED.sent_at,
			updated_at = now(),
			synced_at = now()
		RETURNING id`,
		mailboxID, accountID, uid, nullIfEmpty(p.MessageID), nullIfEmpty(p.Subject),
		nullIfEmpty(p.FromAddress), nullIfEmpty(p.FromName), to, cc, inReply, refs,
		nullIfEmpty(p.Text), nullIfEmpty(p.HTML), headers, p.Size, p.HasAttachments,
		received).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("save message uid %d: %w", uid, err)
	}
	return id, nil
}

// CountMessages is used by the checks to assert an import landed.
func (s *Store) CountMessages(ctx context.Context, mailboxID int32) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM message WHERE mailbox_id = $1`, mailboxID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count messages: %w", err)
	}
	return n, nil
}

// SearchVectorPresent reports how many messages have a filled search_vector,
// which only the trigger can produce.
func (s *Store) SearchVectorPresent(ctx context.Context, mailboxID int32) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM message WHERE mailbox_id = $1 AND search_vector IS NOT NULL`,
		mailboxID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count search vectors: %w", err)
	}
	return n, nil
}

// SearchText runs the reference's own text search over one mailbox and returns
// the matched ids. It exists to prove the trigger's output is queryable.
func (s *Store) SearchText(ctx context.Context, mailboxID int32, query string) ([]int32, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM message
		WHERE mailbox_id = $1
		  AND search_vector @@ websearch_to_tsquery('english', $2)
		ORDER BY id`, mailboxID, query)
	if err != nil {
		return nil, fmt.Errorf("search: %w", err)
	}
	defer rows.Close()
	var ids []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func emptyIfNil(in []string) []string {
	if in == nil {
		return []string{}
	}
	return in
}

func nullIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}
