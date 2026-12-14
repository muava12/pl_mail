package store

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// SaveMessage stores one parsed message under the IMAP UID the server gave it
// and returns its row id.
//
// It is idempotent on (mailbox_id, imap_uid): the unique index
// uniq_message_mailbox_imap_uid turns a replayed page into an update, which is
// what makes the importer safe to restart.
//
// search_vector is NOT written here. The frozen schema fills it with the
// plmail_message_search_vector() trigger, so search behaviour stays the
// reference's, not a second implementation.
func (s *Store) SaveMessage(ctx context.Context, mailboxID, accountID int32, uid uint32, p mailparse.Parsed) (int32, error) {
	return s.saveMessage(ctx, mailboxID, accountID, &uid, p)
}

// SaveImportedMessage stores a message a JMAP client uploaded, which has no IMAP
// UID, and returns its row id.
//
// The row is written with imap_uid NULL rather than a number made up here. Two
// reasons, both from the frozen schema. The folder the message lands in belongs to
// a server that never assigned it a UID, so a number invented for it would be
// handed out again to a real message that server later delivers, and the upsert on
// (mailbox_id, imap_uid) would then overwrite one of the two. And NULL is already
// how the schema says "this folder holds the message, nothing numbered it":
// MoveMessage inserts exactly that into message_location. PostgreSQL treats NULLs
// as distinct in a unique index, so a second import into the same mailbox stores a
// second message instead of replacing the first.
//
// A client that retries an import therefore ends up with a copy. That is the
// honest answer: Email/import has no idempotency key, and losing a message to a
// guess is worse than keeping two.
func (s *Store) SaveImportedMessage(ctx context.Context, mailboxID, accountID int32, p mailparse.Parsed) (int32, error) {
	return s.saveMessage(ctx, mailboxID, accountID, nil, p)
}

// saveMessage is the one insert both writers use. A nil uid is stored as NULL.
func (s *Store) saveMessage(ctx context.Context, mailboxID, accountID int32, uid *uint32, p mailparse.Parsed) (int32, error) {
	p = normalizeUTF8(p)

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

	// A message a client imported has no UID in the folder, and NULL is how the
	// column says so.
	var uidValue any
	uidLabel := "none"
	if uid != nil {
		uidValue = *uid
		uidLabel = fmt.Sprintf("%d", *uid)
	}

	// preview and preview_key are nullable in the frozen schema (server/db/
	// schema.sql:2314-2315), and a message with no body has neither. Writing the
	// zero key instead of NULL would claim a preview was made under rules that
	// produced nothing.
	var preview any
	if p.Preview != "" {
		preview = p.Preview
	}
	var previewKey any
	if p.PreviewKey != 0 {
		previewKey = p.PreviewKey
	}

	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return 0, fmt.Errorf("begin: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var id int32
	err = tx.QueryRow(ctx, `
		INSERT INTO message (
			mailbox_id, account_id, imap_uid, message_id, subject, from_address, from_name,
			to_addresses, cc_addresses, in_reply_to, thread_references, body_text, body_html,
			body_html_safe, preview, preview_key, headers, size, rfc822_size, has_attachments,
			received_at, sent_at, flags, cancelled, created_at, updated_at, synced_at,
			crypto, signature_state, signer)
		VALUES ($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$18,$19,$20,
		        $20,'[]'::json,false, now(), now(), now(), $21,$22,$23)
		ON CONFLICT (mailbox_id, imap_uid) DO UPDATE SET
			subject = EXCLUDED.subject,
			message_id = EXCLUDED.message_id,
			from_address = EXCLUDED.from_address,
			from_name = EXCLUDED.from_name,
			to_addresses = EXCLUDED.to_addresses,
			cc_addresses = EXCLUDED.cc_addresses,
			body_text = EXCLUDED.body_text,
			body_html = EXCLUDED.body_html,
			body_html_safe = EXCLUDED.body_html_safe,
			-- A replay recomputes the preview from the same body under the same
			-- rules, so the newest one wins; the reference only skips the work when
			-- the stored key still matches (ThreadRows.php:371-376).
			preview = EXCLUDED.preview,
			preview_key = EXCLUDED.preview_key,
			headers = EXCLUDED.headers,
			size = EXCLUDED.size,
			rfc822_size = EXCLUDED.rfc822_size,
			has_attachments = EXCLUDED.has_attachments,
			received_at = EXCLUDED.received_at,
			sent_at = EXCLUDED.sent_at,
			-- The check is re-run on a replay like the preview is: the keys the
			-- person holds may have changed since the first pass, and a message is
			-- not the richer for keeping a stale verdict.
			crypto = EXCLUDED.crypto,
			signature_state = EXCLUDED.signature_state,
			signer = EXCLUDED.signer,
			updated_at = now(),
			synced_at = now()
		RETURNING id`,
		mailboxID, accountID, uidValue, nullIfEmpty(p.MessageID), nullIfEmpty(p.Subject),
		nullIfEmpty(p.FromAddress), nullIfEmpty(p.FromName), to, cc, inReply, refs,
		nullIfEmpty(p.Text), nullIfEmpty(p.HTML), nullIfEmpty(p.BodyHTMLSafe),
		preview, previewKey, headers, p.Size, p.HasAttachments, received,
		nullIfEmpty(p.Crypto), nullIfEmpty(p.SignatureState), nullIfEmpty(p.Signer)).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("save message uid %s: %w", uidLabel, err)
	}

	// Parts have no natural key, so a replayed page replaces them wholesale. The
	// row is only complete after this delete, so it runs in the same transaction
	// as the message upsert.
	if _, err := tx.Exec(ctx, `DELETE FROM message_part WHERE message_id = $1`, id); err != nil {
		return 0, fmt.Errorf("clear parts: %w", err)
	}
	for _, part := range p.Parts {
		// The bytes go to disk before the row that points at them, in the same
		// transaction: a row without a file is a part the client can never open.
		var storedPath any
		size := part.Size
		if len(part.Bytes) > 0 && s.Blobs != nil {
			rel, err := s.Blobs.Put(part.Bytes)
			if err != nil {
				return 0, fmt.Errorf("store part %s: %w", part.ContentType, err)
			}
			storedPath = rel
			size = len(part.Bytes)
		}
		if _, err := tx.Exec(ctx, `
			INSERT INTO message_part (message_id, content_type, filename, content_id,
			                          disposition, size, storage_path, is_inline)
			VALUES ($1,$2,$3,$4,$5,$6,$7,$8)`,
			id, part.ContentType, nullIfEmpty(part.Filename), nullIfEmpty(part.ContentID),
			part.Disposition, size, storedPath, part.Disposition == "inline"); err != nil {
			return 0, fmt.Errorf("insert part %s: %w", part.ContentType, err)
		}
	}

	// One location per (mailbox, uid): the same message can sit in several folders.
	if _, err := tx.Exec(ctx, `
		INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
		VALUES ($1,$2,$3,'[]'::json)
		ON CONFLICT (mailbox_id, imap_uid) DO UPDATE SET message_id = EXCLUDED.message_id`,
		mailboxID, uidValue, id); err != nil {
		return 0, fmt.Errorf("save location: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return 0, fmt.Errorf("commit message uid %s: %w", uidLabel, err)
	}
	// Counters live on the mailbox row, so Mailbox/get does not aggregate the
	// table on every request. Recomputed after the message is visible.
	if err := s.RefreshMailboxCounts(ctx, mailboxID); err != nil {
		return 0, err
	}
	return id, nil
}

// BodyHTMLSafe returns the sanitised HTML stored for one message, empty when the
// sanitiser produced nothing.
func (s *Store) BodyHTMLSafe(ctx context.Context, mailboxID int32, uid uint32) (string, error) {
	var safe string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(body_html_safe, '') FROM message
		WHERE mailbox_id = $1 AND imap_uid = $2`, mailboxID, uid).Scan(&safe)
	if err != nil {
		return "", fmt.Errorf("read body_html_safe uid %d: %w", uid, err)
	}
	return safe, nil
}

// CountParts reports the part rows stored for one mailbox, so a check can assert
// a multipart message produced them.
func (s *Store) CountParts(ctx context.Context, mailboxID int32) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM message_part p
		JOIN message m ON m.id = p.message_id
		WHERE m.mailbox_id = $1`, mailboxID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count parts: %w", err)
	}
	return n, nil
}

// CountLocations reports the message_location rows for one mailbox.
func (s *Store) CountLocations(ctx context.Context, mailboxID int32) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx,
		`SELECT count(*) FROM message_location WHERE mailbox_id = $1`, mailboxID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count locations: %w", err)
	}
	return n, nil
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

// PartIDs maps a message's content ids to their part ids. The reference resolves
// cid: references only after the parts exist, because the attachment route needs
// a part id (MailBodySanitizer.php:281-316).
func (s *Store) PartIDs(ctx context.Context, messageID int32) (map[string]int64, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, content_id FROM message_part
		WHERE message_id = $1 AND content_id IS NOT NULL AND content_id <> ''`, messageID)
	if err != nil {
		return nil, fmt.Errorf("read part ids: %w", err)
	}
	defer rows.Close()

	out := map[string]int64{}
	for rows.Next() {
		var id int64
		var contentID string
		if err := rows.Scan(&id, &contentID); err != nil {
			return nil, err
		}
		out[strings.ToLower(strings.Trim(contentID, "<>"))] = id
	}
	return out, rows.Err()
}

// SetBodyHTMLSafe stores the sanitised body once the parts are known.
func (s *Store) SetBodyHTMLSafe(ctx context.Context, messageID int32, safe string) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE message SET body_html_safe = $2, updated_at = now() WHERE id = $1`,
		messageID, nullIfEmpty(safe))
	if err != nil {
		return fmt.Errorf("set body_html_safe: %w", err)
	}
	return nil
}

// PartFile is one stored part, as the download routes need it: where the bytes
// are, what to call them, and which type to answer with.
type PartFile struct {
	StoragePath string
	ContentType string
	Filename    string
	Disposition string
}

// PartFileForAccount returns one part, but only when the message it belongs to
// is on accountID.
//
// The account is the check, not the id. A part id is a small integer, so a
// client that guesses one must not learn whether it exists on somebody else's
// account: an out-of-scope part comes back as "no row" (pgx.ErrNoRows), which the
// route answers as 404, the same as a part that does not exist.
func (s *Store) PartFileForAccount(ctx context.Context, partID, accountID int32) (PartFile, error) {
	var f PartFile
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(p.storage_path, ''), p.content_type,
		       COALESCE(p.filename, ''), p.disposition
		FROM message_part p
		JOIN message m ON m.id = p.message_id
		WHERE p.id = $1 AND m.account_id = $2`, partID, accountID).
		Scan(&f.StoragePath, &f.ContentType, &f.Filename, &f.Disposition)
	if err != nil {
		return f, fmt.Errorf("part %d on account %d: %w", partID, accountID, err)
	}
	return f, nil
}
