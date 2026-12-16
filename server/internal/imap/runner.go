// The import the setup form starts.
//
// Setup collects the IMAP host, port, user and a sealed password, and until #75
// did nothing with them: the owner signed in to an empty inbox until somebody ran
// `plmail imap-import` by hand, which a new owner never does. This file is that
// command's body, run from the server itself.
//
// It is the same code path on purpose: one sync.Importer over a Source this
// package dials, nothing here parses or stores a message. A second implementation
// would drift from the one the CLI entrance and its tests prove.
//
// What makes a run resumable is the ledger in the mailbox row, not this struct. A
// page commits its floor only after every message in it is stored, so a process
// that dies mid-page costs that page and nothing else, and a retry continues from
// where the row says it stopped. This struct holds only what a row cannot: which
// run is in flight right now in this process, and the error the last one returned.
package imap

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	stdsync "sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
)

// The states the screen draws. `running` also covers a run another process holds
// the claim for: the ledger is moving, and that is what the screen shows.
const (
	StateIdle    = "idle"
	StateRunning = "running"
	StateDone    = "done"
	StateFailed  = "failed"
)

// ErrNoAccount means the signed-in person has no mail account to import into, so
// there is nothing to start and nothing to report.
var ErrNoAccount = errors.New("this account has no mailbox to import")

// ErrForeignAccount means the id named an account this person does not own. A
// row somebody else owns and a row that does not exist are one answer on purpose.
var ErrForeignAccount = errors.New("no such account for this person")

// Account is one mail account the import screen draws, and its INBOX row when one
// exists. A zero MailboxID is normal: setup makes no mailbox, and the row appears
// when something first imports.
type Account struct {
	ID        int32
	Email     string
	MailboxID int32
}

// State is what the screen shows for one account's import: where the ledger is,
// and what went wrong if the last run failed.
type State struct {
	// AccountID is the row this state belongs to, so a screen that draws one strip
	// per account can put each beside its own row (#218).
	AccountID int32 `json:"accountId"`
	// Account is the address the import fills, so the error sits next to the
	// account it belongs to and not in a log somewhere else.
	Account string `json:"account"`
	State   string `json:"state"`
	// Pages is how many pages of the ledger's total are stored, Total is the
	// mailbox size the first page recorded, Remaining is what is left of it, and
	// Stored is the number of message rows the mailbox holds now.
	Pages     int    `json:"pages"`
	Total     int    `json:"total"`
	Remaining int    `json:"remaining"`
	Stored    int    `json:"stored"`
	Error     string `json:"error,omitempty"`
	// Unsynced is how many changes made here the mail server has not confirmed:
	// a read, a star, a move or a trash that the write-back still has to carry
	// (#141). It is read from the two markers on the message row, not from memory,
	// so it survives a restart and reaches zero only when the server agrees.
	Unsynced int `json:"unsynced"`
	// Writeback is the server's own sentence for the last refused change, empty
	// when nothing was refused. It is what the screen shows beside the count.
	Writeback string `json:"writeback,omitempty"`
}

// Dialer opens one authenticated source. DialTLS is the default; a test answers
// with a fake so no mail server is needed to prove the wiring.
type Dialer func(addr, user, password, mailbox string) (sync.Source, io.Closer, error)

// Runner starts, watches and retries the import of one account's inbox.
type Runner struct {
	Store *store.Store
	// Dial defaults to DialTLS on the account's own host and port.
	Dial     Dialer
	PageSize int

	// DialWrite opens the connection the write-back speaks on. A Client is both a
	// Source and a Target, so the production dialer is dialStored; a test gives a
	// fake and needs no mail server.
	DialWrite func(addr, user, password, mailbox string) (sync.Target, io.Closer, error)

	// Writer is the write-back this process runs (#225). cmd/plmail builds one and
	// hands it here, so the tick and the button share one claim and one set of
	// refusal sentences; a Runner a test builds without one gets a writer of its own
	// that speaks IMAP over DialWrite, so no test needs a scheduler.
	Writer *sync.Writer

	mu   stdsync.Mutex
	runs map[int32]*run
	// ownWriter is the one built here when Writer was not handed in.
	ownWriter *sync.Writer
}

// run is the in-memory half of one mailbox's import.
type run struct {
	state string
	err   string
	// active says a goroutine of THIS process is in flight for the mailbox. A
	// pass another process holds the claim for is not one of ours: its ledger
	// moves, but this process must still be able to start a pass once that claim
	// is given back, which a flag read from the claim alone would never allow.
	active bool
}

// StartForUser starts the import of every account the signed-in person owns, or
// resumes the one each ledger says is unfinished (#218). Setup calls it once it
// has made the account, and the retry button calls it again; both get the same
// answer, and running it twice does not import twice.
//
// One account is one worker: each run is its own goroutine over its own mailbox
// claim, so a mailbox that is slow, failing or huge carries its own state and the
// next account's import is not queued behind it.
func (r *Runner) StartForUser(ctx context.Context, userID int32) error {
	accounts, err := r.accountsOf(ctx, userID)
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		return ErrNoAccount
	}
	var errs []error
	for _, account := range accounts {
		if err := r.startAccount(ctx, account); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// StartAccountForUser starts one account's import, for the row's own retry
// button. An id this person does not own is ErrForeignAccount.
func (r *Runner) StartAccountForUser(ctx context.Context, userID, accountID int32) error {
	account, err := r.accountFor(ctx, userID, accountID)
	if err != nil {
		return err
	}
	return r.startAccount(ctx, account)
}

// startAccount makes the INBOX row when it is missing and starts the pass.
func (r *Runner) startAccount(ctx context.Context, account Account) error {
	mailboxID := account.MailboxID
	if mailboxID == 0 {
		var err error
		if mailboxID, err = r.Store.EnsureInboxMailbox(ctx, account.ID); err != nil {
			return err
		}
	}
	return r.start(ctx, account.ID, mailboxID)
}

// StatesForUser answers what the screen draws for the signed-in person: one state
// per account, the primary one first.
func (r *Runner) StatesForUser(ctx context.Context, userID int32) ([]State, error) {
	accounts, err := r.accountsOf(ctx, userID)
	if err != nil {
		return nil, err
	}
	if len(accounts) == 0 {
		return nil, ErrNoAccount
	}
	out := make([]State, 0, len(accounts))
	for _, account := range accounts {
		state, err := r.stateOf(ctx, account)
		if err != nil {
			return nil, err
		}
		out = append(out, state)
	}
	return out, nil
}

// StateForAccount answers one account's state, for the row that asked for it.
func (r *Runner) StateForAccount(ctx context.Context, userID, accountID int32) (State, error) {
	account, err := r.accountFor(ctx, userID, accountID)
	if err != nil {
		return State{}, err
	}
	return r.stateOf(ctx, account)
}

// stateOf is one account's screen answer, read from its own ledger.
func (r *Runner) stateOf(ctx context.Context, account Account) (State, error) {
	if account.MailboxID == 0 {
		// No ledger row yet: nothing has asked for an import, which is idle and
		// not an error. The screen offers the button that creates the row.
		return State{AccountID: account.ID, Account: account.Email, State: StateIdle}, nil
	}
	return r.state(ctx, account.ID, account.MailboxID, account.Email)
}

// WritebackResult is what one write-back pass did, and what is still waiting.
// `Unsynced` is read after the pass, so the screen does not have to work it out.
type WritebackResult struct {
	Pushed   int      `json:"pushed"`
	Moves    int      `json:"moves"`
	Unsynced int      `json:"unsynced"`
	Refused  []string `json:"refused,omitempty"`
}

// PushForUser carries the signed-in person's local changes to whichever servers
// their accounts speak, and answers what happened (#141, #218).
//
// It runs on the request's own goroutine with a bound rather than in the
// background: a person pressed "send again" and wants the answer, and the pass
// is a handful of STORE and MOVE commands, not an import. The bound is the
// write-back's own, so a press and a tick wait the same time for a sleeping
// server.
//
// One pass per account, because a change belongs to the account the message is
// in. The counts add up; a refusal keeps the address it belongs to, so a second
// mailbox's refusal cannot read as the first one's.
func (r *Runner) PushForUser(ctx context.Context, userID int32) (WritebackResult, error) {
	accounts, err := r.accountsOf(ctx, userID)
	if err != nil {
		return WritebackResult{}, err
	}
	if len(accounts) == 0 {
		return WritebackResult{}, ErrNoAccount
	}

	answer := WritebackResult{}
	var errs []error
	for _, account := range accounts {
		result, err := r.writer().Run(ctx, account.ID)
		if err != nil {
			// A failure that is not the provider refusing one message leaves every
			// marker set, so the next press tries again; the screen gets the sentence.
			// A pass already in flight answers ErrBusy, which says the same thing a
			// person needs to know: nothing was carried by this press. One account's
			// refusal does not stop the next account's pass.
			errs = append(errs, fmt.Errorf("%s: %w", account.Email, err))
			continue
		}
		answer.Pushed += result.Flags
		answer.Moves += result.Moves
		for _, refusal := range result.Refusals {
			answer.Refused = append(answer.Refused, account.Email+": "+refusal.Sentence())
		}

		pending, err := r.Store.PendingWriteback(ctx, account.ID)
		if err != nil {
			return WritebackResult{}, err
		}
		answer.Unsynced += pending
	}
	return answer, errors.Join(errs...)
}

// Push carries one account's pending changes over the stored IMAP connection, so
// a scheduler can drive this package without knowing what IMAP is (#225).
//
// The connection is opened and closed inside the pass: the sweep holds one
// connection per account per tick, and an account it skips costs no socket.
func (r *Runner) Push(ctx context.Context, accountID int32) (sync.Result, error) {
	creds, err := r.credentials(ctx, accountID)
	if err != nil {
		return sync.Result{}, err
	}
	target, closer, err := r.dialWrite(creds)
	if err != nil {
		return sync.Result{}, err
	}
	defer func() { _ = closer.Close() }()

	push := &sync.Pusher{Store: r.Store, Target: target}
	return push.Run(ctx, accountID)
}

// writer answers the write-back the sweep and the button share.
func (r *Runner) writer() *sync.Writer {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.Writer != nil {
		return r.Writer
	}
	if r.ownWriter == nil {
		r.ownWriter = &sync.Writer{
			Accounts: r.Store,
			Claims:   sync.NewClaims(),
			Dial: func(context.Context, int32) (sync.Provider, sync.Closer, error) {
				return r, nil, nil
			},
		}
	}
	return r.ownWriter
}

// pendingWriteback answers how many local changes the server has not confirmed,
// and the sentence of the last refusal this process saw.
func (r *Runner) pendingWriteback(ctx context.Context, accountID int32) (int, string, error) {
	pending, err := r.Store.PendingWriteback(ctx, accountID)
	if err != nil {
		return 0, "", err
	}
	return pending, r.writer().Refused(accountID), nil
}

// accountOf is the signed-in person's primary account, its address, and its INBOX
// row if one exists. A zero mailbox id is normal: setup makes no mailbox, and the
// row appears when something first imports.
// accountsOf lists every mail account of one person, the primary one first, with
// each account's INBOX row when one exists. A zero mailbox id is normal: setup
// makes no mailbox, and the row appears when something first imports.
func (r *Runner) accountsOf(ctx context.Context, userID int32) ([]Account, error) {
	rows, err := r.Store.DB().Query(ctx, `
		SELECT a.id, COALESCE(a.email, a.username),
		       COALESCE((SELECT m.id FROM mailbox m
		                  WHERE m.account_id = a.id AND m.full_path = 'INBOX'
		                  ORDER BY m.id LIMIT 1), 0)
		FROM account a
		WHERE a.usr_id = $1
		ORDER BY a.is_primary DESC, a.id`, userID)
	if err != nil {
		return nil, fmt.Errorf("find accounts of user %d: %w", userID, err)
	}
	defer rows.Close()

	out := []Account{}
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Email, &a.MailboxID); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// accountFor is one account of this person, or ErrForeignAccount: an id somebody
// else owns and an id that names nothing are the same answer.
func (r *Runner) accountFor(ctx context.Context, userID, accountID int32) (Account, error) {
	accounts, err := r.accountsOf(ctx, userID)
	if err != nil {
		return Account{}, err
	}
	for _, account := range accounts {
		if account.ID == accountID {
			return account, nil
		}
	}
	return Account{}, fmt.Errorf("account %d of user %d: %w", accountID, userID, ErrForeignAccount)
}

// Register puts the routes the setup screen and the progress strip call on the
// server's mux. userOf answers the signed-in person's id; no route trusts an
// account id from the body, only one it has checked against that person (#218).
//
// The envelope is one shape for both methods: `accounts` holds a state per
// account, the primary one first. `?account=N` narrows it to one account, which
// is the row's own retry button and its own strip.
func (r *Runner) Register(mux *http.ServeMux, userOf func(*http.Request) (int32, bool)) {
	mux.HandleFunc("GET /api/mail/import", func(w http.ResponseWriter, req *http.Request) {
		userID, ok := signedIn(w, req, userOf)
		if !ok {
			return
		}
		r.writeImport(w, req, userID)
	})

	// The retry is the same call the setup form makes. It resumes from each
	// account's ledger, so a mailbox that failed on page 40 starts at page 40.
	mux.HandleFunc("POST /api/mail/import", func(w http.ResponseWriter, req *http.Request) {
		userID, ok := signedIn(w, req, userOf)
		if !ok {
			return
		}
		var err error
		if accountID, named := namedAccount(req); named {
			err = r.StartAccountForUser(req.Context(), userID, accountID)
		} else {
			err = r.StartForUser(req.Context(), userID)
		}
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		r.writeImport(w, req, userID)
	})

	// What the write-back still owes the server, and the provider's own sentence
	// for the last refusal (#141). The screen reads it beside the import, so a
	// change that did not reach the server is visible instead of silent.
	mux.HandleFunc("GET /api/mail/writeback", func(w http.ResponseWriter, req *http.Request) {
		userID, ok := signedIn(w, req, userOf)
		if !ok {
			return
		}
		states, err := r.StatesForUser(req.Context(), userID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		answer := WritebackResult{}
		for _, state := range states {
			answer.Unsynced += state.Unsynced
			if state.Writeback != "" {
				answer.Refused = append(answer.Refused, state.Account+": "+state.Writeback)
			}
		}
		writeJSON(w, http.StatusOK, answer)
	})

	// The button that tries the changes again. Idempotent: it asserts the state
	// local truth describes, so pressing it twice is one outcome.
	mux.HandleFunc("POST /api/mail/writeback", func(w http.ResponseWriter, req *http.Request) {
		userID, ok := signedIn(w, req, userOf)
		if !ok {
			return
		}
		// A dial to a server that is asleep must not hold the request forever; the
		// markers stay set either way, which is what makes the bound safe.
		ctx, cancel := context.WithTimeout(req.Context(), writebackTimeout)
		defer cancel()

		result, err := r.PushForUser(ctx, userID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
}

// importAnswer is the one envelope both import routes answer with.
type importAnswer struct {
	Accounts []State `json:"accounts"`
}

// writeImport answers the states of the person's accounts, or of the one the
// request named. A foreign id is 404 and its own sentence, never somebody's state.
func (r *Runner) writeImport(w http.ResponseWriter, req *http.Request, userID int32) {
	answer, err := r.statesFor(req, userID)
	if err != nil {
		status := http.StatusServiceUnavailable
		if errors.Is(err, ErrForeignAccount) {
			status = http.StatusNotFound
		}
		writeJSON(w, status, map[string]string{"error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, importAnswer{Accounts: answer})
}

// statesFor is what writeImport answers: one state per account, or the one the
// request named.
func (r *Runner) statesFor(req *http.Request, userID int32) ([]State, error) {
	if accountID, named := namedAccount(req); named {
		state, err := r.StateForAccount(req.Context(), userID, accountID)
		if err != nil {
			return nil, err
		}
		return []State{state}, nil
	}
	return r.StatesForUser(req.Context(), userID)
}

// namedAccount reads `?account=N`, the account a row of the screen acts on. An
// absent or unreadable value names none, which means every account.
func namedAccount(r *http.Request) (int32, bool) {
	raw := strings.TrimSpace(r.URL.Query().Get("account"))
	if raw == "" {
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || id <= 0 {
		return 0, false
	}
	return int32(id), true
}

// writebackTimeout bounds one pass. A mailbox server answers these commands in
// milliseconds; a NAS that is asleep answers nothing, and the person gets the
// retry button back rather than a spinner.
const writebackTimeout = 30 * time.Second

// signedIn answers the session's user id, and writes the 401 itself so neither
// route body repeats the sentence.
func signedIn(w http.ResponseWriter, req *http.Request, userOf func(*http.Request) (int32, bool)) (int32, bool) {
	userID, ok := userOf(req)
	if !ok {
		writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
	}
	return userID, ok
}

// start begins the import of one mailbox and answers at once. The dial and the
// pages run on their own goroutine: a mail server that takes ten seconds to
// answer must not hold the request that asked for it.
func (r *Runner) start(ctx context.Context, accountID, mailboxID int32) error {
	creds, err := r.credentials(ctx, accountID)
	if err != nil {
		return err
	}

	r.mu.Lock()
	if r.runs == nil {
		r.runs = map[int32]*run{}
	}
	if cur, ok := r.runs[mailboxID]; ok && cur.active {
		r.mu.Unlock()
		return nil
	}
	r.runs[mailboxID] = &run{state: StateRunning, active: true}
	r.mu.Unlock()

	// The request's context ends with the response, and the import outlives it.
	go r.importOne(context.WithoutCancel(ctx), mailboxID, creds)
	return nil
}

// importOne is one run of the importer, from dial to the last page.
func (r *Runner) importOne(ctx context.Context, mailboxID int32, creds credentials) {
	client, closer, err := r.dial(creds)
	if err == nil {
		defer func() { _ = closer.Close() }()
		im := &sync.Importer{Store: r.Store, Source: client, PageSize: r.pageSize()}
		err = im.Run(ctx, mailboxID)
	}
	r.finish(mailboxID, err)
}

// finish records how the run ended. A claim held by another worker is not a
// failure: that worker is importing this same mailbox, so the screen keeps
// reading a ledger that is moving.
func (r *Runner) finish(mailboxID int32, err error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.runs[mailboxID]
	if !ok {
		cur = &run{}
		r.runs[mailboxID] = cur
	}
	cur.active = false
	switch {
	case err == nil:
		cur.state, cur.err = StateDone, ""
	case errors.Is(err, sync.ErrHeld):
		// Another worker holds the claim and is importing this mailbox. The
		// screen keeps reading a ledger that is moving, and this process may try
		// again once that claim is free.
		cur.state = StateRunning
	default:
		cur.state, cur.err = StateFailed, err.Error()
	}
}

// state reads the ledger and merges it with what this process knows: the error of
// a run that failed. The ledger is the progress; the memory is only the failure.
func (r *Runner) state(ctx context.Context, accountID, mailboxID int32, account string) (State, error) {
	ledger, err := r.Store.Ledger(ctx, mailboxID)
	if err != nil {
		return State{}, err
	}
	stored, err := r.Store.CountMessages(ctx, mailboxID)
	if err != nil {
		return State{}, err
	}

	r.mu.Lock()
	cur := r.runs[mailboxID]
	r.mu.Unlock()

	out := State{AccountID: accountID, Account: account, Total: int(ledger.ImportTotal), Remaining: int(ledger.ImportRemaining), Stored: stored}
	unsynced, refused, err := r.pendingWriteback(ctx, accountID)
	if err != nil {
		return State{}, err
	}
	out.Unsynced, out.Writeback = unsynced, refused
	out.Pages = pages(out.Total, out.Remaining, r.pageSize())
	switch {
	case cur != nil && cur.state == StateFailed:
		out.State, out.Error = StateFailed, cur.err
	case cur != nil && cur.active:
		out.State = StateRunning
	case cur != nil && cur.state == StateRunning && !cur.active:
		// Another worker holds the claim. The ledger is the progress.
		out.State = StateRunning
	case cur != nil && cur.state == StateDone:
		// A mailbox that held no messages closes its ledger with nothing in it, so
		// the run's own answer is what says the import finished.
		out.State = StateDone
	case ledger.ImportFloorUID > 0:
		// Another worker holds the claim: the floor is where its next page goes.
		out.State = StateRunning
	case ledger.LastSeenUID > 0:
		out.State = StateDone
	default:
		out.State = StateIdle
	}
	return out, nil
}

// credentials is the account's IMAP side, with the password opened from the
// reference's enc:v1 format.
type credentials struct {
	host, user, password, mailbox string
	// encryption is the account's stored mode: "ssl", "starttls" or "none". The
	// importer dials with it, so a mailbox the screen saved over STARTTLS is read
	// over STARTTLS.
	encryption string
	port       int
}

// credentials reads what setup stored. A mailbox with no host is not an error
// here: the run starts, the dial fails, and that failure is what the screen shows
// next to the account.
func (r *Runner) credentials(ctx context.Context, accountID int32) (credentials, error) {
	var (
		c    credentials
		host *string
		port *int
		user string
		pass *string
	)
	err := r.Store.DB().QueryRow(ctx, `
		SELECT imap_host, imap_port, COALESCE(imap_encryption, ''), COALESCE(username, ''), password
		FROM account WHERE id = $1`, accountID).Scan(&host, &port, &c.encryption, &user, &pass)
	if errors.Is(err, pgx.ErrNoRows) {
		return c, fmt.Errorf("account %d: %w", accountID, pgx.ErrNoRows)
	}
	if err != nil {
		return c, fmt.Errorf("read account %d: %w", accountID, err)
	}

	c.user, c.mailbox = user, "INBOX"
	c.port = 993
	if port != nil && *port > 0 {
		c.port = *port
	}
	if host != nil {
		c.host = *host
	}
	if pass != nil && *pass != "" {
		if enc.HasPrefix(*pass) {
			opened, oerr := enc.Open(*pass)
			if oerr != nil {
				return c, fmt.Errorf("open the stored mail password: %w", oerr)
			}
			c.password = opened
		} else {
			c.password = *pass
		}
	}
	return c, nil
}

// dial opens the source, TLS by default.
func (r *Runner) dial(c credentials) (sync.Source, io.Closer, error) {
	dial := r.Dial
	if dial == nil {
		dial = dialStored(c.encryption)
	}
	if c.host == "" {
		return nil, nil, fmt.Errorf("%s has no IMAP host: set one before importing", c.user)
	}
	return dial(net.JoinHostPort(c.host, fmt.Sprintf("%d", c.port)), c.user, c.password, c.mailbox)
}

// dialStored is the production dialer, for the mode the account row holds. A
// Client is both the Source and the thing that has to be closed after it.
func dialStored(encryption string) Dialer {
	return func(addr, user, password, mailbox string) (sync.Source, io.Closer, error) {
		client, err := DialStored(addr, user, password, mailbox, encryption)
		if err != nil {
			return nil, nil, err
		}
		return client, client, nil
	}
}

// dialWrite opens the connection the write-back speaks on. It is the same dial as
// the import, narrowed: a Client that cannot carry a write is refused here rather
// than a nil Target reaching the pass.
func (r *Runner) dialWrite(c credentials) (sync.Target, io.Closer, error) {
	dial := r.DialWrite
	if dial == nil {
		stored := dialStored(c.encryption)
		dial = func(addr, user, password, mailbox string) (sync.Target, io.Closer, error) {
			source, closer, err := stored(addr, user, password, mailbox)
			if err != nil {
				return nil, nil, err
			}
			target, ok := source.(sync.Target)
			if !ok {
				_ = closer.Close()
				return nil, nil, fmt.Errorf("%s: this connection cannot carry a write", user)
			}
			return target, closer, nil
		}
	}
	if c.host == "" {
		return nil, nil, fmt.Errorf("%s has no IMAP host: set one before sending changes", c.user)
	}
	return dial(net.JoinHostPort(c.host, fmt.Sprintf("%d", c.port)), c.user, c.password, c.mailbox)
}

// pageSize is the page the CLI runs with, so a resumable run and a hand-run one
// commit the same shape.
func (r *Runner) pageSize() int {
	if r.PageSize <= 0 {
		return 50
	}
	return r.PageSize
}

// pages is how many pages of a mailbox are stored. It comes from the ledger, not
// from a counter here, so a run that resumes after a restart reports the pages the
// database already holds.
func pages(total, remaining, size int) int {
	if total <= 0 || size <= 0 {
		return 0
	}
	done := total - remaining
	if done < 0 {
		done = 0
	}
	return (done + size - 1) / size
}

// writeJSON answers one JSON body. The import routes are the only HTTP this
// package answers, so the helper is local rather than an import of the auth
// package's.
func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		return
	}
}
