// Package blob keeps uploaded message bytes on disk.
//
// The frozen schema stores a path in uploaded_blob, not the bytes: the reference
// writes files under var/uploads and keeps the row for lookup. This package does
// the file half; the row lives in internal/store.
package blob

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
)

// Store writes uploads into one directory.
type Store struct{ Dir string }

// Save writes the bytes under a random name and returns the relative path.
func (s Store) Save(data []byte) (string, error) {
	if s.Dir == "" {
		return "", fmt.Errorf("blob: no directory configured")
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", fmt.Errorf("blob: create dir: %w", err)
	}
	var name [16]byte
	if _, err := rand.Read(name[:]); err != nil {
		return "", err
	}
	rel := hex.EncodeToString(name[:])
	if err := os.WriteFile(filepath.Join(s.Dir, rel), data, 0o600); err != nil {
		return "", fmt.Errorf("blob: write: %w", err)
	}
	return rel, nil
}

// Put writes the bytes under a name taken from their SHA-256 and returns it.
//
// Message parts use this, not Save. A replayed import deletes and re-inserts the
// same part rows, so a random name would leave the previous file behind on every
// replay and no row would ever point at it again. The digest is the same for the
// same bytes, so a replay overwrites the file its row already names.
func (s Store) Put(data []byte) (string, error) {
	if s.Dir == "" {
		return "", fmt.Errorf("blob: no directory configured")
	}
	if err := os.MkdirAll(s.Dir, 0o755); err != nil {
		return "", fmt.Errorf("blob: create dir: %w", err)
	}
	sum := sha256.Sum256(data)
	rel := hex.EncodeToString(sum[:])
	if err := os.WriteFile(filepath.Join(s.Dir, rel), data, 0o600); err != nil {
		return "", fmt.Errorf("blob: write: %w", err)
	}
	return rel, nil
}

// Read returns the bytes for a relative path stored earlier.
func (s Store) Read(rel string) ([]byte, error) {
	if rel == "" || filepath.Base(rel) != rel {
		// A stored path that is not a bare name is not something this store wrote.
		return nil, fmt.Errorf("blob: refusing path %q", rel)
	}
	return os.ReadFile(filepath.Join(s.Dir, rel))
}
