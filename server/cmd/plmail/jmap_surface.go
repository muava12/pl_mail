package main

import (
	"net/http"
	"strconv"
	"strings"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/calendar"
	calendarjmap "github.com/muava12/pl_mail/server/internal/jmap/calendar"
	mailjmap "github.com/muava12/pl_mail/server/internal/jmap/mail"
	"github.com/muava12/pl_mail/server/internal/push"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The JMAP surface as this package mounts it: the per-request handler, the origin a
// session document advertises, and the mail surface its methods answer from.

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
	// pushes is the delivery pass PushSubscription/set registers an endpoint for.
	// Its guard is the same policy the JMAP method validates against, so a create
	// that passes and a delivery that is refused cannot disagree (#217).
	pushes *push.Dispatcher
	addr   string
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
	userID, accounts, ok := ownedUser(r.Context(), j.st, j.svc, username, password)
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
		Mail: j.mail.handler(accounts),
		Calendar: &calendarjmap.Handler{
			Reader:      j.calendars,
			Writer:      j.st,
			AccountList: jmapAccounts(accounts),
		},
		// Subscriptions belong to the person, not to an account: one device hears
		// about every account its owner has (RFC 8620 §7.2).
		Push: j.pushHandler(userID),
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
			// No account id on purpose. The library narrows the session document
			// to the id this answers, and a person with two mailboxes would read
			// only the first one's account there (#218). Empty means every
			// account the credential proved, which is the list ownedUser read for
			// this same request; the first of them stays the primary.
			return "", true
		},
	}
	jmapserver.NewMux(cfg, router, j.hub).ServeHTTP(w, r)
}

// pushHandler is the PushSubscription surface for the user this credential proved.
// A server built without a dispatcher still answers the methods, with the default
// guard and failure ceiling: the rows are readable and a registration is as
// strictly checked as it is anywhere else.
func (j *jmapSurface) pushHandler(userID int32) *push.Handler {
	handler := &push.Handler{Store: j.st, UserID: userID}
	if j.pushes != nil {
		handler.Guard = j.pushes.Guard
		handler.MaxFailures = j.pushes.MaxFailures
	}
	return handler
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
