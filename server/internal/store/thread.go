package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

// ThreadingMethod values, matching the reference's enum names so a dump from the
// PHP server reads the same way.
const (
	ThreadByReferences = "references"
	ThreadBySubject    = "subject"
)

// replyPrefixes are the reply markers stripped before comparing subjects. The
// reference carries twelve languages; these are the ones its fixtures use plus
// the CJK forms.
var replyPrefixes = []string{"re:", "fwd:", "fw:", "aw:", "sv:", "vs:", "antw:", "tr:", "rif:", "res:", "enc:", "回复:", "转发:"}

// NormalizeSubject reduces a subject to the string threads are grouped by.
func NormalizeSubject(subject string) string {
	s := strings.ToLower(strings.TrimSpace(subject))
	for changed := true; changed; {
		changed = false
		for _, p := range replyPrefixes {
			if strings.HasPrefix(s, p) {
				s = strings.TrimSpace(strings.TrimPrefix(s, p))
				changed = true
			}
		}
	}
	return strings.Join(strings.Fields(s), " ")
}

// ThreadMessage assigns one stored message to a thread and refreshes the thread's
// counters. It follows the reference's order: message ids from References and
// In-Reply-To first, then the normalised subject.
//
// It is idempotent: calling it twice leaves the same thread id and the same
// aggregates, which is what lets the importer replay a page.
func (s *Store) ThreadMessage(ctx context.Context, messageID int32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin thread: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var (
		accountID     int32
		subject       *string
		msgID         *string
		refsJSON      []byte
		inReplyJSON   []byte
		existingThred *int32
	)
	if err := tx.QueryRow(ctx, `
		SELECT account_id, subject, message_id, thread_references, in_reply_to, thread_id
		FROM message WHERE id = $1`, messageID).Scan(
		&accountID, &subject, &msgID, &refsJSON, &inReplyJSON, &existingThred); err != nil {
		return fmt.Errorf("load message %d: %w", messageID, err)
	}

	subjectText := ""
	if subject != nil {
		subjectText = *subject
	}
	normalized := NormalizeSubject(subjectText)

	// A thread anchored by a Message-ID is referenced; one with no id at all can
	// only ever be grouped by subject.
	method := ThreadByReferences
	if msgID == nil || *msgID == "" {
		method = ThreadBySubject
	}

	// 1. References and In-Reply-To name a message id, not a thread id.
	candidates := append(idsOf(refsJSON), idsOf(inReplyJSON)...)
	threadID := int32(0)
	joinedByReferences := false
	if existingThred != nil && *existingThred != 0 {
		threadID = *existingThred
	}
	if threadID == 0 && len(candidates) > 0 {
		err := tx.QueryRow(ctx, `
			SELECT thread_id FROM message
			WHERE account_id = $1 AND thread_id IS NOT NULL
			  AND message_id = ANY($2)
			ORDER BY received_at NULLS LAST
			LIMIT 1`, accountID, candidates).Scan(&threadID)
		if err != nil && !isNoRows(err) {
			return fmt.Errorf("resolve references: %w", err)
		}
		if threadID != 0 {
			joinedByReferences = true
		}
	}

	// 2. Same normalised subject in the same account.
	if threadID == 0 && normalized != "" {
		err := tx.QueryRow(ctx, `
			SELECT id FROM message_thread
			WHERE account_id = $1 AND normalized_subject = $2
			ORDER BY last_message_at DESC NULLS LAST
			LIMIT 1`, accountID, normalized).Scan(&threadID)
		if err != nil && !isNoRows(err) {
			return fmt.Errorf("resolve subject: %w", err)
		}
	}

	if threadID == 0 {
		err := tx.QueryRow(ctx, `
			INSERT INTO message_thread
				(account_id, subject, normalized_subject, threading_method,
				 message_count, unread_count, attachment_count, last_message_at)
			VALUES ($1,$2,$3,$4,0,0,0,NULL)
			RETURNING id`, accountID, nullIfEmpty(subjectText), normalized, method).Scan(&threadID)
		if err != nil {
			return fmt.Errorf("create thread: %w", err)
		}
	}

	if _, err := tx.Exec(ctx, `UPDATE message SET thread_id = $2 WHERE id = $1`, messageID, threadID); err != nil {
		return fmt.Errorf("assign thread: %w", err)
	}

	// Aggregates are recomputed from the messages, never incremented: a replayed
	// page must not inflate them.
	if _, err := tx.Exec(ctx, `
		UPDATE message_thread t SET
			threading_method = CASE WHEN $2 THEN 'references' ELSE t.threading_method END,
			message_count = (SELECT count(*) FROM message m WHERE m.thread_id = t.id),
			unread_count = (SELECT count(*) FROM message m WHERE m.thread_id = t.id AND m.seen_at IS NULL),
			attachment_count = (SELECT count(*) FROM message m WHERE m.thread_id = t.id AND m.has_attachments),
			last_message_at = (SELECT max(m.received_at) FROM message m WHERE m.thread_id = t.id),
			subject = COALESCE(t.subject, (SELECT m.subject FROM message m WHERE m.thread_id = t.id
			                              ORDER BY m.received_at NULLS LAST LIMIT 1))
		WHERE t.id = $1`, threadID, joinedByReferences); err != nil {
		return fmt.Errorf("refresh thread: %w", err)
	}

	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit thread: %w", err)
	}
	return nil
}

// ThreadSummary is what a Thread/get reader needs first.
type ThreadSummary struct {
	ID            int32
	Subject       string
	MessageCount  int
	UnreadCount   int
	LastMessageAt time.Time
	Method        string
}

// Threads lists the threads of one account, newest first.
func (s *Store) Threads(ctx context.Context, accountID int32) ([]ThreadSummary, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(subject, ''), message_count, unread_count,
		       COALESCE(last_message_at, to_timestamp(0)), threading_method
		FROM message_thread
		WHERE account_id = $1
		ORDER BY last_message_at DESC NULLS LAST, id DESC`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list threads: %w", err)
	}
	defer rows.Close()

	var out []ThreadSummary
	for rows.Next() {
		var t ThreadSummary
		if err := rows.Scan(&t.ID, &t.Subject, &t.MessageCount, &t.UnreadCount,
			&t.LastMessageAt, &t.Method); err != nil {
			return nil, err
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

func isNoRows(err error) bool { return errors.Is(err, pgx.ErrNoRows) }

func idsOf(raw []byte) []string {
	if len(raw) == 0 {
		return nil
	}
	var ids []string
	if err := json.Unmarshal(raw, &ids); err != nil {
		return nil
	}
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(strings.Trim(id, "<>")); id != "" {
			out = append(out, id)
		}
	}
	return out
}
