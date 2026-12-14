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
	stdsync "sync"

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

// State is what the screen shows for one account's import: where the ledger is,
// and what went wrong if the last run failed.
type State struct {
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

	mu   stdsync.Mutex
	runs map[int32]*run
}

// run is the in-memory half of one mailbox's import.
type run struct {
	state string
	err   string
}

// StartForUser starts the import of the signed-in person's inbox, or resumes the
// one the ledger says is unfinished. Setup calls it once it has made the account,
// and the retry button calls it again; both get the same answer, and running it
// twice does not import twice.
func (r *Runner) StartForUser(ctx context.Context, userID int32) error {
	accountID, _, mailboxID, err := r.accountOf(ctx, userID)
	if err != nil {
		return err
	}
	if mailboxID == 0 {
		if mailboxID, err = r.Store.EnsureInboxMailbox(ctx, accountID); err != nil {
			return err
		}
	}
	return r.start(ctx, accountID, mailboxID)
}

// StateForUser answers what the screen draws for the signed-in person.
func (r *Runner) StateForUser(ctx context.Context, userID int32) (State, error) {
	_, email, mailboxID, err := r.accountOf(ctx, userID)
	if err != nil {
		return State{}, err
	}
	if mailboxID == 0 {
		// No ledger row yet: nothing has asked for an import, which is idle and
		// not an error. The screen offers the button that creates the row.
		return State{Account: email, State: StateIdle}, nil
	}
	return r.state(ctx, mailboxID, email)
}

// accountOf is the signed-in person's primary account, its address, and its INBOX
// row if one exists. A zero mailbox id is normal: setup makes no mailbox, and the
// row appears when something first imports.
func (r *Runner) accountOf(ctx context.Context, userID int32) (int32, string, int32, error) {
	var (
		accountID int32
		email     string
		mailboxID int32
	)
	err := r.Store.DB().QueryRow(ctx, `
		SELECT a.id, COALESCE(a.email, a.username),
		       COALESCE((SELECT m.id FROM mailbox m
		                  WHERE m.account_id = a.id AND m.full_path = 'INBOX'
		                  ORDER BY m.id LIMIT 1), 0)
		FROM account a
		WHERE a.usr_id = $1
		ORDER BY a.is_primary DESC, a.id
		LIMIT 1`, userID).Scan(&accountID, &email, &mailboxID)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, "", 0, ErrNoAccount
	}
	if err != nil {
		return 0, "", 0, fmt.Errorf("find account of user %d: %w", userID, err)
	}
	return accountID, email, mailboxID, nil
}

// Register puts the two routes the setup screen and the progress strip call on
// the server's mux. userOf answers the signed-in person's id; neither route names
// an account itself, so one person cannot start or watch another's import.
func (r *Runner) Register(mux *http.ServeMux, userOf func(*http.Request) (int32, bool)) {
	mux.HandleFunc("GET /api/mail/import", func(w http.ResponseWriter, req *http.Request) {
		userID, ok := signedIn(w, req, userOf)
		if !ok {
			return
		}
		state, err := r.StateForUser(req.Context(), userID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, state)
	})

	// The retry is the same call the setup form makes. It resumes from the
	// ledger, so a mailbox that failed on page 40 starts at page 40.
	mux.HandleFunc("POST /api/mail/import", func(w http.ResponseWriter, req *http.Request) {
		userID, ok := signedIn(w, req, userOf)
		if !ok {
			return
		}
		if err := r.StartForUser(req.Context(), userID); err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		state, err := r.StateForUser(req.Context(), userID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, state)
	})
}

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
	if cur, ok := r.runs[mailboxID]; ok && cur.state == StateRunning {
		r.mu.Unlock()
		return nil
	}
	r.runs[mailboxID] = &run{state: StateRunning}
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
	switch {
	case err == nil:
		cur.state, cur.err = StateDone, ""
	case errors.Is(err, sync.ErrHeld):
		cur.state = StateRunning
	default:
		cur.state, cur.err = StateFailed, err.Error()
	}
}

// state reads the ledger and merges it with what this process knows: the error of
// a run that failed. The ledger is the progress; the memory is only the failure.
func (r *Runner) state(ctx context.Context, mailboxID int32, account string) (State, error) {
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

	out := State{Account: account, Total: int(ledger.ImportTotal), Remaining: int(ledger.ImportRemaining), Stored: stored}
	out.Pages = pages(out.Total, out.Remaining, r.pageSize())
	switch {
	case cur != nil && cur.state == StateFailed:
		out.State, out.Error = StateFailed, cur.err
	case cur != nil && cur.state == StateRunning:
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
