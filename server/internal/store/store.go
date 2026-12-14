// Package store is the Postgres layer of the port.
//
// It reads and writes the frozen schema (see server/db/schema.sql): the same
// tables, columns, triggers and indexes the PHP reference uses. It never creates
// tables. The mailbox row itself is the sync ledger, exactly as it is in the
// reference, so a crash resumes from what the database already recorded.
package store

import (
	"context"
	"errors"
	"fmt"
	"os"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/blob"
)

// ErrBusy means another worker holds the sync claim for this mailbox.
var ErrBusy = errors.New("mailbox is claimed by another worker")

// SyncLockClass is the advisory-lock class for sync claims. Two-int advisory
// locks keep this namespace clear of the reference's migration lock and of any
// other user of pg_advisory_lock in the same database.
const SyncLockClass int32 = 8301

// Store wraps a pgx pool.
type Store struct {
	pool *pgxpool.Pool

	// Blobs is where message part bytes are written. The frozen schema keeps a
	// path and a size on message_part, never the bytes, so a part row is complete
	// only once its file exists. Nil leaves storage_path empty: every caller of
	// SaveMessage still works, and the download routes answer 404 for a part with
	// no path rather than serving nothing. The server always sets it; a test that
	// checks part bytes sets it to a temporary directory.
	Blobs *blob.Store
}

// Open connects and verifies the database answers.
func Open(ctx context.Context, dsn string) (*Store, error) {
	if dsn == "" {
		dsn = os.Getenv("DATABASE_URL")
	}
	if dsn == "" {
		return nil, errors.New("no DSN: pass one or set DATABASE_URL")
	}
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		return nil, fmt.Errorf("open pool: %w", err)
	}
	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping: %w", err)
	}
	return New(pool), nil
}

// New binds a pool the caller already opened. Open is the way the server gets one;
// this is for a caller that holds its own pool, and for a test that points at a
// schema of its own.
func New(pool *pgxpool.Pool) *Store { return &Store{pool: pool} }

func (s *Store) Close() { s.pool.Close() }

// DB exposes the pool for callers that need raw SQL: tests, fixtures and later
// the admin queries that read the frozen schema directly.
func (s *Store) DB() *pgxpool.Pool { return s.pool }

// Ping is the readiness probe the server answers /healthz with once it is wired.
func (s *Store) Ping(ctx context.Context) error { return s.pool.Ping(ctx) }

// SchemaFacts summarises the frozen schema, for the dbping subcommand and for
// the check script: table count and installed extensions.
type SchemaFacts struct {
	Tables     int
	Extensions []string
}

func (s *Store) SchemaFacts(ctx context.Context) (SchemaFacts, error) {
	var f SchemaFacts
	err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`).Scan(&f.Tables)
	if err != nil {
		return f, fmt.Errorf("count tables: %w", err)
	}
	rows, err := s.pool.Query(ctx, `
		SELECT extname FROM pg_extension WHERE extname <> 'plpgsql' ORDER BY extname`)
	if err != nil {
		return f, fmt.Errorf("list extensions: %w", err)
	}
	defer rows.Close()
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return f, err
		}
		f.Extensions = append(f.Extensions, name)
	}
	return f, rows.Err()
}

// Ledger is the per-mailbox sync state. Every field maps to a column on
// `mailbox`; nullable columns are read through COALESCE so callers see zeros.
type Ledger struct {
	MailboxID         int32
	AccountID         int32
	UIDValidity       int64
	LastSeenUID       int32
	ImportFloorUID    int32
	ImportTotal       int32
	ImportRemaining   int32
	FailedUID         int32
	FailedUIDAttempts int32
	IsSyncEnabled     bool
}

// Ledger reads the sync state of one mailbox.
func (s *Store) Ledger(ctx context.Context, mailboxID int32) (Ledger, error) {
	var l Ledger
	l.MailboxID = mailboxID
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(uid_validity, 0), COALESCE(last_seen_uid, 0),
		       COALESCE(import_floor_uid, 0), COALESCE(import_total, 0),
		       COALESCE(import_remaining, 0), COALESCE(failed_uid, 0),
		       failed_uid_attempts, is_sync_enabled, account_id
		FROM mailbox WHERE id = $1`, mailboxID).Scan(
		&l.UIDValidity, &l.LastSeenUID, &l.ImportFloorUID, &l.ImportTotal,
		&l.ImportRemaining, &l.FailedUID, &l.FailedUIDAttempts, &l.IsSyncEnabled,
		&l.AccountID)
	if errors.Is(err, pgx.ErrNoRows) {
		return l, fmt.Errorf("mailbox %d: %w", mailboxID, pgx.ErrNoRows)
	}
	if err != nil {
		return l, fmt.Errorf("read ledger: %w", err)
	}
	return l, nil
}

// BeginImport records the paged first import: start at floorUID and walk down.
// It is idempotent for the same UIDVALIDITY, because a crash may replay it.
func (s *Store) BeginImport(ctx context.Context, mailboxID int32, uidValidity int64, floorUID, total int32) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mailbox
		SET uid_validity = $2, import_floor_uid = $3, import_total = $4,
		    import_remaining = $4, import_page_attempts = 0, updated_at = now()
		WHERE id = $1`, mailboxID, uidValidity, floorUID, total)
	if err != nil {
		return fmt.Errorf("begin import: %w", err)
	}
	if tag.RowsAffected() == 0 {
		return fmt.Errorf("begin import: mailbox %d not found", mailboxID)
	}
	return nil
}

// AdvanceImport commits one page: the floor drops to floorUID, and lastSeenUID
// rises to the highest UID the page proved stored. Both only move in their safe
// direction, so a replayed page can neither rewind last seen nor claim a gap.
// Importing downward, the page's highest UID is its first element, not the floor.
func (s *Store) AdvanceImport(ctx context.Context, mailboxID, floorUID, highestStored, remaining int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE mailbox
		SET import_floor_uid = $2,
		    last_seen_uid = GREATEST(COALESCE(last_seen_uid, 0), $3),
		    import_remaining = $4, import_page_attempts = 0, updated_at = now()
		WHERE id = $1`, mailboxID, floorUID, highestStored, remaining)
	if err != nil {
		return fmt.Errorf("advance import: %w", err)
	}
	return nil
}

// FinishImport clears the import bookkeeping once the floor is reached.
func (s *Store) FinishImport(ctx context.Context, mailboxID int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE mailbox
		SET import_floor_uid = NULL, import_total = NULL, import_remaining = NULL,
		    import_page_attempts = 0, swept_at = now(), updated_at = now()
		WHERE id = $1`, mailboxID)
	if err != nil {
		return fmt.Errorf("finish import: %w", err)
	}
	return nil
}

// ResetSync forgets where the mailbox was: every UID it holds is stale. It keeps
// the row, its labels and its counters for everything else.
func (s *Store) ResetSync(ctx context.Context, mailboxID int32) error {
	_, err := s.pool.Exec(ctx, `
		UPDATE mailbox
		SET uid_validity = NULL, last_seen_uid = NULL, import_floor_uid = NULL,
		    import_total = NULL, import_remaining = NULL, import_page_attempts = 0,
		    swept_at = NULL, updated_at = now()
		WHERE id = $1`, mailboxID)
	if err != nil {
		return fmt.Errorf("reset sync: %w", err)
	}
	return nil
}

// Claim is a held advisory lock. Release it, or lose the connection and Postgres
// drops it for you, which is why a crashed worker does not block the mailbox.
type Claim struct {
	conn *pgxpool.Conn
	id   int32
}

// ClaimMailbox takes the sync claim for one mailbox without blocking.
func (s *Store) ClaimMailbox(ctx context.Context, mailboxID int32) (*Claim, error) {
	conn, err := s.pool.Acquire(ctx)
	if err != nil {
		return nil, fmt.Errorf("acquire conn: %w", err)
	}
	var ok bool
	if err := conn.QueryRow(ctx, `SELECT pg_try_advisory_lock($1, $2)`, SyncLockClass, mailboxID).Scan(&ok); err != nil {
		conn.Release()
		return nil, fmt.Errorf("claim mailbox: %w", err)
	}
	if !ok {
		conn.Release()
		return nil, ErrBusy
	}
	return &Claim{conn: conn, id: mailboxID}, nil
}

// Release unlocks and returns the connection.
func (c *Claim) Release(ctx context.Context) {
	if c == nil || c.conn == nil {
		return
	}
	_, _ = c.conn.Exec(ctx, `SELECT pg_advisory_unlock($1, $2)`, SyncLockClass, c.id)
	c.conn.Release()
	c.conn = nil
}
