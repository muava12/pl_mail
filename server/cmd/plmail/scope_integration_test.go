//go:build integration

package main

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
	"github.com/muava12/pl_mail/server/internal/webui"
)

// Scoping, end to end and against real rows: a JMAP request answers the accounts
// of the person its credential proves, and another person's account id is refused
// with accountNotFound instead of data.
//
// The unit tests in main_test.go prove the refusal envelope. These two prove the
// wiring: the account list is read per request (so a server started before an
// account existed is not stuck at 401), and a token only ever reaches its own
// user's accounts.

// The session key is read once per process, so it has to be in the environment
// before any test runs. A fixed key makes the cookies this package mints the same
// ones buildMux reads.
func TestMain(m *testing.M) {
	if os.Getenv("APP_ENCRYPTION_KEY") == "" {
		os.Setenv("APP_ENCRYPTION_KEY", "cGxtYWlsLXQzMC1zY29wZS10ZXN0LWtleS0zMmJiYiE=")
	}
	os.Exit(testdb.Main(m))
}

func openScopeStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), testdb.DSN(t))
	if err != nil {
		t.Fatalf("open %s: %v", testdb.DSN(t), err)
	}
	return st
}

// scopePassword is what the rows these tests insert carry in the password column.
// It is not an argon2id string on purpose: a session cookie carries a print of
// this value, and one that answers it is all the guard needs to see.
const scopePassword = "x"

// scopeUser is one person with an app password, and the mail account they own
// when hasAccount is true. passwordHash is the stored value a session cookie is
// bound to, so a test that mints one mints it for this.
type scopeUser struct {
	userID       int32
	accountID    int32
	email        string
	secret       string
	passwordHash string
}

// newScopeUser makes a user and one app password. With hasAccount it also makes
// the account the token may act on; without it the token proves a person who owns
// no mail yet, which is the state a fresh server starts in.
func newScopeUser(t *testing.T, st *store.Store, label string, hasAccount bool) scopeUser {
	t.Helper()
	ctx := context.Background()
	nonce := time.Now().UnixNano()
	u := scopeUser{
		email:        fmt.Sprintf("%s-%d@plmail.test", label, nonce),
		secret:       fmt.Sprintf("plmail_%s%d", label, nonce),
		passwordHash: scopePassword,
	}

	if err := st.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, $2, 'Scope', 'Test', now(), now())
		RETURNING id`, u.email, scopePassword).Scan(&u.userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	// Cleanup goes token, account, user: account.usr_id has no cascade. It is
	// registered first so a failed insert below still leaves the database clean.
	t.Cleanup(func() {
		closed := context.Background()
		_, _ = st.DB().Exec(closed, `DELETE FROM api_token WHERE usr_id = $1`, u.userID)
		if u.accountID != 0 {
			_, _ = st.DB().Exec(closed, `DELETE FROM mailbox WHERE account_id = $1`, u.accountID)
			_, _ = st.DB().Exec(closed, `DELETE FROM account WHERE id = $1`, u.accountID)
		}
		_, _ = st.DB().Exec(closed, `DELETE FROM "user" WHERE id = $1`, u.userID)
	})

	if err := st.DB().QueryRow(ctx, `
		INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
		VALUES ('scope-test', $1, 'scope', now(), now(), $2)
		RETURNING id`, auth.HashAppPassword(u.secret), u.userID).Scan(new(int32)); err != nil {
		t.Fatalf("insert app password: %v", err)
	}

	if hasAccount {
		u.addAccount(t, st)
	}
	return u
}

// addAccount gives the user the mail account a request can act on.
func (u *scopeUser) addAccount(t *testing.T, st *store.Store) {
	t.Helper()
	if err := st.DB().QueryRow(context.Background(), `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, u.email, u.userID).Scan(&u.accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
}

// newScopeServer is the whole server the way buildMux wires it, over the
// database the harness names (internal/testdb).
func newScopeServer(t *testing.T) *httptest.Server {
	t.Helper()
	// buildMux refuses to wire a server with no DSN, so the harness answers one
	// here: a run with no database skips at this line instead of failing on the
	// server's own startup check.
	t.Setenv("DATABASE_URL", testdb.DSN(t))
	ui, err := webui.New(fixtureWebroot(t))
	if err != nil {
		t.Fatalf("webui.New: %v", err)
	}
	mux, err := buildMux(context.Background(), "127.0.0.1:0", ui)
	if err != nil {
		t.Fatalf("buildMux: %v", err)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return srv
}

// jmapResponse is one method response as the wire carries it: name, value, callId.
type jmapResponse struct {
	name  string
	value map[string]any
}

// callJMAP sends one method call with the user's app password as a Basic
// credential, the way a mail client does, and returns the status and the first
// method response.
func callJMAP(t *testing.T, srv *httptest.Server, u scopeUser, accountID int32, method string) (int, jmapResponse) {
	t.Helper()
	body := fmt.Sprintf(`{"methodCalls":[[%q,{"accountId":%q},"c1"]]}`, method, fmt.Sprint(accountID))
	req, err := http.NewRequest(http.MethodPost, srv.URL+"/jmap/api/", strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.email+":"+u.secret)))

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	defer res.Body.Close()

	// A refusal answers with the library's plain-text 401, which has no method
	// response to read.
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, jmapResponse{value: map[string]any{}}
	}

	var answer struct {
		MethodResponses [][3]json.RawMessage `json:"methodResponses"`
	}
	if err := json.NewDecoder(res.Body).Decode(&answer); err != nil {
		t.Fatalf("%s: decode: %v", method, err)
	}
	if len(answer.MethodResponses) != 1 {
		t.Fatalf("%s: %d method responses, want 1", method, len(answer.MethodResponses))
	}
	var name string
	if err := json.Unmarshal(answer.MethodResponses[0][0], &name); err != nil {
		t.Fatalf("%s: decode name: %v", method, err)
	}
	out := jmapResponse{name: name, value: map[string]any{}}
	if err := json.Unmarshal(answer.MethodResponses[0][1], &out.value); err != nil {
		t.Fatalf("%s: decode value: %v", method, err)
	}
	return res.StatusCode, out
}

// A credential reads its own account, and is refused the other person's with the
// type a client switches on.
func TestJMAPAnswersOnlyTheSignedInUsersAccounts(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t30-alice", true)
	bob := newScopeUser(t, st, "t30-bob", true)

	srv := newScopeServer(t)

	// Her own account: the method answers, and the answer is a result.
	status, own := callJMAP(t, srv, alice, alice.accountID, "Email/query")
	if status != http.StatusOK {
		t.Fatalf("own account -> %d, want 200", status)
	}
	if _, refused := own.value["type"]; refused {
		t.Fatalf("own account answered an error: %v", own.value)
	}
	if _, ok := own.value["ids"]; !ok {
		t.Fatalf("own account answered %v, want an Email/query result", own.value)
	}

	// His account, with her token: accountNotFound, and no list of any kind.
	status, foreign := callJMAP(t, srv, alice, bob.accountID, "Email/query")
	if status != http.StatusOK {
		t.Fatalf("foreign account -> %d, want 200 with a method error", status)
	}
	if foreign.value["type"] != "accountNotFound" {
		t.Fatalf("foreign account answered %v, want type accountNotFound", foreign.value)
	}
	if _, leaked := foreign.value["ids"]; leaked {
		t.Fatalf("foreign account answered ids: %v", foreign.value)
	}

	// The session discovery route advertises her account and not his.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/.well-known/jmap", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(alice.email+":"+alice.secret)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	defer res.Body.Close()
	var session struct {
		Accounts map[string]struct {
			Name string `json:"name"`
		} `json:"accounts"`
	}
	if err := json.NewDecoder(res.Body).Decode(&session); err != nil {
		t.Fatalf("session: decode: %v", err)
	}
	if len(session.Accounts) != 1 {
		t.Fatalf("session advertised %d accounts, want 1: %v", len(session.Accounts), session.Accounts)
	}
	if _, his := session.Accounts[fmt.Sprint(bob.accountID)]; his {
		t.Fatalf("session advertised another user's account: %v", session.Accounts)
	}
	if _, hers := session.Accounts[fmt.Sprint(alice.accountID)]; !hers {
		t.Fatalf("session did not advertise her account: %v", session.Accounts)
	}
}

// A server built before its first account existed has to answer that account once
// it exists. A list read at boot would answer 401 forever (issue #52).
func TestAccountCreatedAfterBootAnswersWithoutRestart(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	carol := newScopeUser(t, st, "t30-carol", false)

	// The server starts while she owns no account.
	srv := newScopeServer(t)
	if status, answer := callJMAP(t, srv, carol, 1, "Email/query"); status != http.StatusUnauthorized {
		t.Fatalf("no account yet -> %d %v, want 401", status, answer.value)
	}

	// Setup creates her account. The running server must see it.
	carol.addAccount(t, st)

	status, answer := callJMAP(t, srv, carol, carol.accountID, "Email/query")
	if status != http.StatusOK {
		t.Fatalf("account created after boot -> %d, want 200", status)
	}
	if _, ok := answer.value["ids"]; !ok {
		t.Fatalf("account created after boot answered %v, want an Email/query result", answer.value)
	}
}

// The browser's view routes read one person's mail through the session cookie, so
// they answer that person's account and refuse a person who owns none. Account 0
// was the whole server before this; it is nobody's account.
func TestViewRoutesAnswerTheSessionUsersAccount(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t30-view", true)
	carol := newScopeUser(t, st, "t30-viewless", false)

	srv := newScopeServer(t)

	key, _, err := auth.KeyFromEnv()
	if err != nil {
		t.Fatalf("KeyFromEnv: %v", err)
	}
	sessions := auth.NewSessions(key)
	cookieFor := func(u scopeUser) *http.Cookie {
		sealed, err := sessions.Seal(sessions.New(u.userID, u.email, u.passwordHash))
		if err != nil {
			t.Fatalf("seal: %v", err)
		}
		return &http.Cookie{Name: auth.CookieName, Value: sealed}
	}

	get := func(path string, cookie *http.Cookie) (int, string) {
		req, err := http.NewRequest(http.MethodGet, srv.URL+path, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		if cookie != nil {
			req.AddCookie(cookie)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}

	// The view routes say 503 for a person who owns no account; the composer's
	// routes say 401, because a cookie that can write into nothing is no session.
	for _, tc := range []struct {
		path      string
		noAccount int
	}{
		{path: "/api/mail/search?q=scope", noAccount: http.StatusServiceUnavailable},
		{path: "/api/calendar/events", noAccount: http.StatusServiceUnavailable},
		{path: "/api/drafts", noAccount: http.StatusUnauthorized},
		// The identity the composer signs with: it lives on the account's user, so
		// a session that owns no account has nothing to read.
		{path: "/api/identity", noAccount: http.StatusUnauthorized},
	} {
		if status, body := get(tc.path, nil); status != http.StatusUnauthorized {
			t.Fatalf("%s without a cookie -> %d %s, want 401", tc.path, status, body)
		}
		// Her account is real, so the route answers rather than guessing one.
		if status, body := get(tc.path, cookieFor(alice)); status != http.StatusOK {
			t.Fatalf("%s as the user who owns an account -> %d %s, want 200", tc.path, status, body)
		}
		// A person who owns no account is refused: there is no account 0 to read.
		if status, body := get(tc.path, cookieFor(carol)); status != tc.noAccount {
			t.Fatalf("%s as a user with no account -> %d %s, want %d", tc.path, status, body, tc.noAccount)
		}
	}
}

// The session document is what a client reads before it does anything, so its
// URLs have to be usable by that client: absolute, and naming the origin it
// reached. The listen address cannot supply that, because PLMAIL_ADDR=:8099 has
// no host and the library turns it into http://:8099 (issue #52).
func TestSessionDocumentCarriesAbsoluteURLs(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t52-alice", true)

	// The box-03 address: a port, no host.
	ui, err := webui.New(fixtureWebroot(t))
	if err != nil {
		t.Fatalf("webui.New: %v", err)
	}
	mux, err := buildMux(context.Background(), ":8099", ui)
	if err != nil {
		t.Fatalf("buildMux: %v", err)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	origin := strings.TrimPrefix(srv.URL, "http://")

	for name, tc := range map[string]struct{ forwarded, wantScheme string }{
		"direct":    {wantScheme: "http"},
		"tls proxy": {forwarded: "https", wantScheme: "https"},
	} {
		t.Run(name, func(t *testing.T) {
			req, err := http.NewRequest(http.MethodGet, srv.URL+"/.well-known/jmap", nil)
			if err != nil {
				t.Fatalf("new request: %v", err)
			}
			req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(alice.email+":"+alice.secret)))
			if tc.forwarded != "" {
				req.Header.Set("X-Forwarded-Proto", tc.forwarded)
			}
			res, err := http.DefaultClient.Do(req)
			if err != nil {
				t.Fatalf("session: %v", err)
			}
			defer res.Body.Close()
			var session struct {
				APIURL string `json:"apiUrl"`
			}
			if err := json.NewDecoder(res.Body).Decode(&session); err != nil {
				t.Fatalf("session: decode: %v", err)
			}

			want := tc.wantScheme + "://" + origin + "/jmap/api/"
			if session.APIURL != want {
				t.Fatalf("apiUrl = %q, want %q", session.APIURL, want)
			}
		})
	}
}

// addSecondAccount gives the same person a second mailbox, and answers its id.
func (u *scopeUser) addSecondAccount(t *testing.T, st *store.Store, primary bool) int32 {
	t.Helper()
	var id int32
	if err := st.DB().QueryRow(context.Background(), `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id,
		                     is_primary, graph_delta_links, incoming_protocol)
		VALUES ($1, $1, 'password', now(), now(), $2, $3, '{}', 'imap')
		RETURNING id`, "second-"+u.email, u.userID, primary).Scan(&id); err != nil {
		t.Fatalf("insert second account: %v", err)
	}
	return id
}

// TestTwoAccountsOfOnePersonAndAnAccountNotFoundForAStranger is the ticket's third
// criterion on the wiring main builds (#218).
//
// An app password is the person's, not the account's — one row in api_token names
// a user — so the boundary it enforces is the person: her two accounts answer her
// token, and a stranger's account answers accountNotFound and nothing else. A
// browser session naming a stranger's account is refused the same way.
func TestTwoAccountsOfOnePersonAndAnAccountNotFoundForAStranger(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))

	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t218-alice", true)
	aliceSecond := alice.addSecondAccount(t, st, false)
	bob := newScopeUser(t, st, "t218-bob", true)

	srv := newScopeServer(t)

	// Her own two accounts answer her token; the boundary is not the account.
	for _, account := range []int32{alice.accountID, aliceSecond} {
		status, answer := callJMAP(t, srv, alice, account, "Email/query")
		if status != http.StatusOK {
			t.Fatalf("account %d with her token -> %d, want 200", account, status)
		}
		if _, refused := answer.value["type"]; refused {
			t.Fatalf("account %d answered an error: %v", account, answer.value)
		}
		if _, ok := answer.value["ids"]; !ok {
			t.Fatalf("account %d answered %v, want an Email/query result", account, answer.value)
		}
	}

	// Her second account, with his token: accountNotFound, and no ids.
	status, foreign := callJMAP(t, srv, bob, aliceSecond, "Email/query")
	if status != http.StatusOK {
		t.Fatalf("her account with his token -> %d, want 200 with a method error", status)
	}
	if foreign.value["type"] != "accountNotFound" {
		t.Fatalf("her account with his token answered %v, want type accountNotFound", foreign.value)
	}
	if _, leaked := foreign.value["ids"]; leaked {
		t.Fatalf("her account answered ids to his token: %v", foreign.value)
	}

	// The session document advertises both of hers and neither of his.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/.well-known/jmap", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(alice.email+":"+alice.secret)))
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	defer res.Body.Close()
	var session struct {
		Accounts map[string]struct {
			Name string `json:"name"`
		} `json:"accounts"`
	}
	if err := json.NewDecoder(res.Body).Decode(&session); err != nil {
		t.Fatalf("session: decode: %v", err)
	}
	if len(session.Accounts) != 2 {
		t.Fatalf("session advertised %d accounts, want her two: %v", len(session.Accounts), session.Accounts)
	}
	for _, account := range []int32{alice.accountID, aliceSecond} {
		if _, hers := session.Accounts[fmt.Sprint(account)]; !hers {
			t.Fatalf("session did not advertise her account %d: %v", account, session.Accounts)
		}
	}
	if _, his := session.Accounts[fmt.Sprint(bob.accountID)]; his {
		t.Fatalf("session advertised another person's account: %v", session.Accounts)
	}

	// The browser's list route names an account too: hers answers, his is 404
	// with no rows.
	key, _, err := auth.KeyFromEnv()
	if err != nil {
		t.Fatalf("KeyFromEnv: %v", err)
	}
	sessions := auth.NewSessions(key)
	sealed, err := sessions.Seal(sessions.New(alice.userID, alice.email, alice.passwordHash))
	if err != nil {
		t.Fatalf("seal: %v", err)
	}
	cookie := &http.Cookie{Name: auth.CookieName, Value: sealed}

	list := func(account int32) (int, string) {
		path := fmt.Sprintf("%s/api/mail/list?account=%d", srv.URL, account)
		req, err := http.NewRequest(http.MethodGet, path, nil)
		if err != nil {
			t.Fatalf("new request: %v", err)
		}
		req.AddCookie(cookie)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer res.Body.Close()
		body, _ := io.ReadAll(res.Body)
		return res.StatusCode, string(body)
	}

	if status, body := list(aliceSecond); status != http.StatusOK {
		t.Fatalf("her second account -> %d %s, want 200", status, body)
	}
	status, body := list(bob.accountID)
	if status != http.StatusNotFound {
		t.Fatalf("his account as her session -> %d %s, want 404", status, body)
	}
	if strings.Contains(body, "ids") {
		t.Fatalf("his account answered rows to her session: %s", body)
	}
}
