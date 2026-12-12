//go:build integration

package webui

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Settings → Integrations (#94), against real rows: the secret a save stores is a
// sealed box nobody can read back through the API, the redirect URI the screen
// prints is the one the authorize request sends, and a provider with no
// credentials refuses to connect instead of sending the browser to Google with a
// blank client_id.
//
// The flow runs against a fake provider that speaks the same three requests
// (authorize redirect, token exchange, profile read). It has never run against
// Google: there is no client ID for this installation, which is the reason the
// screen exists.

// TestMain gives this package the key the secret is sealed with, the way
// internal/auth's integration suite does.
func TestMain(m *testing.M) {
	if os.Getenv("APP_ENCRYPTION_KEY") == "" {
		// base64 of 32 bytes; not a secret, and this process only.
		_ = os.Setenv("APP_ENCRYPTION_KEY", "cGxtYWlsLXQ5NC1pbnRlZ3JhdGlvbi1rZXktMzJieSE=")
	}
	os.Exit(m.Run())
}

func testDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
}

// clearGoogleConfig removes the provider's credential row, before and after a
// test: the shared playground database may hold one from another run, and the
// unconfigured state is a claim about an empty table.
func clearGoogleConfig(t *testing.T, st *store.Store) {
	t.Helper()
	drop := func() {
		_, _ = st.DB().Exec(context.Background(),
			`DELETE FROM integration_provider_config WHERE provider = $1`, googleProvider.Key)
	}
	drop()
	t.Cleanup(drop)
}

// fakeProvider is a provider that speaks the three requests the flow makes, so the
// exchange and the stored token can be proved without Google.
type fakeProvider struct {
	srv *httptest.Server
	// code is the authorization code the token endpoint accepts.
	code string
	// seen is the form the token endpoint answered, so a test can read what the
	// server actually sent.
	seen url.Values
	// email is what the profile endpoint calls the account.
	email string
}

func newFakeProvider(t *testing.T) *fakeProvider {
	t.Helper()
	p := &fakeProvider{code: "test-code-42", email: "owner@gmail.test"}
	mux := http.NewServeMux()
	mux.HandleFunc("POST /token", func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse the token form: %v", err)
		}
		p.seen = r.PostForm
		if r.PostForm.Get("code") != p.code {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":"invalid_grant","error_description":"Bad Request"}`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"access_token":"at-123","refresh_token":"rt-456","expires_in":3600,` +
			`"scope":"openid email profile","token_type":"Bearer"}`))
	})
	mux.HandleFunc("GET /userinfo", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer at-123" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprintf(w, `{"email":%q,"email_verified":true}`, p.email)
	})
	p.srv = httptest.NewServer(mux)
	t.Cleanup(p.srv.Close)
	return p
}

func (p *fakeProvider) endpoints() *Endpoints {
	return &Endpoints{
		Authorize: p.srv.URL + "/auth",
		Token:     p.srv.URL + "/token",
		UserInfo:  p.srv.URL + "/userinfo",
	}
}

// integrationClient is the browser side of the screen: one mux with the routes on
// it, one sealed session cookie, and a helper per request.
type integrationClient struct {
	t     *testing.T
	mux   *http.ServeMux
	store *store.Store
	user  int32
	email string
	box   *auth.Sessions
}

const integrationHost = "mail.example.test"

func newIntegrationClient(t *testing.T, st *store.Store, fake *fakeProvider) integrationClient {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("integrations-%d@plmail.test", time.Now().UnixNano())
	c := integrationClient{t: t, mux: http.NewServeMux(), store: st, email: email}

	var key [32]byte
	copy(key[:], []byte("0123456789abcdef0123456789abcdef"))
	c.box = auth.NewSessions(key)

	if err := st.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, $2, 'Integrations', 'Test', now(), now()) RETURNING id`,
		email, settingsPassword).Scan(&c.user); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.DB().Exec(context.Background(), `DELETE FROM integration WHERE usr_id = $1`, c.user)
		_, _ = st.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, c.user)
	})

	handler := &Integrations{
		Store:    st,
		Sessions: c.box,
		// The binary hands in cmd/plmail's requestBaseURL here; this is the same
		// rule, written in one line so the test's own origin is predictable.
		BaseURL: func(r *http.Request) string { return "https://" + r.Host },
		Google:  fake.endpoints(),
	}
	handler.Register(c.mux)
	return c
}

func (c integrationClient) cookie() *http.Cookie {
	c.t.Helper()
	value, err := c.box.Seal(c.box.New(c.user, c.email, settingsPassword))
	if err != nil {
		c.t.Fatalf("seal session: %v", err)
	}
	return &http.Cookie{Name: auth.CookieName, Value: value}
}

// do sends one request as the signed-in person and answers the recorder. The Host
// is the one the settings screen would be served from, because the redirect URI is
// built from it.
func (c integrationClient) do(method, path, body string) *httptest.ResponseRecorder {
	c.t.Helper()
	req := httptest.NewRequest(method, path, strings.NewReader(body))
	req.Host = integrationHost
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(c.cookie())
	rec := httptest.NewRecorder()
	c.mux.ServeHTTP(rec, req)
	return rec
}

// providers decodes the screen body and answers the one view.
func (c integrationClient) providers(rec *httptest.ResponseRecorder) integrationView {
	c.t.Helper()
	if rec.Code != http.StatusOK {
		c.t.Fatalf("read = %d: %s", rec.Code, rec.Body.String())
	}
	var body integrationsBody
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		c.t.Fatalf("decode: %v", err)
	}
	if len(body.Providers) != 1 || body.Providers[0].Provider != googleProvider.Key {
		c.t.Fatalf("body is not the Google view: %s", rec.Body.String())
	}
	return body.Providers[0]
}

// An installation where nobody filled the form in says what is missing, names the
// address to register, and refuses to connect.
func TestIntegrationsScreenIsHonestWhenUnconfigured(t *testing.T) {
	st, err := store.Open(context.Background(), testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(st.Close)
	clearGoogleConfig(t, st)
	fake := newFakeProvider(t)
	c := newIntegrationClient(t, st, fake)

	view := c.providers(c.do(http.MethodGet, "/api/integrations", ""))
	if view.Configured {
		t.Fatal("a provider with no credentials reads as configured")
	}
	if strings.Join(view.Missing, ",") != "clientId,clientSecret" {
		t.Fatalf("missing = %v, want both fields", view.Missing)
	}
	if view.HasClientSecret {
		t.Fatal("a provider with no row reads as holding a secret")
	}
	if want := "https://" + integrationHost + "/oauth/callback/google"; view.RedirectURI != want {
		t.Fatalf("redirect URI = %q, want %q", view.RedirectURI, want)
	}
	if view.Linked != nil {
		t.Fatalf("a fresh person reads as linked to %v", view.Linked)
	}

	// The button is disabled on the screen; a tab that asks anyway is refused with
	// a sentence, and never leaves for the provider.
	rec := c.do(http.MethodGet, "/api/integrations/google/connect", "")
	if rec.Code != http.StatusConflict {
		t.Fatalf("connect while unconfigured = %d, want 409", rec.Code)
	}
	if loc := rec.Header().Get("Location"); loc != "" {
		t.Fatalf("connect while unconfigured redirects to %q", loc)
	}
	if body := rec.Body.String(); !strings.Contains(body, "not set up yet") {
		t.Fatalf("connect while unconfigured says %q", body)
	}
}

// The save seals the secret: the row holds an enc:v1 box, the answer says only that
// a secret exists, and an empty field keeps what is stored.
func TestSavingIntegrationCredentialsSealsTheSecret(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(st.Close)
	clearGoogleConfig(t, st)
	fake := newFakeProvider(t)
	c := newIntegrationClient(t, st, fake)

	const secret = "GOCSPX-very-secret-value"
	rec := c.do(http.MethodPut, "/api/integrations/google",
		`{"clientId":"1234.apps.googleusercontent.com","clientSecret":"`+secret+`"}`)
	view := c.providers(rec)
	if !view.Configured || !view.HasClientSecret {
		t.Fatalf("after the save the view is %+v", view)
	}
	if view.ClientID != "1234.apps.googleusercontent.com" {
		t.Fatalf("client id = %q", view.ClientID)
	}
	if strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("the answer carries the plaintext secret: %s", rec.Body.String())
	}

	var stored string
	if err := st.DB().QueryRow(ctx,
		`SELECT client_secret FROM integration_provider_config WHERE provider = $1`,
		googleProvider.Key).Scan(&stored); err != nil {
		t.Fatalf("read the row: %v", err)
	}
	if !enc.HasPrefix(stored) {
		t.Fatalf("the row holds a value that is not sealed: %q", stored)
	}
	if strings.Contains(stored, secret) {
		t.Fatalf("the sealed value carries the plaintext: %q", stored)
	}
	opened, err := enc.Open(stored)
	if err != nil {
		t.Fatalf("open the stored secret: %v", err)
	}
	if opened != secret {
		t.Fatalf("the stored secret opens to %q", opened)
	}

	// An empty secret field is "unchanged": editing the client ID must not forget
	// the secret nobody can see.
	view = c.providers(c.do(http.MethodPut, "/api/integrations/google",
		`{"clientId":"5678.apps.googleusercontent.com","clientSecret":""}`))
	if !view.Configured || view.ClientID != "5678.apps.googleusercontent.com" {
		t.Fatalf("after the second save the view is %+v", view)
	}
	var kept string
	if err := st.DB().QueryRow(ctx,
		`SELECT client_secret FROM integration_provider_config WHERE provider = $1`,
		googleProvider.Key).Scan(&kept); err != nil {
		t.Fatalf("read the row again: %v", err)
	}
	if kept != stored {
		t.Fatal("an empty secret field replaced the stored one")
	}
}

// The address the screen prints is the address the authorize request sends, and it
// is a route this server answers.
func TestRedirectURIIsTheOneTheFlowUses(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(st.Close)
	clearGoogleConfig(t, st)
	fake := newFakeProvider(t)
	c := newIntegrationClient(t, st, fake)

	view := c.providers(c.do(http.MethodPut, "/api/integrations/google",
		`{"clientId":"1234.apps.googleusercontent.com","clientSecret":"GOCSPX-x"}`))

	rec := c.do(http.MethodGet, "/api/integrations/google/connect", "")
	if rec.Code != http.StatusFound {
		t.Fatalf("connect = %d: %s", rec.Code, rec.Body.String())
	}
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse the authorize location: %v", err)
	}
	if !strings.HasPrefix(location.String(), fake.srv.URL+"/auth?") {
		t.Fatalf("connect left for %q", location)
	}
	sent := location.Query()
	if sent.Get("redirect_uri") != view.RedirectURI {
		t.Fatalf("the flow sends redirect_uri %q, the screen prints %q", sent.Get("redirect_uri"), view.RedirectURI)
	}
	if sent.Get("client_id") != "1234.apps.googleusercontent.com" {
		t.Fatalf("the flow sends client_id %q", sent.Get("client_id"))
	}
	if sent.Get("state") == "" || sent.Get("code_challenge") != "" {
		t.Fatalf("the flow sends a handshake state and no code challenge: %v", sent)
	}
	if !strings.Contains(sent.Get("scope"), "email") {
		t.Fatalf("the flow asks for scope %q", sent.Get("scope"))
	}

	// The printed address is served: without a session it refuses, but 404 is the
	// one answer that would mean the screen named a route that is not there.
	callback := httptest.NewRequest(http.MethodGet, "/oauth/callback/google?code=x", nil)
	callback.Host = integrationHost
	rec = httptest.NewRecorder()
	c.mux.ServeHTTP(rec, callback)
	if rec.Code == http.StatusNotFound {
		t.Fatalf("%s answers no route", view.RedirectURI)
	}
}

// The whole flow, against a fake provider: the code is exchanged with the saved
// client id and secret, the token is sealed into the connection row, and the
// browser comes back to the screen naming the account it linked.
func TestConnectFlowStoresTheTokenAndReportsTheAccount(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(st.Close)
	clearGoogleConfig(t, st)
	fake := newFakeProvider(t)
	c := newIntegrationClient(t, st, fake)

	c.providers(c.do(http.MethodPut, "/api/integrations/google",
		`{"clientId":"1234.apps.googleusercontent.com","clientSecret":"GOCSPX-x"}`))

	rec := c.do(http.MethodGet, "/api/integrations/google/connect", "")
	if rec.Code != http.StatusFound {
		t.Fatalf("connect = %d: %s", rec.Code, rec.Body.String())
	}
	location, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse the location: %v", err)
	}
	state := location.Query().Get("state")

	var handshake *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == stateCookie {
			handshake = cookie
		}
	}
	if handshake == nil {
		t.Fatal("connect set no handshake cookie")
	}

	// A code that belongs to another browser is refused: the cookie is the proof.
	stolen := httptest.NewRequest(http.MethodGet,
		"/oauth/callback/google?code="+fake.code+"&state="+state, nil)
	stolen.Host = integrationHost
	stolen.AddCookie(c.cookie())
	rec = httptest.NewRecorder()
	c.mux.ServeHTTP(rec, stolen)
	if rec.Code != http.StatusFound || !strings.Contains(rec.Header().Get("Location"), "integrationError") {
		t.Fatalf("a callback with no handshake cookie = %d %q", rec.Code, rec.Header().Get("Location"))
	}

	callback := httptest.NewRequest(http.MethodGet,
		"/oauth/callback/google?code="+fake.code+"&state="+state, nil)
	callback.Host = integrationHost
	callback.AddCookie(c.cookie())
	callback.AddCookie(handshake)
	rec = httptest.NewRecorder()
	c.mux.ServeHTTP(rec, callback)
	if rec.Code != http.StatusFound {
		t.Fatalf("callback = %d: %s", rec.Code, rec.Body.String())
	}
	back, err := url.Parse(rec.Header().Get("Location"))
	if err != nil {
		t.Fatalf("parse the return address: %v", err)
	}
	if back.Path != "/settings" {
		t.Fatalf("the callback returned to %q", back)
	}
	if got := back.Query().Get("linked"); got != fake.email {
		t.Fatalf("the screen is told it linked %q, want %q", got, fake.email)
	}
	if got := back.Query().Get("integration"); got != googleProvider.Key {
		t.Fatalf("the screen is told the provider is %q", got)
	}

	// What the server sent the token endpoint is the saved pair and the address the
	// console was given.
	if fake.seen.Get("client_secret") != "GOCSPX-x" {
		t.Fatalf("the exchange sent client_secret %q", fake.seen.Get("client_secret"))
	}
	if fake.seen.Get("grant_type") != "authorization_code" || fake.seen.Get("code") != fake.code {
		t.Fatalf("the exchange sent %v", fake.seen)
	}
	if want := "https://" + integrationHost + "/oauth/callback/google"; fake.seen.Get("redirect_uri") != want {
		t.Fatalf("the exchange sent redirect_uri %q, want %q", fake.seen.Get("redirect_uri"), want)
	}

	// The connection row holds the sealed tokens and the name of the account, and
	// the screen reads that name back.
	var (
		account string
		access  string
		refresh *string
	)
	if err := st.DB().QueryRow(ctx, `
		SELECT username, oauth_access_token, oauth_refresh_token FROM integration
		WHERE usr_id = $1 AND provider = $2`, c.user, googleProvider.Key).
		Scan(&account, &access, &refresh); err != nil {
		t.Fatalf("read the connection: %v", err)
	}
	if account != fake.email {
		t.Fatalf("the connection names %q, want %q", account, fake.email)
	}
	if !enc.HasPrefix(access) {
		t.Fatalf("the access token is not sealed: %q", access)
	}
	if opened, err := enc.Open(access); err != nil || opened != "at-123" {
		t.Fatalf("the access token opens to %q, %v", opened, err)
	}
	if refresh == nil || !enc.HasPrefix(*refresh) {
		t.Fatalf("the refresh token is not sealed: %v", refresh)
	}
	if opened, err := enc.Open(*refresh); err != nil || opened != "rt-456" {
		t.Fatalf("the refresh token opens to %q, %v", opened, err)
	}

	view := c.providers(c.do(http.MethodGet, "/api/integrations", ""))
	if view.Linked == nil || view.Linked.Account != fake.email {
		t.Fatalf("the screen reports the connection as %+v", view.Linked)
	}
}

// A refusal at the provider reaches the screen in the provider's own words, and
// nothing is stored.
func TestConnectFlowReportsAProviderRefusal(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, testDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(st.Close)
	clearGoogleConfig(t, st)
	fake := newFakeProvider(t)
	c := newIntegrationClient(t, st, fake)

	c.providers(c.do(http.MethodPut, "/api/integrations/google",
		`{"clientId":"1234.apps.googleusercontent.com","clientSecret":"GOCSPX-x"}`))

	rec := c.do(http.MethodGet, "/api/integrations/google/connect", "")
	location, _ := url.Parse(rec.Header().Get("Location"))
	state := location.Query().Get("state")
	var handshake *http.Cookie
	for _, cookie := range rec.Result().Cookies() {
		if cookie.Name == stateCookie {
			handshake = cookie
		}
	}

	// The fake refuses a code it does not know, which is what a replayed or stale
	// callback looks like.
	denied := httptest.NewRequest(http.MethodGet,
		"/oauth/callback/google?code=stale&state="+state, nil)
	denied.Host = integrationHost
	denied.AddCookie(c.cookie())
	denied.AddCookie(handshake)
	rec = httptest.NewRecorder()
	c.mux.ServeHTTP(rec, denied)
	if rec.Code != http.StatusFound {
		t.Fatalf("a refused code = %d", rec.Code)
	}
	back, _ := url.Parse(rec.Header().Get("Location"))
	if !strings.Contains(back.Query().Get("integrationError"), "refused") {
		t.Fatalf("the screen is told %q", back.Query().Get("integrationError"))
	}

	var rows int
	if err := st.DB().QueryRow(ctx,
		`SELECT count(*) FROM integration WHERE usr_id = $1`, c.user).Scan(&rows); err != nil {
		t.Fatalf("count the connections: %v", err)
	}
	if rows != 0 {
		t.Fatalf("a refused exchange stored %d connections", rows)
	}
}
