package throttle

import (
	"testing"
	"time"
)

// clock is a hand-wound clock, so a window can be crossed without waiting for it.
type clock struct{ now time.Time }

func (c *clock) Now() time.Time { return c.now }

func (c *clock) advance(d time.Duration) { c.now = c.now.Add(d) }

// A key is refused only after the cap, the refusal names how long the wall stands,
// and the wall is gone once the oldest attempt has left the window.
func TestGateRefusesAtTheCapAndForgetsAfterTheWindow(t *testing.T) {
	now := &clock{now: time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)}
	g := New(3, 10*time.Minute)
	g.Now = now.Now

	for i := 0; i < 2; i++ {
		g.Record("k", true)
	}
	if _, blocked := g.Blocked("k"); blocked {
		t.Fatal("two attempts of three refused the key")
	}

	g.Record("k", true)
	retry, blocked := g.Blocked("k")
	if !blocked {
		t.Fatal("the third attempt did not refuse the key")
	}
	if retry != 10*time.Minute {
		t.Fatalf("retry hint %v, want the whole window: the oldest attempt was just written", retry)
	}

	// Five minutes on, the wall stands and the hint is the time left.
	now.advance(5 * time.Minute)
	retry, blocked = g.Blocked("k")
	if !blocked {
		t.Fatal("the wall fell over before its window ended")
	}
	if retry != 5*time.Minute {
		t.Fatalf("retry hint %v, want 5m", retry)
	}

	// Ten minutes after the first attempt, that one has left the window and the
	// key may be tried again.
	now.advance(5*time.Minute + time.Second)
	if _, blocked := g.Blocked("k"); blocked {
		t.Fatal("the key is still refused after its window ended")
	}
}

// A right answer clears the row, and a key that keeps being presented while it is
// refused does not grow the table.
func TestGateForgetsOnSuccessAndKeepsItsRowBounded(t *testing.T) {
	g := New(2, time.Minute)

	g.Record("k", true)
	g.Record("k", false)
	if _, blocked := g.Blocked("k"); blocked {
		t.Fatal("a success did not clear the row it cleared")
	}

	for i := 0; i < 50; i++ {
		g.Record("k", true)
	}
	if kept := len(g.failures["k"]); kept > 2 {
		t.Fatalf("the row holds %d attempts, want at most the cap", kept)
	}
	if _, blocked := g.Blocked("k"); !blocked {
		t.Fatal("the key is not refused after 50 attempts")
	}
}
