package admin

import (
	"fmt"
	"strings"
	"testing"
)

// A ring is the memory this feature costs, so the bound is the claim: whatever a
// storm of log lines does, the process keeps the last capacity lines and no more.
func TestAFloodOfLogLinesKeepsTheBound(t *testing.T) {
	r := NewRing(3)
	for i := 1; i <= 50; i++ {
		if _, err := r.Write([]byte(fmt.Sprintf("line %d\n", i))); err != nil {
			t.Fatalf("write %d: %v", i, err)
		}
	}

	recent := r.Recent(100)
	if len(recent) != 3 {
		t.Fatalf("kept %d lines, want the bound of 3: %v", len(recent), recent)
	}
	// Newest first, so the top of the list is what just happened.
	want := []string{"line 50", "line 49", "line 48"}
	for i, line := range want {
		if recent[i] != line {
			t.Fatalf("line %d is %q, want %q", i, recent[i], line)
		}
	}
	if got := r.Capacity(); got != 3 {
		t.Fatalf("capacity %d, want 3", got)
	}
}

// The logger hands over one line per call, but nothing in io.Writer promises it,
// and a window that stored half a line would show a broken sentence.
func TestOneWriteCanCarrySeveralLines(t *testing.T) {
	r := NewRing(5)
	if _, err := r.Write([]byte("first\nsecond\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	got := strings.Join(r.Recent(5), "|")
	if want := "second|first"; got != want {
		t.Fatalf("lines %q, want %q", got, want)
	}
}

// An empty ring answers an empty list, not a nil one: the screen maps over it.
func TestAnEmptyRingAnswersNoLines(t *testing.T) {
	r := NewRing(0)
	if lines := r.Recent(10); len(lines) != 0 {
		t.Fatalf("empty ring answered %v", lines)
	}
	if got := r.Capacity(); got != DefaultLogCapacity {
		t.Fatalf("capacity %d, want the default %d", got, DefaultLogCapacity)
	}
}
