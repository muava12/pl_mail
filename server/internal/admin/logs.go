package admin

import (
	"strings"
	"sync"
)

// DefaultLogCapacity is how many log lines the ring keeps. The server writes a
// line per failed send and per queue error, so a hundred and fifty is several
// hours of ordinary trouble and a few seconds of a storm; the point of the bound
// is that a storm costs a fixed amount of memory (#32).
const DefaultLogCapacity = 200

// Ring is a bounded in-memory copy of the server's log output, so an operator can
// read today's errors from the browser instead of a shell.
//
// It is in memory and nothing else: a restart empties it, and the lines are not
// written anywhere they were not already going. The process log stays the
// record; this ring is the window onto it.
//
// It is an io.Writer for log.SetOutput, and it is safe for concurrent use because
// Go writes one logger's lines from every handler goroutine.
type Ring struct {
	mu    sync.Mutex
	max   int
	lines []string // oldest first, so the newest line is the last one
}

// NewRing builds a ring that keeps at most max lines. A max below one is the
// default, because a zero-length window would answer every request with nothing.
func NewRing(max int) *Ring {
	if max < 1 {
		max = DefaultLogCapacity
	}
	return &Ring{max: max, lines: make([]string, 0, max)}
}

// Write keeps one logged line. A logger hands over whole lines, each ending in a
// newline, so the split is by line and an empty tail is not a line of its own.
func (r *Ring) Write(p []byte) (int, error) {
	text := string(p)
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n") {
		if line == "" {
			continue
		}
		r.append(line)
	}
	return len(p), nil
}

func (r *Ring) append(line string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if len(r.lines) == r.max {
		// Drop the oldest in place: shifting the slice once per line would make a
		// storm cost more than the bound it was supposed to save.
		copy(r.lines, r.lines[1:])
		r.lines[len(r.lines)-1] = line
		return
	}
	r.lines = append(r.lines, line)
}

// Recent answers the newest lines first, at most limit of them. It is the order a
// person reads: what just happened, above what happened before it.
func (r *Ring) Recent(limit int) []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	if limit < 1 || limit > len(r.lines) {
		limit = len(r.lines)
	}
	out := make([]string, 0, limit)
	for i := len(r.lines) - 1; i >= 0 && len(out) < limit; i-- {
		out = append(out, r.lines[i])
	}
	return out
}

// Capacity is how many lines the ring keeps, which the screen states so a reader
// knows what it is not seeing.
func (r *Ring) Capacity() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.max
}
