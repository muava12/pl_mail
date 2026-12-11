// Command plmail is the Go server for the plMail port.
//
// This is the P00 scaffold: it answers /healthz, the JMAP session discovery
// routes, the React shell and the built assets. It serves no JMAP methods yet
// and does not touch Postgres yet; both arrive in P01 to P03.
package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"flag"
	"log"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/attach"
	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/contacts"
	"github.com/muava12/pl_mail/server/internal/imap"
	calendarjmap "github.com/muava12/pl_mail/server/internal/jmap/calendar"
	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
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

	mux, err := buildMux(*addr, ui)
	if err != nil {
		log.Fatalf("jmap: %v", err)
	}

	log.Printf("plmail listening on %s (web root %s)", *addr, *webroot)
	if err := http.ListenAndServe(*addr, mux); err != nil {
		log.Fatalf("listen: %v", err)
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

// buildMux wires the JMAP surface a client needs before it can show a mailbox:
// session discovery, app-password auth and the two Email methods the read slice
// answers. The React shell and /healthz live on the same mux, so one port serves
// both the client API and the web app.
func buildMux(addr string, ui *webui.Handler) (*http.ServeMux, error) {
	ctx := context.Background()
	st, err := store.Open(ctx, "")
	if err != nil {
		return nil, err
	}

	accounts, err := st.AccountsList(ctx)
	if err != nil {
		st.Close()
		return nil, err
	}
	list := make([]jmapserver.Account, 0, len(accounts))
	for _, a := range accounts {
		list = append(list, jmapserver.Account{ID: jmap.ID(strconv.Itoa(int(a.ID))), Name: a.Email})
	}

	// A hub turns on the library's /jmap/eventsource route. Without it a client
	// has to poll; with it the app hears about a change once.
	hub := jmapserver.NewHub()

	defaultAccount := int32(0)
	if len(accounts) > 0 {
		defaultAccount = accounts[0].ID
	}

	// One blob directory for both halves of the same file: a part row holds the
	// name the store wrote, and the routes read it back. Two stores with the same
	// directory would also work, one is simpler to reason about.
	blobs := &blob.Store{Dir: envOr("PLMAIL_BLOB_DIR", "var/uploads")}
	st.Blobs = blobs

	handler := &mailjmap.Handler{
		Store:          st,
		AccountList:    list,
		Notify:         hub.Notify,
		Blobs:          blobs,
		DefaultAccount: defaultAccount,
	}

	// The calendar slice answers CalendarEvent/* from the frozen calendar tables.
	// The library takes one Handler for every method, so a router carries both
	// packages; it forwards the blob methods too, which keeps /jmap/upload/
	// registered.
	calendars := calendar.NewReader(st.DB())
	router := &calendarjmap.Router{
		Mail:     handler,
		Calendar: &calendarjmap.Handler{Reader: calendars, AccountList: list},
	}

	cfg := jmapserver.Config{
		ListenAddr: addr,
		// The Android app and every JMAP client send an app password as a Basic
		// credential or a Bearer token. Either way the framework hands the pair
		// here; only the SHA-256 digest decides.
		AuthFunc: func(username, password string) (jmap.ID, bool) {
			account, ok := authenticate(ctx, st, accounts, username, password)
			if !ok {
				return "", false
			}
			return jmap.ID(strconv.Itoa(int(account))), true
		},
	}

	// The queue drains behind the API: EmailSubmission/set records intent, this
	// worker transmits it. Each pass is idempotent — an accepted row is never
	// resent — so a crash costs a retry, not a duplicate.
	worker := &sendqueue.Worker{Store: st, Sender: smtp.Client{}}
	go func() {
		for {
			if _, werr := worker.RunOnce(context.Background()); werr != nil {
				log.Printf("sendqueue: %v", werr)
			}
			time.Sleep(30 * time.Second)
		}
	}()

	mux := jmapserver.NewMux(cfg, router, hub)
	// Attachment bytes. Registered on the same mux as the library's
	// method-less /jmap/download/ route and more specific than it, so Go's mux
	// sends a GET here and the library's octet-stream answer stays for every
	// other method.
	attachments := &attach.Server{
		Store: st,
		Blobs: blobs,
		Auth: func(ctx context.Context, username, token string) (int32, bool) {
			return authenticate(ctx, st, accounts, username, token)
		},
	}
	attachments.Register(mux)
	mux.HandleFunc("GET /healthz", handleHealthz)
	// The browser signs in with a password and gets a sealed cookie; a mail
	// client keeps using an app password on the JMAP surface above. Neither
	// surface accepts the other's credential.
	sessionKey, stable, err := auth.KeyFromEnv()
	if err != nil {
		return nil, err
	}
	if !stable {
		log.Printf("auth: sessions live in this process only; set APP_ENCRYPTION_KEY to keep them across a restart")
	}
	sessions := auth.NewSessions(sessionKey)
	authService := auth.NewService(st.DB())
	auth.NewHandler(authService, sessions).Register(mux)
	// The shell paints the signed-in person's appearance from their user row, and
	// these are the routes the settings screen saves it with.
	ui.SetAppearance(st.DB(), sessions).Register(mux)
	// The composer writes a draft through the same Email/set and
	// EmailSubmission/set the JMAP surface answers; this route is the browser's
	// way in, and it takes the session cookie the JMAP surface refuses. The
	// session is checked here, once, before any route can write.
	drafts := &mailjmap.Drafts{
		Mail:    handler,
		Account: defaultAccount,
		Authorized: func(r *http.Request) bool {
			cookie, err := r.Cookie(auth.CookieName)
			if err != nil {
				return false
			}
			_, err = sessions.Open(cookie.Value)
			return err == nil
		},
	}
	drafts.Register(mux)
	// The month view reads its month in one request, from the same frozen tables
	// the JMAP methods read. It is a read-only view route, not a second API: the
	// browser holds no app password, so the JMAP surface cannot be its source.
	// Both view routes read one person's mail, so both demand that person's
	// session cookie before they read anything.
	guard := requireSession(sessions, authService)
	mux.HandleFunc("GET /api/calendar/events", guard(handleCalendarMonth(calendars, defaultAccount)))
	// The mail list's search box reads its rows here, for the reason the month
	// view does: it runs Email/query then SearchSnippet/get inside this process.
	mux.HandleFunc("GET /api/mail/search", guard(handleMailSearch(handler, defaultAccount)))
	// The composer's address autocomplete reads the contact tables the CardDAV
	// importer wrote, for the reason the search box is a route of its own: the
	// browser holds no app password, so the JMAP surface cannot be its source.
	// The query is scoped to the signed-in person, never to the default account.
	mux.HandleFunc("GET /api/contacts/autocomplete",
		guard(handleContactAutocomplete(&contacts.Reader{Pool: st.DB()}, sessions, authService)))
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", ui.Assets()))
	// Not "GET /": the JMAP library registers method-less "/jmap/api/", and Go's
	// mux refuses a route that is more specific in method yet more general in
	// path. A method-less catch-all defers the method check to the handler.
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			http.NotFound(w, r)
			return
		}
		ui.Shell(w, r)
	})
	return mux, nil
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

func newMux(ui *webui.Handler) *http.ServeMux {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.HandleFunc("GET /.well-known/jmap", handleSession)
	mux.HandleFunc("GET /jmap/session", handleSession)
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", ui.Assets()))
	mux.HandleFunc("GET /", ui.Shell)
	return mux
}

// authenticate resolves an app password to the one account it may act on.
//
// The JMAP library shares this with the attachment routes, so a credential opens
// the same account everywhere. The library's Handler interface carries no user
// (go-jmapserver@v0.1.4), so a verified token answers as the first account;
// scoping per user is the auth slice, and single-user is the documented state.
func authenticate(ctx context.Context, st *store.Store, accounts []store.Account, username, password string) (int32, bool) {
	_, ok, err := st.AuthAppPassword(ctx, username, password)
	if err != nil || !ok || len(accounts) == 0 {
		return 0, false
	}
	return accounts[0].ID, true
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// requireSession answers 401 for a browser with no sealed session, so a view route
// cannot read a mailbox or a calendar for an anonymous request. The cookie is
// opened here and by webui, and nowhere else: the JMAP surface keeps its
// app-password auth, and neither credential opens the other surface.
func requireSession(sessions *auth.Sessions, svc *auth.Service) func(http.HandlerFunc) http.HandlerFunc {
	return func(next http.HandlerFunc) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			if _, ok := sessionUser(r, sessions, svc); !ok {
				writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
				return
			}
			next(w, r)
		}
	}
}

// sessionUser resolves the cookie to the user it names. A cookie for a row that is
// gone is no session, which is the same rule the auth routes apply.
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
func handleContactAutocomplete(reader *contacts.Reader, sessions *auth.Sessions, svc *auth.Service) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user, ok := sessionUser(r, sessions, svc)
		if !ok {
			writeJSON(w, http.StatusUnauthorized, map[string]string{"error": "Sign in first."})
			return
		}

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
// through the same package. It answers one account, which is the whole server
// today.
func handleCalendarMonth(reader *calendar.Reader, defaultAccount int32) http.HandlerFunc {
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

		userID, err := reader.UserOfAccount(ctx, defaultAccount)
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

// jmapSession is the subset of RFC 8620 section 2 that a client reads to find
// the API. Accounts and capabilities stay minimal until P03 fills them.
type jmapSession struct {
	Capabilities    map[string]any    `json:"capabilities"`
	Accounts        map[string]any    `json:"accounts"`
	PrimaryAccounts map[string]string `json:"primaryAccounts"`
	Username        string            `json:"username"`
	APIURL          string            `json:"apiUrl"`
	DownloadURL     string            `json:"downloadUrl"`
	UploadURL       string            `json:"uploadUrl"`
	EventSourceURL  string            `json:"eventSourceUrl"`
	State           string            `json:"state"`
}

func handleSession(w http.ResponseWriter, r *http.Request) {
	if !hasAppPassword(r) {
		w.Header().Set("WWW-Authenticate", `Basic realm="plMail JMAP"`)
		writeProblem(w, http.StatusUnauthorized, "urn:ietf:params:jmap:error:unauthorized", "Invalid or revoked app password.")
		return
	}
	session := jmapSession{
		Capabilities: map[string]any{
			"urn:ietf:params:jmap:core": map[string]any{
				"maxSizeUpload":      50_000_000,
				"maxSizeRequest":     262_144,
				"maxConcurrentCalls": 20,
				"maxRequestSize":     1_048_576,
				"maxUploadSize":      50_000_000,
			},
		},
		Accounts:        map[string]any{},
		PrimaryAccounts: map[string]string{},
		Username:        "scaffold",
		APIURL:          "/jmap/api",
		DownloadURL:     "/jmap/download/{accountId}/{blobId}/{name}?accept={type}",
		UploadURL:       "/jmap/upload/{accountId}/",
		EventSourceURL:  "/jmap/eventsource/?types={types}&closeafter={closeafter}&ping={ping}",
		State:           "0",
	}
	writeJSON(w, http.StatusOK, session)
}

// hasAppPassword accepts a Bearer token or a Basic credential whose password
// starts with plmail_, the shape of an app password. P03 verifies it against
// the SHA-256 digest stored per user.
func hasAppPassword(r *http.Request) bool {
	auth := r.Header.Get("Authorization")
	if strings.HasPrefix(auth, "Bearer ") {
		return strings.HasPrefix(strings.TrimPrefix(auth, "Bearer "), "plmail_")
	}
	if strings.HasPrefix(auth, "Basic ") {
		decoded, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(auth, "Basic "))
		if err != nil {
			return false
		}
		_, password, found := strings.Cut(string(decoded), ":")
		return found && strings.HasPrefix(password, "plmail_")
	}
	return false
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeProblem(w http.ResponseWriter, status int, typ, detail string) {
	w.Header().Set("Content-Type", "application/problem+json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type":   typ,
		"status": status,
		"detail": detail,
	})
}
