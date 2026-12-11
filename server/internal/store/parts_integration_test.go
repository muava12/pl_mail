//go:build integration

package store

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/mailparse"
)

func accountOfMailbox(t *testing.T, s *Store, mailboxID int32) int32 {
	t.Helper()
	var accountID int32
	if err := s.DB().QueryRow(context.Background(),
		`SELECT account_id FROM mailbox WHERE id = $1`, mailboxID).Scan(&accountID); err != nil {
		t.Fatalf("read account of mailbox %d: %v", mailboxID, err)
	}
	return accountID
}

// The frozen schema has no column for bytes: a part row is complete only when its
// file exists and storage_path names it.
func TestSaveMessageStoresPartBytes(t *testing.T) {
	ctx := context.Background()
	s, err := Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()

	s.Blobs = &blob.Store{Dir: t.TempDir()}
	mailbox, _ := fixture(t, s)
	account := accountOfMailbox(t, s, mailbox)

	png := []byte("\x89PNG\r\n\x1a\npart bytes on disk")
	parsed := mailparse.Parsed{
		MessageID:   "t24-parts@test",
		Subject:     "an inline image",
		FromAddress: "sender@example.test",
		Size:        64,
		Parts: []mailparse.Part{{
			ContentType: "image/png",
			Filename:    "logo.png",
			ContentID:   "logo@test",
			Disposition: "inline",
			Size:        len(png),
			Bytes:       png,
		}},
	}

	messageID, err := s.SaveMessage(ctx, mailbox, account, 1, parsed)
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	var partID int32
	var path *string
	var size *int
	if err := s.DB().QueryRow(ctx,
		`SELECT id, storage_path, size FROM message_part WHERE message_id = $1`,
		messageID).Scan(&partID, &path, &size); err != nil {
		t.Fatalf("read part row: %v", err)
	}
	if path == nil || *path == "" {
		t.Fatal("storage_path is empty: the bytes were not kept anywhere the row points at")
	}
	if size == nil || *size != len(png) {
		t.Fatalf("size = %v, want %d", size, len(png))
	}

	stored, err := os.ReadFile(s.Blobs.Dir + "/" + *path)
	if err != nil {
		t.Fatalf("read stored part file: %v", err)
	}
	if !bytes.Equal(stored, png) {
		t.Fatalf("stored bytes = %q, want %q", stored, png)
	}

	part, err := s.PartFileForAccount(ctx, partID, account)
	if err != nil {
		t.Fatalf("part for its own account: %v", err)
	}
	if part.ContentType != "image/png" || part.Filename != "logo.png" {
		t.Fatalf("part = %+v, want image/png logo.png", part)
	}

	// A part on another account is not found, not forbidden.
	other := secondAccount(t, s)
	if _, err := s.PartFileForAccount(ctx, partID, other); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("part on a foreign account: err = %v, want pgx.ErrNoRows", err)
	}

	// A replayed page re-inserts the same part. The bytes are content addressed,
	// so the row still names one file instead of leaving the first behind.
	replayed, err := s.SaveMessage(ctx, mailbox, account, 1, parsed)
	if err != nil {
		t.Fatalf("replay: %v", err)
	}
	var replayPath string
	if err := s.DB().QueryRow(ctx,
		`SELECT storage_path FROM message_part WHERE message_id = $1`, replayed).Scan(&replayPath); err != nil {
		t.Fatalf("read replayed part: %v", err)
	}
	if replayPath != *path {
		t.Fatalf("replay stored %q, first save stored %q", replayPath, *path)
	}
	entries, err := os.ReadDir(s.Blobs.Dir)
	if err != nil {
		t.Fatalf("read blob dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("blob dir holds %d files after a replay, want 1", len(entries))
	}
}

// secondAccount creates one more user with one account, so a test can ask for a
// part that belongs to somebody else.
func secondAccount(t *testing.T, s *Store) int32 {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("second-%d@plmail.test", time.Now().UnixNano())
	var userID, accountID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Second', 'Account', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert second user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap') RETURNING id`,
		email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert second account: %v", err)
	}
	return accountID
}
