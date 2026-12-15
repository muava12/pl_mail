// The write-back as a tick calls it (#225).
//
// Until this file the pass ran only when somebody pressed the button: a change
// made here reached the server in the settings screen, or never. This file is
// the same pass, scheduled — every account that owes a server something, one
// pass at a time per account, whichever protocol that account speaks.
//
// The protocol is not named here. Dial answers the provider for one account, so
// this file has one branch where the dial failed rather than four where the
// protocol did, and a fourth provider is one entry in cmd/plmail's dial instead
// of a second sweep. That is the whole reason the pass was split into a
// provider and a schedule.
//
// Two rules come with a schedule that a button did not need:
//
//   - One pass per account. A tick every thirty seconds and a person pressing
//     "send again" would otherwise speak to the same mailbox twice at once, with
//     the second pass clearing markers the first has not carried yet. The claim
//     is the guard, and it is in this process only: a second process with the
//     same database can still run a pass of its own, because the frozen schema
//     has no column to hold a claim and this port does not grow one.
//   - One account's broken server is not the sweep's problem. A dial that
//     refuses, or a protocol this install cannot carry, is counted and skipped;
//     the other accounts are carried in the same tick.
package sync

import (
	"context"
	"errors"
	"log"
	stdsync "sync"
	"time"
)

// Provider carries one account's pending changes to its mail server. *imap.Runner
// answers it over the stored IMAP connection and *gmail.Pusher over the Gmail
// API; that is the axis this file varies along.
//
// Push is not Run: a Provider dials or authenticates for itself, because the
// sweep holds no connection of its own.
type Provider interface {
	Push(ctx context.Context, accountID int32) (Result, error)
}

// ErrBusy means a pass for this account is already running, so this caller did
// nothing. It is not a failure — the pass in flight is carrying the same markers,
// and a second pass would only repeat it.
var ErrBusy = errors.New("a write-back pass for this account is already running")

// ErrNoProvider means nothing here can carry this account's changes: it speaks a
// protocol this install has no write-back path for. The sweep skips it, the
// markers stay, and the number the screen shows keeps being what is really
// waiting rather than a count that quietly drops.
var ErrNoProvider = errors.New("this account's protocol has no write-back here")

// defaultPassTimeout bounds one account's pass. A mail server that is asleep
// answers nothing, and a sweep that waits for it stops sweeping every other
// account for as long as it takes.
const defaultPassTimeout = 30 * time.Second

// Writer is the write-back, per account, for the sweep and for the button.
//
// One instance serves both, so the claim and the refusal sentences are one set
// rather than two: cmd/plmail builds it, hands it to the import runner whose
// screen shows the count, and ticks it.
type Writer struct {
	// Accounts answers which accounts owe a server something. *store.Store does.
	Accounts Accounts
	// Dial opens the provider one account speaks, and the closer that ends what
	// it opened. An account this install cannot carry answers ErrNoProvider.
	Dial func(ctx context.Context, accountID int32) (Provider, Closer, error)
	// Claims keeps one pass per account. A nil holds nothing, which is what a
	// caller with a single account and no tick wants.
	Claims *Claims
	// Timeout bounds one account's pass. Zero is defaultPassTimeout.
	Timeout time.Duration

	mu      stdsync.Mutex
	refused map[int32]string
}

// Closer ends a connection the pass opened. It is the small shape the pass needs,
// so this package does not import io for one method.
type Closer interface{ Close() error }

// Accounts is the store as the sweep reads it: which accounts owe the server
// something. It is an interface so a test can schedule accounts without a
// database.
type Accounts interface {
	AccountsWithPendingWriteback(ctx context.Context) ([]int32, error)
}

// SweepResult is what one tick did, counted across the accounts it visited.
type SweepResult struct {
	Accounts int
	Flags    int
	Moves    int
	Refusals int
	Skipped  int
	Failed   int
}

// Run carries one account's changes and answers what the provider accepted.
//
// A pass that fails leaves every marker in place, which is the property the
// button already relied on; the sweep relies on it too, and the next tick tries
// again.
func (w *Writer) Run(ctx context.Context, accountID int32) (Result, error) {
	if w.Claims != nil && !w.Claims.take(accountID) {
		return Result{}, ErrBusy
	}
	defer func() {
		if w.Claims != nil {
			w.Claims.release(accountID)
		}
	}()

	provider, closer, err := w.Dial(ctx, accountID)
	if err != nil {
		return Result{}, err
	}
	if closer != nil {
		defer func() { _ = closer.Close() }()
	}

	passCtx, cancel := context.WithTimeout(ctx, w.timeout())
	defer cancel()

	result, err := provider.Push(passCtx, accountID)
	if err != nil {
		// The provider stopped for a reason that is not about one message. Every
		// marker is untouched and the sentence reaches this tick's log; the last
		// refusal this process saw is left as it was, because a dead connection
		// says nothing about whether the earlier refusal still stands.
		return result, err
	}
	w.remember(accountID, result.Refusals)
	return result, nil
}

// Sweep carries every account that owes a server something, and answers what the
// tick did.
//
// The only error it returns is the store's: a tick that cannot read which
// accounts are waiting has nothing to do. One account's failure is counted and
// logged inside, because it must not cost the other accounts their pass.
func (w *Writer) Sweep(ctx context.Context) (SweepResult, error) {
	var out SweepResult

	accounts, err := w.Accounts.AccountsWithPendingWriteback(ctx)
	if err != nil {
		return out, err
	}
	out.Accounts = len(accounts)

	for _, accountID := range accounts {
		// A shutdown between two accounts stops the sweep rather than dialing on:
		// the markers of the accounts not reached stay set, and the next process's
		// first tick carries them.
		if err := ctx.Err(); err != nil {
			return out, nil
		}
		result, err := w.Run(ctx, accountID)
		out.Flags += result.Flags
		out.Moves += result.Moves
		out.Refusals += len(result.Refusals)
		switch {
		case err == nil:
		case errors.Is(err, ErrBusy), errors.Is(err, ErrNoProvider):
			out.Skipped++
		default:
			out.Failed++
			log.Printf("write-back: account %d: %v", accountID, err)
		}
	}
	return out, nil
}

// Refused answers the provider's own sentence for the last change it refused for
// this account, and "" when the last pass was accepted. It is memory and not a
// column because a refusal is an answer about a moment: the markers on the rows
// are the durable half.
func (w *Writer) Refused(accountID int32) string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.refused[accountID]
}

// remember keeps the first refusal of a pass, which is the one the screen shows.
// A pass with no refusals clears it: the provider accepted everything it was
// asked, so the earlier sentence is no longer true.
func (w *Writer) remember(accountID int32, refusals []Refusal) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(refusals) == 0 {
		delete(w.refused, accountID)
		return
	}
	if w.refused == nil {
		w.refused = map[int32]string{}
	}
	w.refused[accountID] = refusals[0].Sentence()
}

// timeout is the bound one pass gets.
func (w *Writer) timeout() time.Duration {
	if w.Timeout > 0 {
		return w.Timeout
	}
	return defaultPassTimeout
}

// Claims keeps one write-back pass at a time per account, in this process.
//
// It is not a database lock. The frozen schema has no column for a claim and this
// port does not add one, so two processes on one database can still run the same
// account's pass at the same time; the duplicated STORE and MOVE that follows is
// the idempotent repeat the pass is already built for.
type Claims struct {
	mu   stdsync.Mutex
	held map[int32]bool
}

// NewClaims answers a claim set with nothing held.
func NewClaims() *Claims { return &Claims{held: map[int32]bool{}} }

// take claims the account, and answers false when it is already claimed.
func (c *Claims) take(accountID int32) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.held[accountID] {
		return false
	}
	if c.held == nil {
		c.held = map[int32]bool{}
	}
	c.held[accountID] = true
	return true
}

// release gives the account back, so the next tick can carry it.
func (c *Claims) release(accountID int32) {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.held, accountID)
}
