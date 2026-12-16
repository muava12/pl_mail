package main

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Who a request is, in the two ways this server accepts one: a sealed session cookie
// for the browser, an app password for a JMAP client. Neither opens the other's
// surface, and both resolve the account from the credential rather than a parameter.

// viewAccount is the account a signed-in person's view routes read: the one the
// request names in `?account=N`, or the primary one when it names none (#218).
//
// A named account this person does not own is false, never the primary: falling
// back would write a draft into the wrong mailbox, and answering "some account"
// to a request for another person's is data the request had no right to.
func viewAccount(r *http.Request, svc *auth.Service, user auth.User) (int32, bool) {
	accounts, err := svc.AccountsOf(r.Context(), user.ID)
	if err != nil || len(accounts) == 0 {
		return 0, false
	}
	named, ok := namedAccountID(r)
	if !ok {
		return accounts[0].ID, true
	}
	for _, account := range accounts {
		if account.ID == named {
			return account.ID, true
		}
	}
	return 0, false
}

// namedAccountID reads `?account=N`, the account a browser route acts on. An
// absent or unreadable value names none, which means the primary one.
func namedAccountID(r *http.Request) (int32, bool) {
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

// accountOfRequest is the account a browser view reads among accounts it already
// holds: the one the request names, else the first. False means the request named
// an account this person does not own, and nothing may be read for it.
func accountOfRequest(r *http.Request, accounts []auth.Account) (int32, bool) {
	if len(accounts) == 0 {
		return 0, false
	}
	named, ok := namedAccountID(r)
	if !ok {
		return accounts[0].ID, true
	}
	for _, account := range accounts {
		if account.ID == named {
			return account.ID, true
		}
	}
	return 0, false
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
	_, accounts, ok := ownedUser(ctx, st, svc, username, token)
	return accounts, ok
}

// ownedUser is ownedAccounts with the user it proved, for the surfaces scoped to a
// person rather than to an account: a push subscription belongs to the user
// (RFC 8620 §7.2), and one device hears about every account they own (#217).
func ownedUser(ctx context.Context, st *store.Store, svc *auth.Service, username, token string) (int32, []auth.Account, bool) {
	userID, ok, err := st.AuthAppPassword(ctx, username, token)
	if err != nil || !ok {
		return 0, nil, false
	}
	accounts, err := svc.AccountsOf(ctx, userID)
	if err != nil || len(accounts) == 0 {
		return 0, nil, false
	}
	return userID, accounts, true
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
