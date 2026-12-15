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
	"net/http"
	"time"

	"github.com/muava12/pl_mail/server/internal/auth"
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
