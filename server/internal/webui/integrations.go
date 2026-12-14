// Settings → Integrations (#94).
//
// An OAuth provider needs three things before anyone can connect it: a client ID,
// a client secret, and the return address registered in the provider's console.
// The reference keeps the first two in integration_provider_config and never shows
// the secret again after it is saved (admin/integrations/_form.html.twig renders a
// mask); this file does the same for the port, and adds the one thing a screen
// could not do before: the return address is printed from the route the server
// actually serves, so pasting it into the console cannot drift from the callback.
//
// Three rules run through it, and each one is a way the screen can lie:
//
//   - The secret is sealed with server/internal/enc and is never a field of any
//     answer here. HasClientSecret is what the screen masks with.
//   - The redirect URI is built from one function, called by the read and by the
//     authorize redirect. Two call sites would eventually disagree, and the
//     disagreement shows up as redirect_uri_mismatch at Google with nothing on
//     screen to explain it.
//   - An unconfigured provider answers what is missing instead of pretending. The
//     Connect button is disabled from the same body the read returns, and the
//     connect route answers 409 to a stale tab rather than sending the browser to
//     Google with a blank client_id.
//
// The flow itself is behind the credentials: it works the day an owner saves them,
// and this port has never run it against Google (no owner client ID exists here).
// The tests drive it against a fake provider that speaks the same three requests.
package webui

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Endpoints are the three addresses one provider's OAuth flow speaks to. They are
// a value rather than constants so a test can point them at an httptest server:
// the flow is otherwise unreachable without the owner's client ID, which is the
// reason this screen exists at all.
type Endpoints struct {
	Authorize string
	Token     string
	UserInfo  string
}

// providerSpec is one provider the screen offers, and the only place its name,
// console address and endpoints live. Adding Microsoft or Nextcloud later is one
// entry here plus its driver, not a second branch in every handler.
type providerSpec struct {
	// Key is the integration_provider_config.provider value, and the {provider}
	// segment of the two flow routes. It is stored, so it never changes.
	Key string
	// Label is what the screen calls it.
	Label string
	// Console is where the owner registers the redirect URI.
	Console string
	// Scopes are what the flow asks for. openid, email and profile are what make
	// the callback able to name the account it linked; a file driver adds its own
	// scope to this list when it lands. Google asks for the mailbox and its
	// calendars on one grant, so a single consent screen covers mail and calendar.
	Scopes    []string
	Endpoints Endpoints
}

// googleProvider is Google, the one provider #94 asks for first.
var googleProvider = providerSpec{
	Key:     "google",
	Label:   "Google",
	Console: "https://console.cloud.google.com/auth/clients",
	// Both are restricted scopes (#157): the project must list them on its
	// consent screen, and an unverified project shows Google's warning first.
	Scopes: []string{
		"openid", "email", "profile",
		"https://mail.google.com/",
		"https://www.googleapis.com/auth/calendar",
	},
	Endpoints: Endpoints{
		Authorize: "https://accounts.google.com/o/oauth2/v2/auth",
		Token:     "https://oauth2.googleapis.com/token",
		UserInfo:  "https://openidconnect.googleapis.com/v1/userinfo",
	},
}

// integrationProviders is every provider the screen draws, in order.
var integrationProviders = []providerSpec{googleProvider}

// callbackPath is the one address a provider sends the browser back to. It is a
// constant and every provider registers it with its key, because the address that
// was registered in a console outlives any change to this file: renaming the route
// breaks every connection already authorised against it.
const callbackPath = "/oauth/callback/"

// stateCookie carries the handshake between the connect redirect and the callback.
// Short-lived and scoped to the callback path, so it is not sent with every page.
const stateCookie = "plmail_oauth_state"

const stateTTL = 10 * time.Minute

// RedirectURI is the address registered in a provider's console, and the one the
// authorize request sends. One function, two callers: the screen prints exactly
// what the flow will use.
//
// base is the origin the request reached this server at, from the same helper the
// JMAP session document uses (cmd/plmail's requestBaseURL). A request with no Host
// at all yields the path alone; nothing else in this file can invent an origin.
func RedirectURI(base, provider string) string {
	return base + callbackPath + provider
}

// Integrations serves Settings → Integrations: the credentials screen and the
// authorize/return pair that uses them.
type Integrations struct {
	Store    *store.Store
	Sessions *auth.Sessions

	// BaseURL is the origin a request reached this server at. cmd/plmail hands in
	// its own requestBaseURL, so the printed redirect URI is built from the same
	// scheme and Host the JMAP session document is built from.
	BaseURL func(*http.Request) string

	// Client runs the token exchange. nil is http.DefaultClient; the tests point
	// it at the fake provider's transport.
	Client *http.Client

	// Google replaces Google's three endpoints, for tests. nil uses the real ones.
	Google *Endpoints
}

// Register puts the screen's routes and the callback on the server's mux.
func (i *Integrations) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/integrations", i.list)
	mux.HandleFunc("PUT /api/integrations/{provider}", i.save)
	mux.HandleFunc("GET /api/integrations/{provider}/connect", i.connect)
	mux.HandleFunc("GET "+callbackPath+"{provider}", i.callback)
}

// integrationLink is the account one person has connected to a provider, as the
// screen reports it: the provider's own name for the account, and when it was
// linked. No token is a field, for the reason no password is one on the accounts
// screen.
type integrationLink struct {
	Account     string `json:"account"`
	ConnectedAt string `json:"connectedAt"`
}

// integrationView is one provider as the screen draws it. Missing names the
// fields still to fill in, so the screen can say what is wrong in its own words
// instead of a sentence the server wrote.
type integrationView struct {
	Provider        string           `json:"provider"`
	Label           string           `json:"label"`
	ConsoleURL      string           `json:"consoleUrl"`
	ClientID        string           `json:"clientId"`
	HasClientSecret bool             `json:"hasClientSecret"`
	Configured      bool             `json:"configured"`
	Missing         []string         `json:"missing"`
	RedirectURI     string           `json:"redirectUri"`
	Linked          *integrationLink `json:"linked"`
}

// integrationsBody is the whole screen in one answer. Both the read and the save
// reply with it, so the screen never merges two shapes.
type integrationsBody struct {
	Providers []integrationView `json:"providers"`
}

// providerConfig is the credential row, as this file needs it. The secret is the
// sealed value: nothing here opens it.
type providerConfig struct {
	ClientID string
	// Secret is set when a secret is stored, and never carries its plaintext.
	Secret string
	// Enabled is the row's is_enabled column. A row this screen writes is always
	// enabled; the column is read anyway, so a row an administrator disabled in
	// the reference is not offered here.
	Enabled bool
}

// connectable reports whether the flow has everything it needs. All three are
// required: a client ID with no secret authorises nothing, and a disabled row is a
// decision not to offer the provider.
func (c providerConfig) connectable() bool {
	return c.Enabled && strings.TrimSpace(c.ClientID) != "" && c.Secret != ""
}

// missing names the fields still to fill in, in the order the screen draws them.
func (c providerConfig) missing() []string {
	out := make([]string, 0, 2)
	if strings.TrimSpace(c.ClientID) == "" {
		out = append(out, "clientId")
	}
	if c.Secret == "" {
		out = append(out, "clientSecret")
	}
	return out
}

func (i *Integrations) list(w http.ResponseWriter, r *http.Request) {
	sess, ok := i.signedIn(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	body, err := i.screen(r.Context(), sess.UserID, r)
	if err != nil {
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read your integrations.")
		return
	}
	writeJSONBody(w, http.StatusOK, body)
}

// saveBody is the credential form. An empty clientSecret keeps the sealed one
// already stored, which is how a masked field says "unchanged": editing the client
// ID must not forget the secret.
type saveBody struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
}

func (i *Integrations) save(w http.ResponseWriter, r *http.Request) {
	sess, ok := i.signedIn(r)
	if !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	spec, ok := providerOf(r.PathValue("provider"))
	if !ok {
		writeAppearanceError(w, http.StatusNotFound, "This server knows no such provider.")
		return
	}
	var body saveBody
	if err := decodeJSON(w, r, &body, 8<<10); err != nil {
		writeAppearanceError(w, http.StatusBadRequest, err.Error())
		return
	}
	clientID := strings.TrimSpace(body.ClientID)
	if clientID == "" {
		writeAppearanceError(w, http.StatusBadRequest,
			"A client ID is needed. Paste the one from the provider's console.")
		return
	}
	if len(clientID) > 255 {
		writeAppearanceError(w, http.StatusBadRequest, "That client ID is longer than 255 characters.")
		return
	}

	// An empty secret is nil, so the upsert keeps the stored one instead of
	// overwriting it with nothing.
	var sealed *string
	if secret := strings.TrimSpace(body.ClientSecret); secret != "" {
		key, err := enc.KeyFromEnv()
		if err != nil {
			writeAppearanceError(w, http.StatusServiceUnavailable,
				"This server has no encryption key, so it cannot keep a secret. Set APP_ENCRYPTION_KEY and try again.")
			return
		}
		box, err := enc.Seal(secret, key)
		if err != nil {
			writeAppearanceError(w, http.StatusInternalServerError, "The server could not seal that secret.")
			return
		}
		sealed = &box
	}

	if _, err := i.Store.DB().Exec(r.Context(), `
		INSERT INTO integration_provider_config
			(provider, is_enabled, client_id, client_secret, settings, created_at, updated_at)
		VALUES ($1, true, $2, $3, '{}'::jsonb, now(), now())
		ON CONFLICT (provider) DO UPDATE SET
			client_id = EXCLUDED.client_id,
			client_secret = COALESCE(EXCLUDED.client_secret, integration_provider_config.client_secret),
			is_enabled = true,
			updated_at = now()`, spec.Key, clientID, sealed); err != nil {
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not save those credentials.")
		return
	}

	body2, err := i.screen(r.Context(), sess.UserID, r)
	if err != nil {
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read your integrations.")
		return
	}
	writeJSONBody(w, http.StatusOK, body2)
}

// connect sends the browser to the provider's consent screen. It refuses before
// that when the credentials are missing, so a stale tab gets a sentence and not a
// Google error page about an empty client_id.
func (i *Integrations) connect(w http.ResponseWriter, r *http.Request) {
	if _, ok := i.signedIn(r); !ok {
		writeAppearanceError(w, http.StatusUnauthorized, "Sign in first.")
		return
	}
	spec, ok := providerOf(r.PathValue("provider"))
	if !ok {
		writeAppearanceError(w, http.StatusNotFound, "This server knows no such provider.")
		return
	}
	cfg, err := i.readConfig(r.Context(), spec)
	if err != nil {
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not read those credentials.")
		return
	}
	if !cfg.connectable() {
		writeAppearanceError(w, http.StatusConflict,
			spec.Label+" is not set up yet. Save its client ID and client secret here, and register the redirect URI in its console.")
		return
	}

	key, err := stateKey()
	if err != nil {
		writeAppearanceError(w, http.StatusServiceUnavailable,
			"This server has no encryption key, so it cannot run the handshake. Set APP_ENCRYPTION_KEY and try again.")
		return
	}
	state, err := newState()
	if err != nil {
		writeAppearanceError(w, http.StatusInternalServerError, "The server could not start the handshake.")
		return
	}
	http.SetCookie(w, &http.Cookie{
		Name: stateCookie, Value: sealState(key, spec.Key+"|"+state),
		Path: callbackPath, HttpOnly: true, SameSite: http.SameSiteLaxMode,
		MaxAge: int(stateTTL.Seconds()), Secure: r.TLS != nil,
	})

	endpoints := i.endpoints(spec)
	query := url.Values{
		"client_id":     {cfg.ClientID},
		"redirect_uri":  {RedirectURI(i.base(r), spec.Key)},
		"response_type": {"code"},
		"scope":         {strings.Join(spec.Scopes, " ")},
		// A refresh token is issued only for an offline grant, and Google issues
		// one only on the first consent unless prompt asks for it again. Both are
		// what make a connection survive an hour.
		"access_type": {"offline"},
		"prompt":      {"consent"},
		"state":       {state},
	}
	http.Redirect(w, r, endpoints.Authorize+"?"+query.Encode(), http.StatusFound)
}

// callback is where the provider returns the browser. It exchanges the code for a
// token, stores it sealed against the person who started the handshake, and sends
// the browser back to the settings screen with the account it linked.
func (i *Integrations) callback(w http.ResponseWriter, r *http.Request) {
	sess, ok := i.signedIn(r)
	if !ok {
		http.Redirect(w, r, "/settings?integrationError="+url.QueryEscape("Sign in first, then connect again."), http.StatusFound)
		return
	}
	spec, ok := providerOf(r.PathValue("provider"))
	if !ok {
		http.Redirect(w, r, "/settings?integrationError="+url.QueryEscape("This server knows no such provider."), http.StatusFound)
		return
	}

	// The provider may refuse before there is a code: a declined consent screen
	// arrives here with error and no code, and its own words are the ones to show.
	if refused := r.URL.Query().Get("error_description"); refused != "" {
		i.backWithError(w, r, refused)
		return
	}
	if refused := r.URL.Query().Get("error"); refused != "" {
		i.backWithError(w, r, refusalSentence(spec, refused))
		return
	}

	key, err := stateKey()
	if err != nil {
		i.backWithError(w, r, "This server has no encryption key, so it cannot finish the handshake.")
		return
	}
	cookie, err := r.Cookie(stateCookie)
	if err != nil {
		i.backWithError(w, r, "The handshake expired. Press Connect again.")
		return
	}
	handshake, ok := openState(key, cookie.Value)
	if !ok {
		i.backWithError(w, r, "The handshake did not match this server. Press Connect again.")
		return
	}
	want := spec.Key + "|" + r.URL.Query().Get("state")
	if handshake != want {
		i.backWithError(w, r, "The handshake did not match this browser. Press Connect again.")
		return
	}
	// The handshake is spent, so a reload of the callback address cannot replay it.
	http.SetCookie(w, &http.Cookie{
		Name: stateCookie, Value: "", Path: callbackPath, HttpOnly: true,
		SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})

	code := r.URL.Query().Get("code")
	if code == "" {
		i.backWithError(w, r, "The provider returned no code.")
		return
	}

	cfg, err := i.readConfig(r.Context(), spec)
	if err != nil {
		i.backWithError(w, r, "The server could not read those credentials.")
		return
	}
	if !cfg.connectable() {
		i.backWithError(w, r, spec.Label+" is not set up yet. Save its client ID and client secret first.")
		return
	}
	secret, err := enc.Open(cfg.Secret)
	if err != nil {
		i.backWithError(w, r, "The stored client secret could not be opened with this server's key.")
		return
	}

	token, err := i.exchange(r.Context(), spec, cfg.ClientID, secret, code, RedirectURI(i.base(r), spec.Key))
	if err != nil {
		i.backWithError(w, r, err.Error())
		return
	}
	account, err := i.linkedAccount(r.Context(), spec, token.AccessToken)
	if err != nil {
		i.backWithError(w, r, err.Error())
		return
	}
	if err := i.storeToken(r.Context(), sess.UserID, spec, account, token); err != nil {
		i.backWithError(w, r, "The server could not save the connection.")
		return
	}

	http.Redirect(w, r, "/settings?integration="+url.QueryEscape(spec.Key)+
		"&linked="+url.QueryEscape(account), http.StatusFound)
}

// ── Reading and writing the row ───────────────────────────────────────────────

// readConfig reads one provider's row. A missing row is not an error: an
// installation where nobody filled the form in is the state this screen exists to
// explain.
func (i *Integrations) readConfig(ctx context.Context, spec providerSpec) (providerConfig, error) {
	var (
		cfg    providerConfig
		id     *string
		secret *string
	)
	err := i.Store.DB().QueryRow(ctx, `
		SELECT client_id, client_secret, is_enabled FROM integration_provider_config
		WHERE provider = $1`, spec.Key).Scan(&id, &secret, &cfg.Enabled)
	if errors.Is(err, pgx.ErrNoRows) {
		return providerConfig{}, nil
	}
	if err != nil {
		return providerConfig{}, fmt.Errorf("read the config of %s: %w", spec.Key, err)
	}
	if id != nil {
		cfg.ClientID = *id
	}
	if secret != nil {
		cfg.Secret = *secret
	}
	return cfg, nil
}

// storeToken writes the connection the callback made. One row per person and
// provider: connecting a second Google account replaces the first, because the
// screen shows one connection and a row nobody can see is a token nobody rotates.
//
// The access and refresh tokens are sealed, like every other credential this
// port stores.
func (i *Integrations) storeToken(ctx context.Context, userID int32, spec providerSpec, account string, token tokenResponse) error {
	key, err := enc.KeyFromEnv()
	if err != nil {
		return fmt.Errorf("token needs a key: %w", err)
	}
	access, err := enc.Seal(token.AccessToken, key)
	if err != nil {
		return fmt.Errorf("seal the access token: %w", err)
	}
	var refresh *string
	if token.RefreshToken != "" {
		box, err := enc.Seal(token.RefreshToken, key)
		if err != nil {
			return fmt.Errorf("seal the refresh token: %w", err)
		}
		refresh = &box
	}
	var expiry *time.Time
	if token.ExpiresIn > 0 {
		at := time.Now().Add(time.Duration(token.ExpiresIn) * time.Second)
		expiry = &at
	}

	_, err = i.Store.DB().Exec(ctx, `
		INSERT INTO integration
			(provider, name, username, oauth_access_token, oauth_refresh_token, oauth_token_expiry,
			 oauth_granted_scopes, is_active, settings, last_checked_at, created_at, updated_at, usr_id)
		VALUES ($1, $2, $2, $3, $4, $5, $6, true, '{}'::jsonb, now(), now(), now(), $7)
		ON CONFLICT (usr_id, provider, name) DO UPDATE SET
			username = EXCLUDED.username,
			oauth_access_token = EXCLUDED.oauth_access_token,
			oauth_refresh_token = COALESCE(EXCLUDED.oauth_refresh_token, integration.oauth_refresh_token),
			oauth_token_expiry = EXCLUDED.oauth_token_expiry,
			oauth_granted_scopes = EXCLUDED.oauth_granted_scopes,
			is_active = true,
			last_checked_at = now(),
			updated_at = now()`,
		spec.Key, account, access, refresh, expiry, token.Scope, userID)
	if err != nil {
		return fmt.Errorf("store the connection to %s: %w", spec.Key, err)
	}
	return nil
}

// linked is the connection this person already has with a provider, if any.
func (i *Integrations) linked(ctx context.Context, userID int32, spec providerSpec) (*integrationLink, error) {
	var (
		account string
		updated time.Time
	)
	err := i.Store.DB().QueryRow(ctx, `
		SELECT username, updated_at FROM integration
		WHERE usr_id = $1 AND provider = $2 AND is_active
		ORDER BY updated_at DESC LIMIT 1`, userID, spec.Key).Scan(&account, &updated)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read the connection of user %d: %w", userID, err)
	}
	return &integrationLink{Account: account, ConnectedAt: updated.UTC().Format(time.RFC3339)}, nil
}

// screen builds the whole body: one view per provider, from the rows and the
// request's own origin.
func (i *Integrations) screen(ctx context.Context, userID int32, r *http.Request) (integrationsBody, error) {
	base := i.base(r)
	out := integrationsBody{Providers: make([]integrationView, 0, len(integrationProviders))}
	for _, spec := range integrationProviders {
		cfg, err := i.readConfig(ctx, spec)
		if err != nil {
			return integrationsBody{}, err
		}
		link, err := i.linked(ctx, userID, spec)
		if err != nil {
			return integrationsBody{}, err
		}
		out.Providers = append(out.Providers, integrationView{
			Provider:        spec.Key,
			Label:           spec.Label,
			ConsoleURL:      spec.Console,
			ClientID:        cfg.ClientID,
			HasClientSecret: cfg.Secret != "",
			Configured:      cfg.connectable(),
			Missing:         cfg.missing(),
			RedirectURI:     RedirectURI(base, spec.Key),
			Linked:          link,
		})
	}
	return out, nil
}

// ── The provider's three requests ─────────────────────────────────────────────

// tokenResponse is what an OAuth token endpoint answers, in the fields this screen
// uses. Error is present instead when the exchange is refused.
type tokenResponse struct {
	AccessToken  string `json:"access_token"`
	RefreshToken string `json:"refresh_token"`
	ExpiresIn    int    `json:"expires_in"`
	Scope        string `json:"scope"`
	Error        string `json:"error"`
	ErrorDetail  string `json:"error_description"`
}

// exchange trades the code for a token. The client secret goes in the body, which
// is what Google's token endpoint expects for a server-side client.
func (i *Integrations) exchange(ctx context.Context, spec providerSpec, clientID, clientSecret, code, redirectURI string) (tokenResponse, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"client_id":     {clientID},
		"client_secret": {clientSecret},
		"redirect_uri":  {redirectURI},
	}
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, i.endpoints(spec).Token,
		strings.NewReader(form.Encode()))
	if err != nil {
		return tokenResponse{}, errors.New("The provider's token address is not usable.")
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	var out tokenResponse
	status, err := i.do(req, &out)
	if err != nil {
		return tokenResponse{}, err
	}
	// The provider's own sentence first: a refused grant says why in the body, and
	// "the provider answered 400" is a sentence nobody can act on.
	if out.Error != "" {
		return tokenResponse{}, fmt.Errorf("The provider refused the connection: %s", providerSentence(out))
	}
	if status >= 400 {
		return tokenResponse{}, fmt.Errorf("The provider answered %d to the token request.", status)
	}
	if out.AccessToken == "" {
		return tokenResponse{}, errors.New("The provider answered no access token.")
	}
	return out, nil
}

// linkedAccount asks the provider who authorised the token, which is the account
// the screen reports. Nothing is stored until this answered: a token with no name
// attached is a connection nobody can identify.
func (i *Integrations) linkedAccount(ctx context.Context, spec providerSpec, accessToken string) (string, error) {
	callCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(callCtx, http.MethodGet, i.endpoints(spec).UserInfo, nil)
	if err != nil {
		return "", errors.New("The provider's profile address is not usable.")
	}
	req.Header.Set("Authorization", "Bearer "+accessToken)
	req.Header.Set("Accept", "application/json")
	var out struct {
		Email string `json:"email"`
	}
	status, err := i.do(req, &out)
	if err != nil {
		return "", err
	}
	if status >= 400 {
		return "", fmt.Errorf("The provider answered %d when asked which account it linked.", status)
	}
	if out.Email == "" {
		return "", errors.New("The provider did not say which account it linked.")
	}
	if len(out.Email) > 100 {
		return "", errors.New("The provider answered an address this server cannot store.")
	}
	return out.Email, nil
}

// do runs one request against the provider, decodes its JSON body and answers the
// status. A transport failure is a sentence of its own, because an unreachable
// provider and a refused request are different things and the screen must not blur
// them.
func (i *Integrations) do(req *http.Request, dst any) (int, error) {
	client := i.Client
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, errors.New("The server could not reach " + req.URL.Host + ". Check this server's network and try again.")
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	if err != nil {
		return resp.StatusCode, errors.New("The provider's answer could not be read.")
	}
	if err := json.Unmarshal(body, dst); err != nil {
		return resp.StatusCode, fmt.Errorf("The provider answered %d with something this server does not read.", resp.StatusCode)
	}
	return resp.StatusCode, nil
}

// endpoints is the provider's three addresses, or the test's replacement for them.
func (i *Integrations) endpoints(spec providerSpec) Endpoints {
	if spec.Key == googleProvider.Key && i.Google != nil {
		return *i.Google
	}
	return spec.Endpoints
}

// base is the origin a request reached this server at. cmd/plmail supplies the
// same helper the JMAP session document uses; a handler built without it (a test,
// or a future caller) still answers, with the path alone.
func (i *Integrations) base(r *http.Request) string {
	if i.BaseURL == nil {
		return ""
	}
	return i.BaseURL(r)
}

// ── Small helpers ─────────────────────────────────────────────────────────────

// providerOf maps the path segment onto a provider the screen offers. A key this
// server does not know is a 404, never a guess.
func providerOf(key string) (providerSpec, bool) {
	for _, spec := range integrationProviders {
		if spec.Key == key {
			return spec, true
		}
	}
	return providerSpec{}, false
}

// backWithError sends the browser to the settings screen with the sentence to
// show. The callback is a redirect target, so it cannot answer a page of its own:
// the screen is where a person reads what happened.
func (i *Integrations) backWithError(w http.ResponseWriter, r *http.Request, message string) {
	http.Redirect(w, r, "/settings?integrationError="+url.QueryEscape(message), http.StatusFound)
}

// signedIn opens the session cookie and proves it was minted for the password the
// row still holds.
func (i *Integrations) signedIn(r *http.Request) (auth.Session, bool) {
	return sessionOf(i.Store, i.Sessions, r)
}

// sessionOf is the one way a webui screen resolves a signed-in person. The cookie
// is only a session while the password it was minted for is still the row's, which
// is what a reset changes.
func sessionOf(st *store.Store, sessions *auth.Sessions, r *http.Request) (auth.Session, bool) {
	if st == nil || sessions == nil {
		return auth.Session{}, false
	}
	c, err := r.Cookie(auth.CookieName)
	if err != nil {
		return auth.Session{}, false
	}
	sess, err := sessions.Open(c.Value)
	if err != nil {
		return auth.Session{}, false
	}
	hash, err := st.PasswordHash(r.Context(), sess.UserID)
	if err != nil {
		return auth.Session{}, false
	}
	if !sessions.Match(sess, hash) {
		return auth.Session{}, false
	}
	return sess, true
}

// stateKey derives the handshake key from the one secret this process already has,
// so the state cookie needs no second key to deploy.
func stateKey() ([32]byte, error) {
	base, err := enc.KeyFromEnv()
	if err != nil {
		return [32]byte{}, err
	}
	return sha256.Sum256(append(base[:], []byte("plmail-oauth-state-v1")...)), nil
}

// newState is the unguessable half of the handshake: 32 random bytes, which is
// what makes a forged callback with somebody else's code useless.
func newState() (string, error) {
	var raw [32]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(raw[:]), nil
}

// sealState signs the handshake value. Signed rather than stored: the schema is
// frozen and has no row for a pending handshake, and a cookie this process cannot
// verify is refused.
func sealState(key [32]byte, value string) string {
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(value))
	return value + "." + base64.RawURLEncoding.EncodeToString(mac.Sum(nil))
}

// openState verifies a handshake cookie and answers its value. False is the answer
// for every malformed, unsigned or altered cookie: there is no partial trust here.
func openState(key [32]byte, value string) (string, bool) {
	cut := strings.LastIndex(value, ".")
	if cut <= 0 {
		return "", false
	}
	payload, signature := value[:cut], value[cut+1:]
	got, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return "", false
	}
	mac := hmac.New(sha256.New, key[:])
	_, _ = mac.Write([]byte(payload))
	if !hmac.Equal(got, mac.Sum(nil)) {
		return "", false
	}
	return payload, true
}

// refusalSentence is what the screen says when the provider refused before it
// returned a code. Google answers a declined consent screen with
// error=access_denied and no description, and the bare code is a log word, not a
// sentence the person who pressed Cancel can act on. A code this file does not
// know goes through as it arrived: the provider's own word beats a sentence
// invented for an error nobody classified.
func refusalSentence(spec providerSpec, refused string) string {
	if refused == "access_denied" {
		return spec.Label + " did not grant access. Nothing was connected. Press Connect to try again."
	}
	return refused
}

// providerSentence is what a token endpoint said, without the code that means
// nothing to the person reading it.
func providerSentence(t tokenResponse) string {
	if t.ErrorDetail != "" {
		return t.ErrorDetail
	}
	if t.Error != "" {
		return t.Error
	}
	return "no reason given"
}
