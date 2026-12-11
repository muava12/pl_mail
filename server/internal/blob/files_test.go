package blob

import (
	"os"
	"path/filepath"
	"testing"
)

func TestPutIsContentAddressedAndReadable(t *testing.T) {
	dir := t.TempDir()
	s := Store{Dir: dir}

	first, err := s.Put([]byte("png bytes"))
	if err != nil {
		t.Fatalf("put: %v", err)
	}
	second, err := s.Put([]byte("png bytes"))
	if err != nil {
		t.Fatalf("put again: %v", err)
	}
	if first != second {
		t.Fatalf("same bytes stored under %q and %q, want one name per content", first, second)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir: %v", err)
	}
	if len(entries) != 1 {
		t.Fatalf("blob dir holds %d files, want 1 after the replay", len(entries))
	}

	got, err := s.Read(first)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if string(got) != "png bytes" {
		t.Fatalf("read = %q, want %q", got, "png bytes")
	}
}

func TestPutRefusesAMissingDirectory(t *testing.T) {
	if _, err := (Store{}).Put([]byte("x")); err == nil {
		t.Fatal("put with no directory configured returned no error")
	}
}

func TestReadRefusesAPathOutsideTheDirectory(t *testing.T) {
	s := Store{Dir: t.TempDir()}
	if err := os.WriteFile(filepath.Join(s.Dir, "inside"), []byte("x"), 0o600); err != nil {
		t.Fatalf("write fixture: %v", err)
	}
	if _, err := s.Read("../inside"); err == nil {
		t.Fatal("read of a path with a separator returned no error")
	}
}
