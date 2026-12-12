//go:build integration

package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

// Settings → Integrations (#94) on the mux the binary serves: the redirect URI the
// screen prints is built from the origin the request reached this server at, and
// the address it names answers. The webui tests prove the screen's own rules; this
// one proves the wiring, because requestBaseURL lives in this package and the
// handler that needs it is built here.
func TestIntegrationsRoutesPrintTheOriginThisServerAnswers(t *testing.T) {
	st := openScopeStore(t)
	u := newScopeUser(t, st, "integrations", false)
	srv := newScopeServer(t)
	cookie := sessionCookieOf(t, u)

	// The playground database may hold credentials from another run: this test is
	// about the unconfigured state, so it starts from an empty row.
	if _, err := st.DB().Exec(context.Background(),
		`DELETE FROM integration_provider_config WHERE provider = 'google'`); err != nil {
		t.Fatalf("clear the row: %v", err)
	}
	t.Cleanup(func() {
		_, _ = st.DB().Exec(context.Background(),
			`DELETE FROM integration_provider_config WHERE provider = 'google'`)
		_, _ = st.DB().Exec(context.Background(), `DELETE FROM integration WHERE usr_id = $1`, u.userID)
	})

	status, body := accountCall(t, srv.URL, http.MethodGet, "/api/integrations", cookie, nil)
	if status != http.StatusOK {
		t.Fatalf("read = %d: %v", status, body)
	}
	providers, _ := body["providers"].([]any)
	if len(providers) != 1 {
		t.Fatalf("providers = %v", body["providers"])
	}
	google, _ := providers[0].(map[string]any)
	want := srv.URL + "/oauth/callback/google"
	if google["redirectUri"] != want {
		t.Fatalf("redirect URI = %v, want %s", google["redirectUri"], want)
	}
	if google["configured"] != false {
		t.Fatalf("an empty row reads as configured: %v", google)
	}

	// The origin is the request's, not this process's listen address: a proxy that
	// terminates TLS says so in the header the JMAP session document reads too.
	req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/integrations", nil)
	if err != nil {
		t.Fatalf("request: %v", err)
	}
	req.Header.Set("Cookie", cookie)
	req.Header.Set("X-Forwarded-Proto", "https")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("read behind a proxy: %v", err)
	}
	defer resp.Body.Close()
	var proxied map[string]any
	if err := json.NewDecoder(resp.Body).Decode(&proxied); err != nil {
		t.Fatalf("decode: %v", err)
	}
	first, _ := proxied["providers"].([]any)
	head, _ := first[0].(map[string]any)
	if head["redirectUri"] != "https://"+strings.TrimPrefix(srv.URL, "http://")+"/oauth/callback/google" {
		t.Fatalf("behind a proxy the screen prints %v", head["redirectUri"])
	}

	// The printed address is a route this server answers, and connecting without
	// credentials is refused rather than sent to Google with a blank client id.
	callback, err := url.Parse(want)
	if err != nil {
		t.Fatalf("parse the redirect URI: %v", err)
	}
	resp, err = http.Get(srv.URL + callback.Path + "?code=x")
	if err != nil {
		t.Fatalf("callback: %v", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		t.Fatalf("%s answers no route", want)
	}

	status, _ = accountCall(t, srv.URL, http.MethodGet, "/api/integrations/google/connect", cookie, nil)
	if status != http.StatusConflict {
		t.Fatalf("connect while unconfigured = %d, want 409", status)
	}
}
