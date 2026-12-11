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

// UploadedBlob looks one up by id.
func (s *Store) UploadedBlob(ctx context.Context, id int32) (path, contentType string, size int, err error) {
	err = s.pool.QueryRow(ctx, `
		SELECT path, content_type, size FROM uploaded_blob WHERE id = $1`, id).
		Scan(&path, &contentType, &size)
	if err != nil {
		return "", "", 0, fmt.Errorf("uploaded blob %d: %w", id, err)
	}
	return path, contentType, size, nil
}

// UploadedBlobForAccount is UploadedBlob, but only for an upload on accountID.
//
// A download names its blob by id, and an id is a small integer, so the owner is
// part of the query rather than a check afterwards: another account's upload is
// reported as missing (pgx.ErrNoRows) and the route answers 404.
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
