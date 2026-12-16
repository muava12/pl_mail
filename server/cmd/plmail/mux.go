package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"os"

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
	jmapcalendar "github.com/muava12/pl_mail/server/internal/jmap/calendar"
	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
	mailcrypto "github.com/muava12/pl_mail/server/internal/mailcrypto"
	"github.com/muava12/pl_mail/server/internal/push"
	"github.com/muava12/pl_mail/server/internal/selftest"
	"github.com/muava12/pl_mail/server/internal/sendqueue"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
	mailsync "github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/webui"
)

// The route wiring: one mux, the JMAP surface, the browser's session routes and the
// operator's screen. buildMux builds it and its test drives it, so a route added here
// is a route the test sees.

// pushNotifier is what one change to a mailbox does: wake the open streams, then
// wake the endpoint pass. Both, from one function, because a client that hears
// about a change over the event stream and a phone that has to fetch for it are
// answering the same event (issue #217).
func pushNotifier(hub *jmapserver.Hub, pushes *push.Dispatcher) func() {
	return func() {
		hub.Notify()
		pushes.Wake()
	}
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
	authService := auth.NewService(st)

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

	// The delivery pass for UnifiedPush (#217). It hangs off the same hub the
	// EventSource stream does: a change calls Notify, the hub wakes the open
	// streams, and the dispatcher wakes whatever endpoints the frozen
	// jmap_push_subscription table holds. One pass per change, and a buffered
	// channel of one turns a batch of writes into a single wake-up.
	pushes := push.NewDispatcher(st, &push.Guard{})
	go pushes.Run(ctx)

	// The mail and calendar handlers answer for the accounts one request proved
	// it owns, so they are built per request rather than once at boot.
	mail := &mailSurface{Store: st, Blobs: blobs, Notify: pushNotifier(hub, pushes)}
	calendars := calendar.NewReader(st)
	surface := &jmapSurface{
		st:        st,
		svc:       authService,
		mail:      mail,
		calendars: calendars,
		hub:       hub,
		pushes:    pushes,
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

	// The import that fills the inbox runs in this process, and it is the same
	// sync.Importer the `plmail imap-import` subcommand runs over the client in
	// internal/imap. Setup starts it (#75), and the routes further down are what
	// the progress strip and its retry button read and call. Both resolve the
	// mailbox from the session's own account, never from a parameter.
	//
	// It is built here rather than beside its routes because the write-back needs
	// it: the IMAP provider is this runner's own connection (#225).
	importer := &imap.Runner{Store: st}

	// The write-back carries what a person changed here to whichever server the
	// account speaks (#141, #225). One writer serves the tick below and the
	// screen's button, so the claim that keeps two passes off one account at once
	// and the sentence of the last refusal are one set rather than two.
	writeback := &mailsync.Writer{
		Accounts: st,
		Claims:   mailsync.NewClaims(),
		Dial:     writebackDial(st, importer),
	}
	importer.Writer = writeback

	// Both queues ride one tick: the send queue that turns a recorded send into a
	// message on the wire, and the write-back that carries a read, a star or a
	// move outward. One goroutine and one interval, so a process that stops
	// draining either half is one thing to look at and not two.
	go sendQueueLoop(ctx, sendQueueEvery, func(ctx context.Context) error {
		_, sendErr := worker.RunOnce(ctx)
		_, writeErr := writeback.Sweep(ctx)
		return errors.Join(sendErr, writeErr)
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
			return viewAccount(r, authService, user)
		},
	}
	attachments.Register(mux)
	// The import that fills the inbox is the importer built above, whose routes
	// are the progress strip and its retry button.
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
			return viewAccount(r, authService, user)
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
			return viewAccount(r, authService, user)
		},
	}
	folders.Register(mux)
	// The month view reads its month in one request, from the same frozen tables
	// the JMAP methods read. It is a view route, not a second API: the browser
	// holds no app password, so the JMAP surface cannot be its source. The routes
	// beside it are the same argument for the write side (#119): the editor creates,
	// patches and deletes through CalendarEvent/set, never through SQL of its own.
	//
	// Both view routes read one person's mail, so both demand that person's session
	// cookie and both answer only the accounts that person owns.
	guard := requireSession(sessions, authService)
	mux.HandleFunc("GET /api/calendar/events", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		account, ok := viewAccount(r, authService, user)
		if !ok {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read a calendar for"})
			return
		}
		// A person the port has never given a calendar gets one here, before the
		// month is read: the grid's editor writes an event onto a calendar, and an
		// account with none is a grid nothing can be written on
		// (CalendarProvisioner::defaultFor in the reference).
		if userID, err := calendars.UserOfAccount(r.Context(), account); err == nil {
			if _, err := st.EnsureDefaultCalendar(r.Context(), userID); err != nil {
				log.Printf("calendar: provision a default calendar for user %d: %v", userID, err)
			}
		}
		handleCalendarMonth(calendars, account)(w, r)
	}))
	// The editor's five routes: one event read, and the three writes.
	(&jmapcalendar.Events{
		Handler: &jmapcalendar.Handler{Reader: calendars, Writer: st},
		Account: func(r *http.Request) (int32, bool) {
			user, ok := sessionUser(r, sessions, authService)
			if !ok {
				return 0, false
			}
			return viewAccount(r, authService, user)
		},
	}).Register(mux)
	// The mail list's search box reads its rows here, for the reason the month
	// view does: it runs Email/query then SearchSnippet/get inside this process.
	mux.HandleFunc("GET /api/mail/search", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		accounts, err := authService.AccountsOf(r.Context(), user.ID)
		if err != nil || len(accounts) == 0 {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read mail for"})
			return
		}
		// `?account=N` reads that account of this person; naming somebody else's
		// is 404 with no rows (#218).
		account, ok := accountOfRequest(r, accounts)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "No such account."})
			return
		}
		handleMailSearch(mail.handler(accounts), account)(w, r)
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
		account, ok := accountOfRequest(r, accounts)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "No such account."})
			return
		}
		handleMailList(mail.handler(accounts), st, account)(w, r)
	}))
	mux.HandleFunc("GET /api/mail/thread", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		accounts, err := authService.AccountsOf(r.Context(), user.ID)
		if err != nil || len(accounts) == 0 {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read mail for"})
			return
		}
		account, ok := accountOfRequest(r, accounts)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "No such account."})
			return
		}
		handleMailThread(mail.handler(accounts), st, account)(w, r)
	}))
	// The sidebar's ACCOUNTS section (#246): one row per account of this person,
	// and the one write that remembers which of them are open. Both read the
	// person's own row and their own account rows, never mail, which is why they
	// are apart from the list routes above.
	mux.HandleFunc("GET /api/mail/sidebar/accounts", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		handleSidebarAccounts(st, user)(w, r)
	}))
	mux.HandleFunc("POST /api/mail/sidebar/account-expanded", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		handleSidebarAccountExpanded(st, user)(w, r)
	}))
	// The composer's address autocomplete reads the contact tables the CardDAV
	// importer wrote, for the reason the search box is a route of its own: the
	// browser holds no app password, so the JMAP surface cannot be its source.
	// The query is scoped to the signed-in person, never to the default account.
	mux.HandleFunc("GET /api/contacts/autocomplete", guard(func(w http.ResponseWriter, r *http.Request, user auth.User) {
		handleContactAutocomplete(contacts.NewReader(st), user)(w, r)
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
				queue, err := st.LoadQueue(ctx, admin.RecentLimit)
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
	(&admin.Handler{Source: st, Sessions: sessions, Logs: logs, Push: push, SelfTest: selfTest}).Register(mux)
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

func handleHealthz(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	_, _ = w.Write([]byte("ok"))
}
