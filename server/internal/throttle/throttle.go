// Package throttle is one process's table of failed attempts: a key, a window and
// a cap. Two places in this server refuse a guess loop, the encryption screen's
// unlock and the sign-in route, and they refuse it the same way, so they keep the
// same table.
//
// It is in memory on purpose. A shared store would survive a restart and cover
// several instances, which is a separate decision (#176); one process that keeps
// meeting the same wall is what this buys.
package throttle

import (
	"sync"
	"time"
)

// Gate is one process's table of failed attempts, keyed on whatever is being
// guessed at: one person's keyring, one address plus the caller it is guessed from.
type Gate struct {
	mu       sync.Mutex
	failures map[string][]time.Time
	cap      int
	window   time.Duration

	// Now is the clock the window is measured on. Nil means time.Now, and a test
	// sets it so a window does not have to be waited out.
	Now func() time.Time
}

// New builds a gate that refuses a key after limit failed attempts inside window.
func New(limit int, window time.Duration) *Gate {
	return &Gate{failures: map[string][]time.Time{}, cap: limit, window: window}
}

func (g *Gate) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

// Blocked reports whether key has met the cap inside the window, and how long it
// is until the oldest attempt it counts falls out of it. That duration is the retry
// hint a refusal hands the client.
func (g *Gate) Blocked(key string) (retry time.Duration, blocked bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	kept := g.keep(key)
	if len(kept) < g.cap {
		return 0, false
	}
	retry = g.window - g.now().Sub(kept[0])
	if retry < 0 {
		retry = 0
	}
	return retry, true
}

// Record writes one more failed attempt for key, or clears the row when the
// attempt was not a failure: a person who got it right is not the one the wall was
// built for.
//
// The row keeps at most cap attempts, so a key that keeps being presented cannot
// grow the table while it is already refusing.
func (g *Gate) Record(key string, failed bool) {
	g.mu.Lock()
	defer g.mu.Unlock()

	if !failed {
		delete(g.failures, key)
		return
	}
	kept := g.keep(key)
	kept = append(kept, g.now())
	if len(kept) > g.cap {
		kept = kept[len(kept)-g.cap:]
	}
	g.failures[key] = kept
}

// keep drops the attempts that have left the window and writes the row back. The
// caller holds the mutex.
func (g *Gate) keep(key string) []time.Time {
	now := g.now()
	row := g.failures[key]
	kept := row[:0]
	for _, at := range row {
		if now.Sub(at) < g.window {
			kept = append(kept, at)
		}
	}
	if len(kept) == 0 {
		delete(g.failures, key)
	} else {
		g.failures[key] = kept
	}
	return kept
}
