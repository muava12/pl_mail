//go:build integration

package main

// The AI settings card is only real once the server mounts its routes (#129).
//
// PR #127 shipped server/internal/ai and web/src/settings/Ai.tsx, and nothing
// reached a request: no handler was registered and no screen imported the card.
// These two calls prove the wiring, over the same mux the binary serves, and not
// the handler in isolation — the handler's own answers are tested in
// internal/ai.
//
//   - without a session cookie the route answers 401, so an anonymous browser
//     cannot read the endpoint or spend somebody's model time;
//   - with the cookie a signed-in browser holds it answers 200 and the JSON the
//     card renders from, so Settings → Assistant has something to draw.

import (
	"encoding/json"
	"net/http"
	"testing"
)

// aiScreenAnswer is the part of the body these calls read: the card draws the
// rest, and internal/ai owns its shape.
type aiScreenAnswer struct {
	Config   map[string]any   `json:"config"`
	Features []map[string]any `json:"features"`
	Operator bool             `json:"operator"`
}

func TestAISettingsRouteIsMounted(t *testing.T) {
	srv := newScopeServer(t)

	t.Run("no session", func(t *testing.T) {
		res, err := http.Get(srv.URL + "/api/settings/ai")
		if err != nil {
			t.Fatalf("GET /api/settings/ai: %v", err)
		}
		defer res.Body.Close()

		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("no cookie -> %d, want 401", res.StatusCode)
		}
		// A 404 here would mean the route is not mounted, which is the state this
		// test exists to end: say so instead of blaming the session.
		if res.StatusCode == http.StatusNotFound {
			t.Fatal("the AI settings route is not registered on the server's mux")
		}
		if ct := res.Header.Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Fatalf("401 answered %q, want JSON the card can read", ct)
		}
	})

	t.Run("signed in", func(t *testing.T) {
		st := openScopeStore(t)
		u := newScopeUser(t, st, "ai-wiring", false)

		req, err := http.NewRequest(http.MethodGet, srv.URL+"/api/settings/ai", nil)
		if err != nil {
			t.Fatalf("request: %v", err)
		}
		req.Header.Set("Cookie", sessionCookieOf(t, u))

		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET /api/settings/ai with a session: %v", err)
		}
		defer res.Body.Close()

		if res.StatusCode != http.StatusOK {
			t.Fatalf("with a session -> %d, want 200", res.StatusCode)
		}

		var body aiScreenAnswer
		if err := json.NewDecoder(res.Body).Decode(&body); err != nil {
			t.Fatalf("decode: %v", err)
		}
		if body.Config == nil {
			t.Fatal("the answer carries no config, so the card has no fields to draw")
		}
		// The card draws one row per feature, and the two switches are the reason
		// the screen exists: no features means a card with nothing on it.
		if len(body.Features) != 2 {
			t.Fatalf("%d features, want 2 (search and summary)", len(body.Features))
		}
	})
}
