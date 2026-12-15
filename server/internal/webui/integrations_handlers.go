package webui

import (
	"net/http"
	"net/url"
	"strings"

	"github.com/muava12/pl_mail/server/internal/enc"
)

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

// backWithError sends the browser to the settings screen with the sentence to
// show. The callback is a redirect target, so it cannot answer a page of its own:
// the screen is where a person reads what happened.
func (i *Integrations) backWithError(w http.ResponseWriter, r *http.Request, message string) {
	http.Redirect(w, r, "/settings?integrationError="+url.QueryEscape(message), http.StatusFound)
}
