package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/jackc/pgx/v5"
)

// The three questions an operator asks without a shell are read here now (#173):
// what the send queue is holding, and whether a session's user is an operator.
// internal/admin keeps the screens and the session rules, and holds no SQL.
//
// Every one of them decides the same thing first: the session's user carries
// ROLE_ADMIN in the "user".roles column. That column is the reference's role list
// (Symfony's security.yaml), it is part of the frozen schema, and this port writes
// only ["ROLE_USER"] when it creates the first user, so no admin exists until
// someone sets the role in the database.

// RoleAdmin is the role that opens the operator screens. It is spelled the way
// the reference's ROLE_ADMIN is, and matched case-insensitively for the same
// reason the reference does not care: the column is data an operator edits by
// hand.
const RoleAdmin = "ROLE_ADMIN"

// credentialSource is the one read the role check needs from a caller that holds
// the pool rather than a *Store. internal/ai keeps its settings behind a
// pool-shaped source, so it reads the same statement through this.
type credentialSource interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// UserCredential answers both questions one operator request asks of the user
// row: do the roles open this screen, and is the session still the one this
// password minted. One query, because both refusals belong to the same request.
func (s *Store) UserCredential(ctx context.Context, userID int32) (admin bool, passwordHash string, err error) {
	return UserCredential(ctx, s.pool, userID)
}

// UserCredential is the same read for a caller that holds a pool, which is how
// internal/ai asks it: that package's source is *pgxpool.Pool, not a *Store. The
// role rule therefore lives in one place, exactly as it did when internal/admin
// answered both screens.
//
// The role list is JSON rather than a joined table, so it is read as text and
// parsed here: a cast to jsonb in SQL would make the query depend on an operator
// comparison the schema does not guarantee.
func UserCredential(ctx context.Context, src credentialSource, userID int32) (admin bool, passwordHash string, err error) {
	var (
		raw  []byte
		hash string
	)
	err = src.QueryRow(ctx, `
		SELECT roles::text, password FROM "user" WHERE id = $1 AND deleted_at IS NULL`, userID).
		Scan(&raw, &hash)
	if errors.Is(err, pgx.ErrNoRows) {
		return false, "", ErrNoUser
	}
	if err != nil {
		return false, "", fmt.Errorf("load roles: %w", err)
	}

	var roles []string
	if err := json.Unmarshal(raw, &roles); err != nil {
		// An unreadable list is not an admin. It is also not this request's
		// failure: a row written by another tool must not break the screen.
		return false, hash, nil
	}
	for _, role := range roles {
		if strings.EqualFold(role, RoleAdmin) {
			return true, hash, nil
		}
	}
	return false, hash, nil
}

// QueueRow is one send request an operator may need to act on.
type QueueRow struct {
	MessageID int32  `json:"messageId"`
	Account   string `json:"account"`
	Subject   string `json:"subject"`
	// SendFailure is the short code the worker stored (varchar(20)), empty when
	// the row has never failed. It is the word an operator acts on: credential
	// means APP_ENCRYPTION_KEY, no_server means the account has no SMTP host.
	SendFailure  string `json:"sendFailure"`
	SendFailedAt string `json:"sendFailedAt"`
	DueAt        string `json:"dueAt"`
}

// Queue is the depth of the send queue and the rows at its head.
type Queue struct {
	// Pending counts every send request the worker may still take.
	Pending int `json:"pending"`
	// Failed counts the pending rows that carry a failure code, so an operator
	// sees how much of the queue is retrying against a known error.
	Failed int `json:"failed"`
	// OldestPendingSeconds is the age of the send request that has been waiting
	// longest. Zero when the queue is empty.
	OldestPendingSeconds int `json:"oldestPendingSeconds"`
	// Rows is the head of the queue, oldest due first, limit at most.
	Rows []QueueRow `json:"rows"`
}

// queuePredicate is the row set the worker may take, spelled the same way as
// PendingSubmissions. It is repeated here because this view also reads the
// failure columns that query does not select; if the two ever disagree, the queue
// view is what lies, so they are kept side by side in one comment.
const queuePredicate = `
	FROM message m JOIN account a ON a.id = m.account_id
	WHERE m.submission_send_at IS NOT NULL
	  AND m.submission_send_at <= now()
	  AND m.submission_cancelled_at IS NULL
	  AND m.provider_accepted_at IS NULL`

// LoadQueue reads the queue's depth and the rows at its head in two queries: a
// count over the whole set, and the head of the queue, limit rows at most.
func (s *Store) LoadQueue(ctx context.Context, limit int) (Queue, error) {
	out := Queue{Rows: []QueueRow{}}

	err := s.pool.QueryRow(ctx, `
		SELECT count(*),
		       count(*) FILTER (WHERE m.send_failure IS NOT NULL),
		       COALESCE(EXTRACT(EPOCH FROM (now() - min(m.submission_send_at)))::int, 0)`+
		queuePredicate).Scan(&out.Pending, &out.Failed, &out.OldestPendingSeconds)
	if err != nil {
		return Queue{}, fmt.Errorf("queue depth: %w", err)
	}

	rows, err := s.pool.Query(ctx, `
		SELECT m.id, COALESCE(a.email, a.username), COALESCE(m.subject, ''),
		       COALESCE(m.send_failure, ''),
		       COALESCE(to_char(m.send_failed_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), ''),
		       COALESCE(to_char(m.submission_send_at, 'YYYY-MM-DD"T"HH24:MI:SS"Z"'), '')`+
		queuePredicate+`
		ORDER BY m.submission_send_at, m.id
		LIMIT $1`, limit)
	if err != nil {
		return Queue{}, fmt.Errorf("queue rows: %w", err)
	}
	defer rows.Close()

	for rows.Next() {
		var row QueueRow
		if err := rows.Scan(&row.MessageID, &row.Account, &row.Subject,
			&row.SendFailure, &row.SendFailedAt, &row.DueAt); err != nil {
			return Queue{}, err
		}
		out.Rows = append(out.Rows, row)
	}
	if err := rows.Err(); err != nil {
		return Queue{}, fmt.Errorf("queue rows: %w", err)
	}
	return out, nil
}
