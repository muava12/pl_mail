// Command plmail is the Go server for the plMail port.
//
// This is the P00 scaffold: it answers /healthz, the JMAP session discovery
// routes, the React shell and the built assets. It serves no JMAP methods yet
// and does not touch Postgres yet; both arrive in P01 to P03.
//
// CI covers this tree with gofmt, go vet and go test, and runs the
// //go:build integration suites against a real Postgres with pgvector
// (.github/workflows/ci.yaml).
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/admin"
	"github.com/muava12/pl_mail/server/internal/ai"
	"github.com/muava12/pl_mail/server/internal/attach"
	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/contacts"
	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
	calendarjmap "github.com/muava12/pl_mail/server/internal/jmap/calendar"
	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
	"github.com/muava12/pl_mail/server/internal/mailcrypto"
	"github.com/muava12/pl_mail/server/internal/selftest"
	"github.com/muava12/pl_mail/server/internal/sendqueue"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/webui"
)

func main() {
	// `plmail dbping` answers one question: does the frozen schema answer this
	// binary? It is the readiness check the check scripts and the operator use.
	if len(os.Args) > 1 && os.Args[1] == "dbping" {
		dbping()
		return
	}
	// `plmail set-password` writes a new password into an existing user, which is
	// the way back in when the old one is forgotten. The password itself is on
	// stdin, never in a flag.
	if len(os.Args) > 1 && os.Args[1] == "set-password" {
		setPassword(os.Args[2:])
		return
	}

	// `plmail app-password` mints one app password for one user and prints it once.
	// It is the supported way to give a box a JMAP credential, and the way to keep
	// the file a client reads and the api_token row from drifting apart (#181).
	if len(os.Args) > 1 && os.Args[1] == "app-password" {
		appPassword(os.Args[2:])
		return
	}

	// `plmail imap-import` imports one real mailbox over IMAP. Credentials come
	// from the environment, never from a flag, so they cannot land in shell history.
	if len(os.Args) > 1 && os.Args[1] == "imap-import" {
		imapImport(os.Args[2:])
		return
	}

	// `plmail refresh-flags` re-reads the server's read state for the newest
	// messages, which the first import never asked for.
	if len(os.Args) > 1 && os.Args[1] == "refresh-flags" {
		refreshFlags(os.Args[2:])
		return
	}

	// `plmail delete-uid` removes one message from the server, for proving the
	// vanish path end to end.
	if len(os.Args) > 1 && os.Args[1] == "delete-uid" {
		deleteUID(os.Args[2:])
		return
	}

	// `plmail sweep` compares one mailbox with the server and marks the messages
	// that disappeared as vanished instead of deleting them.
	if len(os.Args) > 1 && os.Args[1] == "sweep" {
		sweepMailbox(os.Args[2:])
		return
	}

	// `plmail contacts-import` reads one CardDAV address book into the contact
	// tables. Credentials come from the environment, never from a flag.
	if len(os.Args) > 1 && os.Args[1] == "contacts-import" {
		contactsImport(os.Args[2:])
		return
	}

	// `plmail import` drives the resumable importer against a mailbox. `--fake`
	// uses an in-memory source, which is what the kill -9 proof drives.
	if len(os.Args) > 1 && os.Args[1] == "import" {
		importMailbox(os.Args[2:])
		return
	}

	addr := flag.String("addr", envOr("PLMAIL_ADDR", ":8099"), "listen address")
	webroot := flag.String("webroot", envOr("PLMAIL_WEBROOT", "web/dist"), "directory holding the built React bundle")
	flag.Parse()

	ui, err := webui.New(*webroot)
	if err != nil {
		log.Fatalf("web ui: %v", err)
	}

	// A restart is a signal, not a kill. The same context ends the send queue and
	// asks the server to stop accepting, so a send that is on the wire when the
	// signal arrives finishes instead of dying with the process (issue #171).
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	mux, err := buildMux(ctx, *addr, ui)
	if err != nil {
		log.Fatalf("jmap: %v", err)
	}

	// Every route sits behind the one chain: the recover, the three headers and
	// the access line (issue #170).
	srv := &http.Server{Addr: *addr, Handler: withMiddleware(mux)}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), shutdownGrace)
		defer cancel()
		if err := srv.Shutdown(shutdown); err != nil {
			log.Printf("shutdown: %v", err)
		}
	}()

	log.Printf("plmail listening on %s (web root %s)", *addr, *webroot)
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		log.Fatalf("listen: %v", err)
	}
}

// shutdownGrace is how long a request in flight has to finish once the process
// has been asked to stop. A request that needs longer is cut, which is what the
// deadline is for.
const shutdownGrace = 20 * time.Second

// sendQueueEvery is how often the queue looks for a send. It is shorter than the
// undo window, so a client that cancels in time really does.
const sendQueueEvery = 30 * time.Second

// sendQueueLoop drains the queue until ctx is done: one pass at once, so a send
// queued before this process started is not held for a tick, then one per
// interval. The pass gets the loop's context, so a cancelled context stops the
// pass it interrupted as well as the loop, and a test can end both without
// waiting out a real shutdown (issue #171).
func sendQueueLoop(ctx context.Context, every time.Duration, pass func(context.Context) error) {
	ticker := time.NewTicker(every)
	defer ticker.Stop()
	for {
		if err := pass(ctx); err != nil {
			log.Printf("sendqueue: %v", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}

func dbping() {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	s, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("dbping: %v", err)
	}
	defer s.Close()

	facts, err := s.SchemaFacts(ctx)
	if err != nil {
		log.Fatalf("dbping: %v", err)
	}
	log.Printf("dbping ok: %d tables, extensions %s", facts.Tables, strings.Join(facts.Extensions, ","))
}

func importMailbox(args []string) {
	fs := flag.NewFlagSet("import", flag.ExitOnError)
	mailboxID := fs.Int("mailbox", 0, "mailbox id to import")
	fakeMsgs := fs.Int("fake-msgs", 20, "messages in the in-memory source")
	pageSize := fs.Int("page", 5, "messages per page")
	delay := fs.Duration("sleep", 0, "delay per stored message, for the kill -9 proof")
	_ = fs.Parse(args)

	ctx := context.Background()
	s, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("import: %v", err)
	}
	defer s.Close()

	s.Blobs = &blob.Store{Dir: envOr("PLMAIL_BLOB_DIR", "var/uploads")}
	src := sync.NewFakeSource(*fakeMsgs)
	src.Delay = *delay
	// A death mid-page is proven by killing the process, so the source does not
	// need to fail on its own here.
	im := &sync.Importer{Store: s, Source: src, PageSize: *pageSize}
	if err := im.Run(ctx, int32(*mailboxID)); err != nil {
		log.Fatalf("import mailbox %d: %v", *mailboxID, err)
	}
	ledger, err := s.Ledger(ctx, int32(*mailboxID))
	if err != nil {
		log.Fatalf("import ledger: %v", err)
	}
	log.Printf("import done: mailbox %d floor=%d lastSeen=%d remaining=%d fetched=%d",
		*mailboxID, ledger.ImportFloorUID, ledger.LastSeenUID, ledger.ImportRemaining, src.DistinctFetched())
}

// requireUsableKey refuses a key that is set and cannot work. A key that is not
// set at all is a supported state, kept where internal/auth reads it: in-process
// sessions and one warning.
func requireUsableKey(raw string) error {
	if _, err := enc.ParseKey(raw); err != nil && !errors.Is(err, enc.ErrNoKey) {
		return err
	}
	return nil
}

// buildMux wires the JMAP surface a client needs before it can show a mailbox:
// session discovery, app-password auth and the two Email methods the read slice
// answers. The React shell and /healthz live on the same mux, so one port serves
// both the client API and the web app.
func buildMux(ctx context.Context, addr string, ui *webui.Handler) (*http.ServeMux, error) {
	// A key that is present and cannot work is a process that fails every decrypt
	// for as long as it runs, which reads as corrupt data. Refuse to start, and
	// say which shape was found without printing any of it (issue #175).
	if err := requireUsableKey(os.Getenv("APP_ENCRYPTION_KEY")); err != nil {
		return nil, err
	}

	st, err := store.Open(ctx, "")
	if err != nil {
		return nil, err
	}

	// A hub turns on the library's /jmap/eventsource route. Without it a client
	// has to poll; with it the app hears about a change once.
	hub := jmapserver.NewHub()

	// One blob directory for both halves of the same file: a part row holds the
	// name the store wrote, and the routes read it back. Two stores with the same
	// directory would also work, one is simpler to reason about.
	blobs := &blob.Store{Dir: envOr("PLMAIL_BLOB_DIR", "var/uploads")}
	st.Blobs = blobs

	sessionKey, stable, err := auth.KeyFromEnv()
	if err != nil {
		st.Close()
		return nil, err
	}
	if !stable {
		log.Printf("auth: sessions live in this process only; set APP_ENCRYPTION_KEY to keep them across a restart")
	}
	sessions := auth.NewSessions(sessionKey)
	authService := auth.NewService(st.DB())

	// No account list is decided here. Every request reads the accounts its
	// credential owns, so an account created after this process started answers
	// on the next call instead of 401 forever (issue #52). A server with no
	// account yet says so once, loudly enough to find in the log, and then keeps
	// answering 401 until first-run setup creates one.
	if known, err := st.AccountsList(ctx); err != nil {
		st.Close()
		return nil, err
	} else if len(known) == 0 {
		log.Printf("jmap: no mail account exists yet; every JMAP request answers 401 until one is created")
	}

	// The mail and calendar handlers answer for the accounts one request proved
	// it owns, so they are built per request rather than once at boot.
	mail := &mailSurface{Store: st, Blobs: blobs, Notify: hub.Notify}
	calendars := calendar.NewReader(st.DB())
	surface := &jmapSurface{
		st:        st,
		svc:       authService,
		mail:      mail,
		calendars: calendars,
		hub:       hub,
		addr:      addr,
	}

	// The queue drains behind the API: EmailSubmission/set records intent, this
	// worker transmits it. Each pass is idempotent — an accepted row is never
	// resent — so a crash costs a retry, not a duplicate. It reads attached files
	// through the same blob store the upload route writes them to.
	worker := &sendqueue.Worker{Store: st, Sender: smtp.Client{}, Blobs: blobs}
	// The write path's crypto step: the keyring this process holds open, and the
	// policies a send settles against before it reaches the transport. The cache
	// is the one the Encryption screen's unlock writes to, so a send that signs
	// and the screen that opens the keyring are the same open, in the same
	// process, and a restart is a keyring that is shut again, which is the
	// state the database has.
	keyringCache := mailcrypto.NewKeyringCache()
	worker.Seal = (&sendqueue.Sealer{Store: st, Keys: keyringCache}).SealForSend
	go sendQueueLoop(ctx, sendQueueEvery, func(ctx context.Context) error {
		_, err := worker.RunOnce(ctx)
		return err
	})

	// The operator's window on this process: the send queue, the lines the logger
	// just wrote, and how many push clients are connected now. The ring is in
	// memory and nothing else, so a restart empties it; the logger keeps writing
	// to stderr beside it, so nothing that reached the process log stops reaching
	// it (issue #32).
	logs := admin.NewRing(admin.DefaultLogCapacity)
	log.SetOutput(io.MultiWriter(os.Stderr, logs))
	push := admin.NewPush()

	mux := http.NewServeMux()
	// The whole JMAP surface sits behind one handler that proves the request's
	// credential before it reads anything: session discovery, /jmap/api/, upload,
	// download and the event stream. The push counter sits outside that handler
	// because the event stream answers from the moment it is opened until the
	// client goes, which is the interval an operator wants counted.
	mux.Handle("/.well-known/jmap", surface)
	mux.Handle("/jmap/", push.Middleware(surface))
	// Attachment bytes. Registered on the same mux as the JMAP surface's
	// method-less /jmap/download/ route and more specific than it, so Go's mux
	// sends a GET here and the library's octet-stream answer stays for every
	// other method.
	attachments := &attach.Server{
		Store: st,
		Blobs: blobs,
		Auth: func(ctx context.Context, username, token string) (int32, bool) {
			return authenticate(ctx, st, authService, username, token)
		},
		// A body the reader draws names /mail/attachment/{id} for every cid image
		// it carries, and the browser that draws it holds a session cookie. The
		// account comes from that cookie, never from the path.
		Session: func(r *http.Request) (int32, bool) {
			user, ok := sessionUser(r, sessions, authService)
			if !ok {
				return 0, false
			}
			return viewAccount(r.Context(), authService, user)
		},
	}
	attachments.Register(mux)
	// The import that fills the inbox runs in this process, and it is the same
	// sync.Importer the `plmail imap-import` subcommand runs over the client in
	// internal/imap. Setup starts it (#75), and the two routes below are what the
	// progress strip and its retry button read and call. Both resolve the mailbox
	// from the session's own account, never from a parameter.
	importer := &imap.Runner{Store: st}
	importer.Register(mux, func(r *http.Request) (int32, bool) {
		user, ok := sessionUser(r, sessions, authService)
		if !ok {
			return 0, false
		}
		return user.ID, true
	})
	// The browser signs in with a password and gets a sealed cookie; a mail
	// client keeps using an app password on the JMAP surface above. Neither
	// surface accepts the other's credential.
	authHandler := auth.NewHandler(authService, sessions)
	authHandler.Import = importer.StartForUser
	authHandler.Register(mux)
	// The shell paints the signed-in person's appearance from their user row, and
	// these are the routes the settings screen saves it with.
	ui.SetAppearance(st.DB(), sessions).Register(mux)
	// The two screens #89 adds: the filters a person writes, and the vacation
	// responder their correspondents get while they are away. Same session cookie
	// as the appearance route, and the same rule that the account comes from the
	// session and never from a parameter.
	(&webui.MailSettings{Store: st, Sessions: sessions}).Register(mux)
	// Settings → Integrations (#94): the OAuth client id, secret and redirect URI a
	// provider needs before anyone can connect it, and the authorize/return pair
	// that uses them. requestBaseURL is handed in rather than reimplemented, so the
	// redirect URI the screen prints is built from the origin this server answers
	// on, the same one the JMAP session document names.
	(&webui.Integrations{Store: st, Sessions: sessions, BaseURL: requestBaseURL}).Register(mux)
	// Settings → Encryption (#137): the keyring a person stands up and opens, the
	// keys it holds, and the recipients' keys and policies the send path seals
	// against. The same session cookie, the same rule that the person comes from
	// the session, and the keyring cache the worker's seal step reads, so the
	// screen's unlock and the send's signature are the one open this process holds.
	(&webui.Crypto{Store: st, Sessions: sessions, Keys: keyringCache}).Register(mux)
	// Settings → Profile (#159): the name, the picture and the saved handwritten
	// signature. Same session cookie and the same rule that the person comes from
	// it; the two files go in the one blob directory the store already writes to.
	(&webui.Profile{Store: st.DB(), Pictures: blobs, Sessions: sessions}).Register(mux)
	// Settings → Assistant (#38): the model endpoint, its token and the two feature
	// switches, plus the summary and search-by-meaning routes the same card calls.
	// The same session cookie as the settings routes above; the write route refuses
	// everybody but the operator on its own, and the token is never read back.
	(&ai.Handler{Repo: ai.Store{Src: st.DB()}, Sessions: sessions}).Register(mux)
	// The composer writes a draft through the same Email/set and
	// EmailSubmission/set the JMAP surface answers; this route is the browser's
	// way in, and it takes the session cookie the JMAP surface refuses. The
	// account comes from that session, so a signed-in person writes into the one
	// account they own.
	drafts := &mailjmap.Drafts{
		// The routes name the account themselves, so the handler they call
		// through carries no account list of its own.
		Mail: mail.handler(nil),
		// Attached files land in the same store the import and the JMAP upload
		// route use, so a draft's attachment is one file with one row.
		Blobs: blobs,
		Account: func(r *http.Request) (int32, bool) {
			user, ok := sessionUser(r, sessions, authService)
			if !ok {
				return 0, false
			}
			return viewAccount(r.Context(), authService, user)
		},
	}
	drafts.Register(mux)
	// Reply, forward, the identity's signature and the files a draft carries: the
	// same browser surface, because it is the same window.
	drafts.RegisterCompose(mux)
	// The folder tree, its three writes and filing a message into a folder reach
	// the browser the same way and for the same reason (#88): the routes call
	// Mailbox/get, Mailbox/set and Email/set, and the account comes from the
	// session cookie rather than from a parameter.
	folders := &mailjmap.Folders{
		Mail: drafts.Mail,
		Account: func(r *http.Request) (int32, bool) {
			user, ok := sessionUser(r, sessions, authService)
			if !ok {
				return 0, false
			}
			return viewAccount(r.Context(), authService, user)
		},
	}
	folders.Register(mux)
	// The month view reads its month in one request, from the same frozen tables
	// the JMAP methods read. It is a read-only view route, not a second API: the
	// browser holds no app password, so the JMAP surface cannot be its source.
	// Both view routes read one person's mail, so both demand that person's
	// session cookie and both answer only the accounts that person owns.
	guard := requireSession(sessions, authService)
	mux.HandleFunc("GET /api/calendar/events", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		account, ok := viewAccount(r.Context(), authService, user)
		if !ok {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read a calendar for"})
			return
		}
		handleCalendarMonth(calendars, account)(w, r)
	}))
	// The mail list's search box reads its rows here, for the reason the month
	// view does: it runs Email/query then SearchSnippet/get inside this process.
	mux.HandleFunc("GET /api/mail/search", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		accounts, err := authService.AccountsOf(r.Context(), user.ID)
		if err != nil || len(accounts) == 0 {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read mail for"})
			return
		}
		handleMailSearch(mail.handler(accounts), accounts[0].ID)(w, r)
	}))
	// The inbox list and the thread view read their rows here, for the reason the
	// search box does: they run Mailbox/get, Email/query and Email/get inside this
	// process, so the browser never needs an app password. Both name the account
	// the session owns, never another person's.
	mux.HandleFunc("GET /api/mail/list", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		accounts, err := authService.AccountsOf(r.Context(), user.ID)
		if err != nil || len(accounts) == 0 {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read mail for"})
			return
		}
		handleMailList(mail.handler(accounts), st, accounts[0].ID)(w, r)
	}))
	mux.HandleFunc("GET /api/mail/thread", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		accounts, err := authService.AccountsOf(r.Context(), user.ID)
		if err != nil || len(accounts) == 0 {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read mail for"})
			return
		}
		handleMailThread(mail.handler(accounts), st, accounts[0].ID)(w, r)
	}))
	// The composer's address autocomplete reads the contact tables the CardDAV
	// importer wrote, for the reason the search box is a route of its own: the
	// browser holds no app password, so the JMAP surface cannot be its source.
	// The query is scoped to the signed-in person, never to the default account.
	mux.HandleFunc("GET /api/contacts/autocomplete", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		handleContactAutocomplete(&contacts.Reader{Pool: st.DB()}, user)(w, r)
	}))
	// The operator screen reads what the whole instance is doing, so it asks a
	// second question after the session: does this user carry ROLE_ADMIN? The
	// answer comes from the "user".roles column through internal/admin, and the
	// routes answer 401 without a session and 403 with one that is not an operator.
	// The self test's queue numbers come from the same query the queue screen
	// reads, so the two screens cannot disagree about what is waiting (#95).
	selfTest := func(ctx context.Context) selftest.Report {
		return selftest.Run(ctx, selftest.Options{
			Source: st.DB(),
			Push:   push.Open,
			// The file the deployment hands its JMAP clients. It is read from the
			// environment the box sets, so the row compares the file a client points
			// at with the api_token rows this process authenticates against (#181).
			AppPasswordFile: os.Getenv("PLMAIL_APP_PASSWORD_FILE"),
			Queue: func(ctx context.Context) (selftest.Queue, error) {
				queue, err := admin.LoadQueue(ctx, st.DB())
				if err != nil {
					return selftest.Queue{}, err
				}
				return selftest.Queue{
					Pending:              queue.Pending,
					OldestPendingSeconds: queue.OldestPendingSeconds,
				}, nil
			},
		})
	}
	(&admin.Handler{Source: st.DB(), Sessions: sessions, Logs: logs, Push: push, SelfTest: selfTest}).Register(mux)
	registerWebRoutes(mux, ui)
	return mux, nil
}

// registerWebRoutes puts the health check, the built assets and the React shell on
// the mux. buildMux and its test both call it, so the test drives the routes the
// binary serves.
func registerWebRoutes(mux *http.ServeMux, ui *webui.Handler) {
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", ui.Assets()))
	// The icons and the web manifest, before the shell: a browser asks for all of
	// them on its own, and the catch-all below answers HTML to anything it does
	// not recognise, which a browser then draws as a broken tab.
	ui.RegisterBrand(mux)
	// Not "GET /": the JMAP surface registers a method-less "/jmap/" prefix, and
	// Go's mux refuses a route that is more specific in method yet more general in
	// path. A method-less catch-all defers the method check to the handler.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		ui.Shell(w, r)
	})
}

// maxJMAPRequest caps the body the scoping check reads before the library reads
// the same bytes. It is the size the library advertises to a client
// (go-jmapserver@v0.1.4 server.go:203), so a request a client was allowed to send
// is never cut short by this check.
const maxJMAPRequest = 10_000_000

// jmapSurface answers the JMAP surface for the account a request's credential
// proves, and for no other.
//
// go-jmapserver@v0.1.4 takes one Handler for the whole server, and its Handler
// interface carries no user (server.go:58-72): the account a request proved
// lives in a request context only the library's session route reads. A handler
// scoped to one person therefore has to exist before the library reads the
// request, so the library's mux is built per request from that person's
// accounts. The cost is one small ServeMux per request; the alternative, one
// shared handler, would have to hold mutable state and race.
//
// The method route itself is this package's (jmap_api.go), because the library's
// writer drops the request's context and the type of every method error. The
// library keeps the session document, upload, download and the event stream.
type jmapSurface struct {
	st        *store.Store
	svc       *auth.Service
	mail      *mailSurface
	calendars *calendar.Reader
	hub       *jmapserver.Hub
	addr      string
}

func (j *jmapSurface) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	// A browser's preflight carries no credential, and the library's own CORS
	// answer runs only after this check.
	if r.Method == http.MethodOptions {
		w.Header().Set("Access-Control-Allow-Origin", "*")
		w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	username, password := credentialPair(r)
	accounts, ok := ownedAccounts(r.Context(), j.st, j.svc, username, password)
	if !ok {
		// RFC 8620 has every JMAP error come back as a problem document; a bare
		// text/plain 401 is what the library answers, and no JMAP client can read
		// it (#58). The challenge stays the one a JMAP client expects.
		w.Header().Set("WWW-Authenticate", `Bearer realm="jmap"`)
		writeProblem(w, http.StatusUnauthorized,
			"urn:ietf:params:jmap:error:unauthorized", "Invalid or revoked app password.")
		return
	}

	// The calendar slice answers CalendarEvent/* from the frozen calendar tables.
	// The library takes one Handler for every method, so a router carries both
	// packages; it forwards the blob methods too, which keeps /jmap/upload/
	// registered.
	router := &calendarjmap.Router{
		Mail:     j.mail.handler(accounts),
		Calendar: &calendarjmap.Handler{Reader: j.calendars, AccountList: jmapAccounts(accounts)},
	}

	// An upload is filed under the account its URL names, which is the one thing
	// the library's own upload route cannot do (#174).
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/jmap/upload/") {
		j.serveUpload(w, r, accounts)
		return
	}

	// The method route is answered by this package rather than the library: the
	// library's writer runs every call on a background context and stamps every
	// method error as serverFail (#188, #193), and both are decided here.
	if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/jmap/api/") {
		// A call that names an account this credential does not own is refused
		// before any handler sees the id, because its own type has to reach the
		// client.
		if j.refuseForeignCalls(w, r, accounts) {
			return
		}
		j.serveAPI(w, r, router)
		return
	}

	primary := jmap.ID(strconv.Itoa(int(accounts[0].ID)))
	cfg := jmapserver.Config{
		ListenAddr: j.addr,
		// The session document's URLs are absolute, so they have to name the
		// origin this client reached. The listen address cannot: PLMAIL_ADDR=:8099
		// has no host, and the library turns it into http://:8099 (issue #52).
		BaseURL: requestBaseURL(r),
		// The pair that reaches this mux was proved for this request already.
		// Only that exact pair passes: a second credential must not widen the
		// scope of the answer.
		AuthFunc: func(gotUsername, gotPassword string) (jmap.ID, bool) {
			if gotUsername != username || gotPassword != password {
				return "", false
			}
			return primary, true
		},
	}
	jmapserver.NewMux(cfg, router, j.hub).ServeHTTP(w, r)
}

// requestBaseURL is the origin a client used to reach this server: the scheme the
// request proves, and the Host the client sent. X-Forwarded-Proto wins over the
// connection only when it names one of the two schemes this server can speak, so
// a junk header cannot write a junk URL into the session document.
//
// It returns empty when a request carries no host at all. The library then falls
// back to the listen address, which is the best a hostless request can do.
func requestBaseURL(r *http.Request) string {
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	switch forwarded := strings.ToLower(strings.TrimSpace(r.Header.Get("X-Forwarded-Proto"))); forwarded {
	case "http", "https":
		scheme = forwarded
	}
	host := r.Host
	if host == "" {
		host = r.URL.Host
	}
	if host == "" {
		return ""
	}
	return scheme + "://" + host
}

// jmapCall is one method call as a client sent it: the method's name, the account
// it names, and the id its response must carry.
type jmapCall struct {
	name      string
	accountID string
	callID    string
}

// refuseForeignCalls answers a request that names an account this credential
// does not own, and reports whether it wrote that answer.
//
// The route that answers the calls types its own method errors (jmap_api.go), so a
// handler could raise accountNotFound unaided. This check still runs before the
// body reaches any handler: a foreign id stays out of every package, the body is
// bounded before it is read whole, and a client gets one answer per call it sent.
func (j *jmapSurface) refuseForeignCalls(w http.ResponseWriter, r *http.Request, accounts []auth.Account) bool {
	body, err := io.ReadAll(io.LimitReader(r.Body, maxJMAPRequest+1))
	if err != nil {
		http.Error(w, "bad request", http.StatusBadRequest)
		return true
	}
	if len(body) > maxJMAPRequest {
		// Refused rather than forwarded in part: a truncated envelope is not the
		// request the client sent, and guessing is worse than saying so.
		http.Error(w, "request too large", http.StatusRequestEntityTooLarge)
		return true
	}
	// The library answers from these bytes, so they go back on the request.
	r.Body = io.NopCloser(bytes.NewReader(body))

	owned := make(map[string]bool, len(accounts))
	for _, a := range accounts {
		owned[strconv.Itoa(int(a.ID))] = true
	}

	responses := foreignRefusal(parseCalls(body), owned)
	if responses == nil {
		return false
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"sessionState":    "0",
		"methodResponses": responses,
	})
	return true
}

// parseCalls reads the method calls a request carries. A call this cannot read is
// skipped: the library answers a malformed envelope itself.
func parseCalls(body []byte) []jmapCall {
	var req struct {
		MethodCalls []json.RawMessage `json:"methodCalls"`
	}
	if err := json.Unmarshal(body, &req); err != nil {
		return nil
	}
	calls := make([]jmapCall, 0, len(req.MethodCalls))
	for _, raw := range req.MethodCalls {
		var call [3]json.RawMessage
		if json.Unmarshal(raw, &call) != nil {
			continue
		}
		var c jmapCall
		_ = json.Unmarshal(call[0], &c.name)
		_ = json.Unmarshal(call[2], &c.callID)
		var envelope struct {
			AccountID json.RawMessage `json:"accountId"`
		}
		_ = json.Unmarshal(call[1], &envelope)
		_ = json.Unmarshal(envelope.AccountID, &c.accountID)
		calls = append(calls, c)
	}
	return calls
}

// foreignRefusal is the answer for a request that names an account this credential
// does not own, or nil when every call stays in scope. It answers one response
// per call: the calls that named a foreign account carry accountNotFound, and the
// rest say why they did not run.
func foreignRefusal(calls []jmapCall, owned map[string]bool) []any {
	foreign := false
	for _, c := range calls {
		if c.accountID != "" && !owned[c.accountID] {
			foreign = true
		}
	}
	if !foreign {
		return nil
	}

	responses := make([]any, 0, len(calls))
	for _, c := range calls {
		if c.accountID != "" && !owned[c.accountID] {
			responses = append(responses, []any{c.name, map[string]string{
				"type":        mailjmap.CodeAccountNotFound,
				"description": `No account "` + c.accountID + `" for this user.`,
			}, c.callID})
			continue
		}
		responses = append(responses, []any{c.name, map[string]string{
			"type":        mailjmap.CodeServerFail,
			"description": "This request names an account that is not yours.",
		}, c.callID})
	}
	return responses
}

// imapImport imports one real mailbox into an existing mailbox row.
func imapImport(args []string) {
	fs := flag.NewFlagSet("imap-import", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox to import")
	mailboxID := fs.Int("mailbox-id", 0, "row id in the mailbox table")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *mailboxID == 0 {
		log.Fatal("imap-import: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -mailbox-id")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	defer st.Close()
	// A real import keeps each part's bytes, so an attachment stays downloadable
	// after the mailbox is fetched. Without a directory the rows land with an
	// empty storage_path and the routes answer 404.
	st.Blobs = &blob.Store{Dir: envOr("PLMAIL_BLOB_DIR", "var/uploads")}

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	defer client.Close()

	stop := make(chan struct{})
	go func() {
		t := time.NewTicker(10 * time.Second)
		defer t.Stop()
		for {
			select {
			case <-stop:
				return
			case <-t.C:
				if l, err := st.Ledger(ctx, int32(*mailboxID)); err == nil {
					if n, err := st.CountMessages(ctx, int32(*mailboxID)); err == nil {
						log.Printf("progress: top=%d stored=%d", l.LastSeenUID, n)
					}
				}
			}
		}
	}()
	defer close(stop)

	im := &sync.Importer{Store: st, Source: client, PageSize: 50}
	if err := im.Run(ctx, int32(*mailboxID)); err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	ledger, err := st.Ledger(ctx, int32(*mailboxID))
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	count, err := st.CountMessages(ctx, int32(*mailboxID))
	if err != nil {
		log.Fatalf("imap-import: %v", err)
	}
	log.Printf("imap-import done: mailbox %d top=%d messages=%d", *mailboxID, ledger.LastSeenUID, count)
}

// sweepMailbox marks messages that left the server as vanished, then refreshes
// the folder counters.
func sweepMailbox(args []string) {
	fs := flag.NewFlagSet("sweep", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox to sweep")
	mailboxID := fs.Int("mailbox-id", 0, "row id in the mailbox table")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *mailboxID == 0 {
		log.Fatal("sweep: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -mailbox-id")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	defer st.Close()

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	defer client.Close()

	uids, err := client.UIDs(ctx, 1, ^uint32(0), 0)
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	keep := make(map[uint32]struct{}, len(uids))
	for _, u := range uids {
		keep[u] = struct{}{}
	}

	marked, err := st.MarkVanished(ctx, int32(*mailboxID), keep)
	if err != nil {
		log.Fatalf("sweep: %v", err)
	}
	if err := st.RefreshMailboxCounts(ctx, int32(*mailboxID)); err != nil {
		log.Fatalf("sweep: %v", err)
	}
	log.Printf("sweep done: on server %d, vanished now %d", len(uids), marked)
}

func deleteUID(args []string) {
	fs := flag.NewFlagSet("delete-uid", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox")
	uid := fs.Uint("uid", 0, "uid to delete")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *uid == 0 {
		log.Fatal("delete-uid: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -uid")
	}

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("delete-uid: %v", err)
	}
	defer client.Close()

	if err := client.DeleteUID(context.Background(), uint32(*uid)); err != nil {
		log.Fatalf("delete-uid: %v", err)
	}
	log.Printf("delete-uid done: uid %d removed from %s", *uid, *mailboxName)
}

func refreshFlags(args []string) {
	fs := flag.NewFlagSet("refresh-flags", flag.ExitOnError)
	host := fs.String("host", envOr("IMAP_HOST", ""), "IMAP host")
	port := fs.String("port", envOr("IMAP_PORT", "993"), "IMAP port")
	mailboxName := fs.String("mailbox", envOr("IMAP_MAILBOX", "INBOX"), "mailbox")
	mailboxID := fs.Int("mailbox-id", 0, "row id in the mailbox table")
	limit := fs.Int("limit", 50, "how many of the newest messages to refresh")
	_ = fs.Parse(args)

	user := os.Getenv("IMAP_USER")
	password := os.Getenv("IMAP_PASSWORD")
	if *host == "" || user == "" || password == "" || *mailboxID == 0 {
		log.Fatal("refresh-flags: set IMAP_HOST, IMAP_USER, IMAP_PASSWORD and pass -mailbox-id")
	}

	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("refresh-flags: %v", err)
	}
	defer st.Close()

	client, err := imap.DialTLS(net.JoinHostPort(*host, *port), user, password, *mailboxName)
	if err != nil {
		log.Fatalf("refresh-flags: %v", err)
	}
	defer client.Close()

	uids, err := client.UIDs(ctx, 1, ^uint32(0), *limit)
	if err != nil {
		log.Fatalf("refresh-flags: %v", err)
	}
	seen := 0
	for _, uid := range uids {
		fetched, ferr := client.Fetch(ctx, uid)
		if ferr != nil {
			log.Fatalf("refresh-flags: uid %d: %v", uid, ferr)
		}
		read := false
		for _, f := range fetched.Flags {
			if f == "\\Seen" {
				read = true
			}
		}
		if err := st.SetSeenByUID(ctx, int32(*mailboxID), uid, read); err != nil {
			log.Fatalf("refresh-flags: uid %d: %v", uid, err)
		}
		if read {
			seen++
		}
	}
	if err := st.RefreshMailboxCounts(ctx, int32(*mailboxID)); err != nil {
		log.Printf("refresh-flags: counters: %v", err)
	}
	log.Printf("refresh-flags done: %d messages, %d seen on the server", len(uids), seen)
}

// mailSurface carries what a mail handler needs. A handler is built from it once
// per request, for the accounts that request proved it owns.
type mailSurface struct {
	Store  *store.Store
	Blobs  *blob.Store
	Notify func()
}

// handler answers only these accounts. A nil list answers no account at all,
// which is what the routes that name their own account need.
func (m *mailSurface) handler(accounts []auth.Account) *mailjmap.Handler {
	return &mailjmap.Handler{
		Store:          m.Store,
		AccountList:    jmapAccounts(accounts),
		Notify:         m.Notify,
		Blobs:          m.Blobs,
		DefaultAccount: firstAccountID(accounts),
	}
}

// jmapAccounts renders the store's rows as the account objects the library
// advertises and the handlers check a call against.
func jmapAccounts(accounts []auth.Account) []jmapserver.Account {
	list := make([]jmapserver.Account, 0, len(accounts))
	for _, a := range accounts {
		list = append(list, jmapserver.Account{ID: jmap.ID(strconv.Itoa(int(a.ID))), Name: a.Email})
	}
	return list
}

// firstAccountID is the account a surface reads when it names none of its own,
// and zero when the person owns no account.
func firstAccountID(accounts []auth.Account) int32 {
	if len(accounts) == 0 {
		return 0
	}
	return accounts[0].ID
}

// viewAccount is the account a signed-in person's view routes read.
func viewAccount(ctx context.Context, svc *auth.Service, user auth.User) (int32, bool) {
	accounts, err := svc.AccountsOf(ctx, user.ID)
	if err != nil || len(accounts) == 0 {
		return 0, false
	}
	return accounts[0].ID, true
}

// authenticate resolves an app password to the one account it may act on.
//
// The attachment routes share this with the JMAP surface, so a credential opens
// the same account everywhere: the account the token's user owns, never the
// first account on the server.
func authenticate(ctx context.Context, st *store.Store, svc *auth.Service, username, password string) (int32, bool) {
	accounts, ok := ownedAccounts(ctx, st, svc, username, password)
	if !ok {
		return 0, false
	}
	return accounts[0].ID, true
}

// ownedAccounts proves an app password and returns the accounts its user owns.
//
// It runs on every request rather than once at boot: an account created while the
// server runs has to answer on the next call (issue #52), and a credential whose
// user owns no account answers 401 rather than somebody else's mail.
func ownedAccounts(ctx context.Context, st *store.Store, svc *auth.Service, username, token string) ([]auth.Account, bool) {
	userID, ok, err := st.AuthAppPassword(ctx, username, token)
	if err != nil || !ok {
		return nil, false
	}
	accounts, err := svc.AccountsOf(ctx, userID)
	if err != nil || len(accounts) == 0 {
		return nil, false
	}
	return accounts, true
}

// credentialPair reads the credential pair the JMAP library reads
// (go-jmapserver@v0.1.4 server.go:175-198): a Bearer token is either
// "username:password" or a bare token, and Basic carries the pair on its own. A
// bare token has no username to compare, which AuthAppPassword also accepts.
func credentialPair(r *http.Request) (username, password string) {
	if raw := r.Header.Get("Authorization"); strings.HasPrefix(raw, "Bearer ") {
		return tokenPair(strings.TrimPrefix(raw, "Bearer "))
	}
	if username, password, ok := r.BasicAuth(); ok {
		return username, password
	}
	return tokenPair(r.URL.Query().Get("access_token"))
}

// tokenPair splits "username:password" and reads a bare token as a password with
// no username, which is what the library does with it.
func tokenPair(token string) (username, password string) {
	if username, password, ok := strings.Cut(token, ":"); ok {
		return username, password
	}
	return "", token
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// requireSession answers 401 for a browser with no sealed session, so a view route
// cannot read a mailbox or a calendar for an anonymous request, and hands the
// person it names to the route. The cookie is opened here and by webui, and
// nowhere else: the JMAP surface keeps its app-password auth, and neither
// credential opens the other surface.
func requireSession(sessions *auth.Sessions, svc *auth.Service) func(func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
	return func(next func(http.ResponseWriter, *http.Request, auth.User)) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			user, ok := sessionUser(r, sessions, svc)
			if !ok {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
				return
			}
			next(w, r, user)
		}
	}
}

// sessionUser resolves the cookie to the user it names. A cookie for a row that is
// gone is no session, and so is one minted for a password the row no longer
// carries: the two questions the auth routes ask of a session are asked here too,
// with one answer.
func sessionUser(r *http.Request, sessions *auth.Sessions, svc *auth.Service) (auth.User, bool) {
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return auth.User{}, false
	}
	sess, err := sessions.Open(c.Value)
	if err != nil {
		return auth.User{}, false
	}
	user, err := svc.UserByID(r.Context(), sess.UserID)
	if err != nil {
		return auth.User{}, false
	}
	if !sessions.Match(sess, user.PasswordHash) {
		return auth.User{}, false
	}
	return user, true
}

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok"))
}

// handleContactAutocomplete answers GET /api/contacts/autocomplete?q=…
//
// The rows are the addresses the CardDAV importer wrote, ranked in the package
// that owns the ordering rule. The owner comes from the session cookie and not
// from a query parameter: an address book belongs to one person, and a route that
// took an id would let any signed-in person read another's contacts.
func handleContactAutocomplete(reader *contacts.Reader, user auth.User) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		suggestions, err := reader.Suggest(ctx, user.ID, r.URL.Query().Get("q"))
		if err != nil {
			log.Printf("contacts autocomplete: %v", err)
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "The address book is not answering."})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"suggestions": suggestions})
	}
}

// contactsImport reads one CardDAV address book into the contact tables.
//
// Credentials arrive in CARDDAV_USER and CARDDAV_PASSWORD, never in a flag, so
// they cannot land in shell history. The report is the importer's own answer:
// what it added, what it left alone, and every address two contacts share.
func contactsImport(args []string) {
	fs := flag.NewFlagSet("contacts-import", flag.ExitOnError)
	bookURL := fs.String("book", os.Getenv("CARDDAV_BOOK_URL"), "CardDAV collection url")
	name := fs.String("name", "", "label for the address book")
	userID := fs.Int("user", 0, "the user the contacts belong to")
	_ = fs.Parse(args)

	username := os.Getenv("CARDDAV_USER")
	password := os.Getenv("CARDDAV_PASSWORD")
	if *bookURL == "" || username == "" || password == "" || *userID == 0 {
		log.Fatal("contacts-import: set CARDDAV_BOOK_URL, CARDDAV_USER, CARDDAV_PASSWORD and pass -user")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	st, err := store.Open(ctx, "")
	if err != nil {
		log.Fatalf("contacts-import: %v", err)
	}
	defer st.Close()

	client := &contacts.Client{BookURL: *bookURL, Username: username, Password: password}
	resources, err := client.Book(ctx)
	if err != nil {
		log.Fatalf("contacts-import: %v", err)
	}

	importer := &contacts.Importer{Pool: st.DB()}
	result, err := importer.Import(ctx, contacts.Book{
		Owner:    int32(*userID),
		RemoteID: *bookURL,
		Name:     *name,
	}, resources)
	if err != nil {
		log.Fatalf("contacts-import: %v", err)
	}

	out, _ := json.MarshalIndent(result, "", "  ")
	log.Printf("contacts-import: book %d: %d added, %d updated, %d unchanged, %d duplicate address(es)\n%s",
		result.BookID, result.Added, result.Updated, result.Unchanged, len(result.Duplicates), out)
}

// monthOccurrence is one instance as the month grid draws it. Start and End are
// instants; StartDate is the date of the cell the instance sits in, read in the
// viewer's zone, so the grid never has to re-derive a date from an instant.
type monthOccurrence struct {
	EventID      string `json:"eventId"`
	CalendarID   string `json:"calendarId"`
	Title        string `json:"title"`
	Location     string `json:"location,omitempty"`
	Color        string `json:"color"`
	Start        string `json:"start"`
	End          string `json:"end"`
	StartDate    string `json:"startDate"`
	EndDate      string `json:"endDate"`
	AllDay       bool   `json:"allDay"`
	TimeZone     string `json:"timeZone,omitempty"`
	RecurrenceID string `json:"recurrenceId,omitempty"`
}

// monthCalendar is one calendar row the month view can draw.
type monthCalendar struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Visible bool   `json:"visible"`
}

// handleCalendarMonth answers GET /api/calendar/events?month=YYYY-MM&tz=Zone with
// /one month of occurrences, expanded from the events' rules.
//
// It exists because the browser holds no app password: the JMAP surface is for
// clients that authenticate, and this view route reads the same frozen tables
// through the same package. It answers one account: the one the session's user
// owns, which the route resolves before it calls this.
func handleCalendarMonth(reader *calendar.Reader, accountID int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		zone := r.URL.Query().Get("tz")
		viewer := calendar.LoadLocation(zone)

		month := r.URL.Query().Get("month")
		if month == "" {
			month = time.Now().In(viewer).Format("2006-01")
		}
		window, err := calendar.ParseMonth(month, zone)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		userID, err := reader.UserOfAccount(ctx, accountID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read a calendar for"})
			return
		}

		calendars, err := reader.Calendars(ctx, userID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "calendar list unreadable"})
			return
		}

		colors := make(map[int32]string, len(calendars))
		visible := make([]int32, 0, len(calendars))
		list := make([]monthCalendar, 0, len(calendars))
		for _, c := range calendars {
			colors[c.ID] = c.Color
			if c.Visible {
				visible = append(visible, c.ID)
			}
			list = append(list, monthCalendar{
				ID:      strconv.Itoa(int(c.ID)),
				Name:    c.Name,
				Color:   c.Color,
				Visible: c.Visible,
			})
		}

		instances, err := reader.Instances(ctx, calendar.Query{
			UserID:      userID,
			CalendarIDs: visible,
			Window:      window,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "calendar events unreadable"})
			return
		}

		occurrences := make([]monthOccurrence, 0, len(instances))
		for _, item := range instances {
			start := item.Event.Instant(item.Occurrence.Start)
			end := item.Event.Instant(item.Occurrence.End)

			// An all-day event has no instant: its dates are the wall clock its row
			// stores, and reading them in the viewer's zone would move the event a
			// day for anyone west of the calendar.
			startDate, endDate := start.In(viewer).Format("2006-01-02"), end.In(viewer).Format("2006-01-02")
			if item.Event.AllDay {
				startDate = item.Occurrence.Start.Format("2006-01-02")
				endDate = item.Occurrence.End.Format("2006-01-02")
			}

			occurrences = append(occurrences, monthOccurrence{
				EventID:      strconv.Itoa(int(item.Event.ID)),
				CalendarID:   strconv.Itoa(int(item.Event.CalendarID)),
				Title:        item.Event.Title,
				Location:     item.Event.Location,
				Color:        colors[item.Event.CalendarID],
				Start:        start.UTC().Format(time.RFC3339),
				End:          end.UTC().Format(time.RFC3339),
				StartDate:    startDate,
				EndDate:      endDate,
				AllDay:       item.Event.AllDay,
				TimeZone:     item.Event.TimeZone,
				RecurrenceID: item.Occurrence.RecurrenceID.Format("2006-01-02T15:04:05"),
			})
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"month":       window.From.Format("2006-01"),
			"window":      map[string]string{"from": window.From.UTC().Format(time.RFC3339), "to": window.To.UTC().Format(time.RFC3339)},
			"calendars":   list,
			"occurrences": occurrences,
		})
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// writeProblem answers with the problem document RFC 8620 asks for: a JMAP
// client parses the type and the detail, and cannot parse a text/plain body.
func writeProblem(w http.ResponseWriter, status int, typ, detail string) {
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   typ,
		"status": status,
		"detail": detail,
	})
}
