// Package blob keeps uploaded message bytes on disk.
//
// The frozen schema stores a path in uploaded_blob, not the bytes: the reference
// writes files under var/uploads and keeps the row for lookup. This package does
// the file half; the row lives in internal/store.
package blob

import (
	"crypto/rand"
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

// Read returns the bytes for a relative path stored earlier.
func (s Store) Read(rel string) ([]byte, error) {
	if rel == "" || filepath.Base(rel) != rel {
		// A stored path that is not a bare name is not something this store wrote.
		return nil, fmt.Errorf("blob: refusing path %q", rel)
	}
	return os.ReadFile(filepath.Join(s.Dir, rel))
}
