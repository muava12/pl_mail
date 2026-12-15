package sync

import (
	"context"
	"errors"
	"strings"
	stdsync "sync"
	"testing"
	"time"
)

// The write-back as a schedule (#225).
//
// These tests need no database and no mail server: the sweep's questions are
// which accounts it visits, whether two passes can overlap on one account, and
// what a tick does when one account answers badly. The pass itself is proved
// against a real server in internal/imap and internal/gmail.

// waitingAccounts answers the same list every time, which is what a store with
// two accounts owing something looks like to the sweep.
type waitingAccounts struct {
	ids []int32
	err error
}

func (a waitingAccounts) AccountsWithPendingWriteback(context.Context) ([]int32, error) {
	return a.ids, a.err
}

// recordingProvider answers what a test tells it to, and counts the passes it got.
type recordingProvider struct {
	result Result
	err    error

	// entered and release, when set, hold the pass inside Push so a test can start
	// a second one and see what the claim did. entered is buffered: a pass that got
	// in when it should not have must not deadlock the test that is about to say
	// so, because a hang is a failure nobody can read.
	entered chan struct{}
	release chan struct{}

	mu    stdsync.Mutex
	calls int
	seen  []int32
}

func (p *recordingProvider) Push(ctx context.Context, accountID int32) (Result, error) {
	p.mu.Lock()
	p.calls++
	p.seen = append(p.seen, accountID)
	p.mu.Unlock()

	if p.entered != nil {
		p.entered <- struct{}{}
	}
	if p.release != nil {
		select {
		case <-p.release:
		case <-ctx.Done():
			return Result{}, ctx.Err()
		}
	}
	return p.result, p.err
}

func (p *recordingProvider) count() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.calls
}

// TestSweepCarriesEveryWaitingAccount: one tick visits each account that owes
// something, and the numbers it answers are the sum of what the providers did.
func TestSweepCarriesEveryWaitingAccount(t *testing.T) {
	providers := map[int32]*recordingProvider{
		11: {result: Result{Flags: 2}},
		12: {result: Result{Flags: 1, Moves: 1}},
	}
	w := &Writer{
		Accounts: waitingAccounts{ids: []int32{11, 12}},
		Dial: func(_ context.Context, accountID int32) (Provider, Closer, error) {
			return providers[accountID], nil, nil
		},
	}

	result, err := w.Sweep(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.Accounts != 2 || result.Flags != 3 || result.Moves != 1 || result.Failed != 0 || result.Skipped != 0 {
		t.Fatalf("sweep = %+v, want 2 accounts, 3 flags, 1 move, 0 failed", result)
	}
	for accountID, provider := range providers {
		if provider.count() != 1 {
			t.Errorf("account %d got %d passes, want 1", accountID, provider.count())
		}
	}
}

// TestTwoPassesOfOneAccountDoNotOverlap: the claim answers ErrBusy for the second
// pass and the provider is entered once, so a tick and a press cannot speak to one
// mailbox at the same time.
func TestTwoPassesOfOneAccountDoNotOverlap(t *testing.T) {
	provider := &recordingProvider{entered: make(chan struct{}, 2), release: make(chan struct{})}
	w := &Writer{
		Accounts: waitingAccounts{ids: []int32{11}},
		Claims:   NewClaims(),
		Dial: func(context.Context, int32) (Provider, Closer, error) {
			return provider, nil, nil
		},
	}

	first := make(chan error, 1)
	go func() {
		_, err := w.Run(context.Background(), 11)
		first <- err
	}()
	<-provider.entered

	second := make(chan error, 1)
	go func() {
		_, err := w.Run(context.Background(), 11)
		second <- err
	}()
	select {
	case err := <-second:
		if !errors.Is(err, ErrBusy) {
			t.Fatalf("second pass answered %v, want ErrBusy", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a second pass entered the provider while the first was still running")
	}

	close(provider.release)
	if err := <-first; err != nil {
		t.Fatalf("first pass: %v", err)
	}
	if provider.count() != 1 {
		t.Fatalf("provider entered %d times, want 1", provider.count())
	}

	// Un-gate the provider so the call below returns at once; the claim, not the
	// provider, is what this next check is about.
	provider.entered = nil
	provider.release = nil

	// The claim is given back, so the next tick does carry the account.
	if _, err := w.Run(context.Background(), 11); err != nil {
		t.Fatalf("pass after the claim was released: %v", err)
	}
}

// TestSweepSkipsAnAccountItCannotCarry: a protocol with no path here, and an
// account whose pass is already running, are skipped rather than failed — neither
// is a reason to stop the tick or to call the number on the screen wrong.
func TestSweepSkipsAnAccountItCannotCarry(t *testing.T) {
	w := &Writer{
		Accounts: waitingAccounts{ids: []int32{11, 12}},
		Dial: func(_ context.Context, accountID int32) (Provider, Closer, error) {
			if accountID == 12 {
				return nil, nil, ErrNoProvider
			}
			return &recordingProvider{result: Result{Flags: 1}}, nil, nil
		},
	}

	result, err := w.Sweep(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.Skipped != 1 || result.Failed != 0 {
		t.Fatalf("sweep = %+v, want 1 skipped and 0 failed", result)
	}
	if result.Flags != 1 {
		t.Fatalf("flags carried = %d, want 1", result.Flags)
	}
}

// TestSweepGoesOnAfterOneAccountFails: a server that cannot be reached costs its
// own account and nothing else, because the queue that shares this tick has sends
// to make as well.
func TestSweepGoesOnAfterOneAccountFails(t *testing.T) {
	boom := errors.New("connection refused")
	w := &Writer{
		Accounts: waitingAccounts{ids: []int32{11, 12}},
		Dial: func(_ context.Context, accountID int32) (Provider, Closer, error) {
			if accountID == 11 {
				return &recordingProvider{err: boom}, nil, nil
			}
			return &recordingProvider{result: Result{Moves: 2}}, nil, nil
		},
	}

	result, err := w.Sweep(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.Failed != 1 {
		t.Fatalf("sweep = %+v, want 1 failed", result)
	}
	if result.Moves != 2 {
		t.Fatalf("moves carried = %d, want 2: the second account was not reached", result.Moves)
	}
}

// TestSweepAnswersTheStoresError: a tick that cannot read which accounts are
// waiting has nothing to do, and says so instead of looking like an idle tick.
func TestSweepAnswersTheStoresError(t *testing.T) {
	boom := errors.New("no database")
	w := &Writer{
		Accounts: waitingAccounts{err: boom},
		Dial: func(context.Context, int32) (Provider, Closer, error) {
			t.Error("the sweep dialed an account after failing to list them")
			return nil, nil, nil
		},
	}

	if _, err := w.Sweep(context.Background()); !errors.Is(err, boom) {
		t.Fatalf("sweep = %v, want %v", err, boom)
	}
}

// TestRefusalIsRememberedUntilAPassIsAccepted: the screen shows the provider's own
// sentence for the last refusal, and stops showing it once a pass is accepted —
// the same two states the markers have.
func TestRefusalIsRememberedUntilAPassIsAccepted(t *testing.T) {
	provider := &recordingProvider{result: Result{Refusals: []Refusal{{
		MessageID: 7,
		Operation: "move",
		Mailbox:   "INBOX",
		Err:       errors.New("[ALERT] mailbox is full"),
	}}}}
	w := &Writer{
		Accounts: waitingAccounts{ids: []int32{11}},
		Dial: func(context.Context, int32) (Provider, Closer, error) {
			return provider, nil, nil
		},
	}

	if _, err := w.Run(context.Background(), 11); err != nil {
		t.Fatalf("pass: %v", err)
	}
	sentence := w.Refused(11)
	if !strings.Contains(sentence, "mailbox is full") || !strings.Contains(sentence, "message 7") {
		t.Fatalf("refusal = %q, want the provider's words and the message", sentence)
	}

	provider.result = Result{Flags: 1}
	if _, err := w.Run(context.Background(), 11); err != nil {
		t.Fatalf("second pass: %v", err)
	}
	if sentence := w.Refused(11); sentence != "" {
		t.Fatalf("refusal after an accepted pass = %q, want none", sentence)
	}
}

// TestPassIsBounded: one account's sleeping server cannot hold the tick for every
// other account, so the pass gets the writer's own bound.
func TestPassIsBounded(t *testing.T) {
	w := &Writer{
		Accounts: waitingAccounts{ids: []int32{11}},
		Timeout:  time.Millisecond,
		Dial: func(context.Context, int32) (Provider, Closer, error) {
			return deadlineProvider{}, nil, nil
		},
	}

	result, err := w.Sweep(context.Background())
	if err != nil {
		t.Fatalf("sweep: %v", err)
	}
	if result.Failed != 1 {
		t.Fatalf("sweep = %+v, want the timed-out account failed", result)
	}
}

// deadlineProvider waits for the context the sweep handed it, which is the bound
// under test.
type deadlineProvider struct{}

func (deadlineProvider) Push(ctx context.Context, _ int32) (Result, error) {
	<-ctx.Done()
	return Result{}, ctx.Err()
}
