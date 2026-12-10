package sync

import (
	"context"
	"fmt"
	"sync"
	"time"
)

// FakeSource is an in-memory Source with a known shape, used by tests and by the
// `plmail import --fake` path that the kill -9 proof drives.
type FakeSource struct {
	Messages int
	// Validity is what UIDValidity answers; tests change it to simulate a folder
	// rebuild on the server.
	Validity uint32

	// Delay is slept per Fetch, so a kill -9 proof can catch the run mid-page.
	Delay time.Duration

	mu        sync.Mutex
	fetched   map[uint32]int
	failAfter int
	failed    bool
}

// NewFakeSource seeds a mailbox with n messages, UIDs 1..n.
func NewFakeSource(n int) *FakeSource {
	return &FakeSource{Messages: n, Validity: 1, fetched: map[uint32]int{}}
}

// FailAfter makes the source return ErrPageFailed once the given number of
// fetches has happened, which is how a death mid-page is simulated.
func (f *FakeSource) FailAfter(n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failAfter = n
	f.failed = false
}

func (f *FakeSource) HighestUID(context.Context) (uint32, error) { return uint32(f.Messages), nil }

func (f *FakeSource) Count(context.Context) (int, error) { return f.Messages, nil }

func (f *FakeSource) UIDValidity(context.Context) (uint32, error) { return f.Validity, nil }

func (f *FakeSource) UIDs(_ context.Context, low, high uint32, limit int) ([]uint32, error) {
	out := make([]uint32, 0, limit)
	for uid := high; uid >= low && uid > 0; uid-- {
		out = append(out, uid)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (f *FakeSource) Fetch(_ context.Context, uid uint32) (Fetched, error) {
	if f.Delay > 0 {
		time.Sleep(f.Delay)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failAfter > 0 && !f.failed && f.totalLocked() >= f.failAfter {
		f.failed = true
		return Fetched{}, ErrPageFailed
	}
	f.fetched[uid]++

	raw := fmt.Sprintf("From: Sender %d <sender%d@example.test>\r\n"+
		"To: me@plmail.test\r\n"+
		"Subject: fake message %d\r\n"+
		"Message-Id: <fake-%d@example.test>\r\n"+
		"Date: Fri, 02 Oct 2026 10:46:00 +0800\r\n"+
		"\r\n"+
		"body of fake message %d\r\n", uid, uid, uid, uid, uid)
	return Fetched{UID: uid, Raw: []byte(raw)}, nil
}

func (f *FakeSource) totalLocked() int {
	total := 0
	for _, n := range f.fetched {
		total += n
	}
	return total
}

// Fetched reports how many times each UID was fetched.
func (f *FakeSource) Fetched() map[uint32]int {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make(map[uint32]int, len(f.fetched))
	for k, v := range f.fetched {
		out[k] = v
	}
	return out
}

// DistinctFetched is the number of unique UIDs stored at least once.
func (f *FakeSource) DistinctFetched() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.fetched)
}
