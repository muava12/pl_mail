// The two claims Settings → Integrations makes that need no database: the redirect
// URI it prints is an address this server actually serves, and a handshake cookie
// signed by anyone else is refused.
package webui

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The screen prints the redirect URI for a person to paste into a console, so a
// printer that drifted from the route would be discovered as redirect_uri_mismatch
// at the provider, with nothing on screen to explain it. Comparing the two here is
// what keeps them one address.
func TestPrintedRedirectURIAddressesTheRouteTheServerServes(t *testing.T) {
	mux := http.NewServeMux()
	(&Integrations{}).Register(mux)

	for _, spec := range integrationProviders {
		uri := RedirectURI("https://mail.example", spec.Key)
		if want := "https://mail.example/oauth/callback/" + spec.Key; uri != want {
			t.Fatalf("redirect URI is %q, want %q", uri, want)
		}

		path := strings.TrimPrefix(uri, "https://mail.example")
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		// Signed out is the answer this route gives without a cookie, and it is
		// still an answer: 404 is the only status that says the address is wrong.
		if rec.Code == http.StatusNotFound {
			t.Fatalf("%s answers no route: %d", path, rec.Code)
		}
	}
}

// A handshake cookie is the only thing that proves a callback belongs to the
// browser that started it, so a value signed with another key, altered, or missing
// its signature must all be refused.
func TestHandshakeCookieIsAcceptedOnlyWhenItIsIntact(t *testing.T) {
	key := [32]byte{1, 2, 3}
	other := [32]byte{9, 9, 9}

	sealed := sealState(key, "google|abc123")
	if got, ok := openState(key, sealed); !ok || got != "google|abc123" {
		t.Fatalf("a cookie this server signed reads %q, %v", got, ok)
	}
	if _, ok := openState(other, sealed); ok {
		t.Fatal("a cookie signed with another key is accepted")
	}
	if _, ok := openState(key, strings.Replace(sealed, "google|", "google2|", 1)); ok {
		t.Fatal("an altered cookie is accepted")
	}
	if _, ok := openState(key, "google|abc123"); ok {
		t.Fatal("an unsigned cookie is accepted")
	}
}

// The unconfigured state is what disables the Connect button, so it has to be one
// answer: a client ID with no secret is not connectable, and it names the field
// still to fill in.
func TestProviderConfigNamesWhatIsMissing(t *testing.T) {
	cases := []struct {
		name  string
		cfg   providerConfig
		miss  []string
		ready bool
	}{
		{"nothing saved", providerConfig{}, []string{"clientId", "clientSecret"}, false},
		{"secret only", providerConfig{Secret: "enc:v1:x", Enabled: true}, []string{"clientId"}, false},
		{"id only", providerConfig{ClientID: "id.apps.googleusercontent.com", Enabled: true}, []string{"clientSecret"}, false},
		{"disabled row", providerConfig{ClientID: "id", Secret: "enc:v1:x"}, nil, false},
		{"complete", providerConfig{ClientID: "id", Secret: "enc:v1:x", Enabled: true}, nil, true},
	}
	for _, c := range cases {
		got := c.cfg.missing()
		if strings.Join(got, ",") != strings.Join(c.miss, ",") {
			t.Errorf("%s: missing %v, want %v", c.name, got, c.miss)
		}
		if c.cfg.connectable() != c.ready {
			t.Errorf("%s: connectable %v, want %v", c.name, c.cfg.connectable(), c.ready)
		}
	}
}

// A declined consent screen comes back as error=access_denied with no
// description, and the callback puts that value in the screen's address as the
// sentence to show. The code alone says nothing a person can act on, so the one
// case that is certain gets a sentence; anything else stays the provider's word.
func TestRefusalSentenceIsASentenceForADeclinedConsent(t *testing.T) {
	got := refusalSentence(googleProvider, "access_denied")
	if !strings.Contains(got, "did not grant access") || !strings.Contains(got, "Nothing was connected") {
		t.Fatalf("a declined consent is shown as %q", got)
	}
	if strings.Contains(got, "access_denied") {
		t.Fatalf("a declined consent still shows the code: %q", got)
	}
	if other := refusalSentence(googleProvider, "invalid_scope"); other != "invalid_scope" {
		t.Fatalf("an unclassified refusal is shown as %q", other)
	}
}
