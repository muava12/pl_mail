package store

import (
	"context"
	"fmt"
)

// SaveUploadedBlob records one uploaded file. The bytes are on disk; the row is
// what a client's blobId resolves through.
func (s *Store) SaveUploadedBlob(ctx context.Context, accountID int32, path, contentType string, size int) (int32, error) {
	var id int32
	if err := s.pool.QueryRow(ctx, `
		INSERT INTO uploaded_blob (path, content_type, size, created_at, updated_at, account_id)
		VALUES ($1, $2, $3, now(), now(), $4) RETURNING id`,
		path, contentType, size, accountID).Scan(&id); err != nil {
		return 0, fmt.Errorf("save uploaded blob: %w", err)
	}
	return id, nil
}

// UploadedBlobForAccount looks one up by id, but only for an upload on accountID.
//
// A download names its blob by id, and an id is a small integer, so the owner
// belongs in the query rather than in a check afterwards: this is the only read
// of an upload this package offers, and another account's upload comes back as
// missing (pgx.ErrNoRows), which the route answers 404. There is no unscoped
// lookup to reach for by accident.
func (s *Store) UploadedBlobForAccount(ctx context.Context, id, accountID int32) (path, contentType string, size int, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT path, content_type, size FROM uploaded_blob
		WHERE id = $1 AND account_id = $2`, id, accountID).
		Scan(&path, &contentType, &size)
	if err != nil {
		return "", "", 0, fmt.Errorf("uploaded blob %d on account %d: %w", id, accountID, err)
	}
	return path, contentType, size, nil
}
