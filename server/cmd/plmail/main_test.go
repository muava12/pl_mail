package main

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/webui"
)

// fixtureWebroot writes a minimal built bundle: a Vite manifest and one asset.
func fixtureWebroot(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, ".vite"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(root, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	manifest := `{"src/main.tsx":{"file":"assets/main-abc123.js","css":["assets/main-abc123.css"],"isEntry":true}}`
	if err := os.WriteFile(filepath.Join(root, ".vite", "manifest.json"), []byte(manifest), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "assets", "main-abc123.js"), []byte("console.log('shell')"), 0o644); err != nil {
		t.Fatal(err)
	}
	return root
}

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	ui, err := webui.New(fixtureWebroot(t))
	if err != nil {
		t.Fatalf("webui.New: %v", err)
	}
	return httptest.NewServer(newMux(ui))
}

func TestHealthz(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	res, err := http.Get(s.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", res.StatusCode)
	}
}

func TestSessionRequiresAppPassword(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	for name, header := range map[string]string{
		"no auth":     "",
		"jwt bearer":  "Bearer eyJh.b25l.c3Ry",
		"plain basic": "Basic " + base64.StdEncoding.EncodeToString([]byte("me@example.com:horse")),
	} {
		req, _ := http.NewRequest(http.MethodGet, s.URL+"/.well-known/jmap", nil)
		if header != "" {
			req.Header.Set("Authorization", header)
		}
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.StatusCode != http.StatusUnauthorized {
			t.Fatalf("%s: got status %d, want 401", name, res.StatusCode)
		}
		if ctype := res.Header.Get("Content-Type"); !strings.HasPrefix(ctype, "application/problem+json") {
			t.Fatalf("%s: got content type %q, want application/problem+json", name, ctype)
		}
		res.Body.Close()
	}
}

func TestSessionWithAppPassword(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	req, _ := http.NewRequest(http.MethodGet, s.URL+"/.well-known/jmap", nil)
	req.Header.Set("Authorization", "Bearer plmail_deadbeef")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET session: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", res.StatusCode)
	}
	var session jmapSession
	if err := json.NewDecoder(res.Body).Decode(&session); err != nil {
		t.Fatalf("decode session: %v", err)
	}
	if session.APIURL != "/jmap/api" {
		t.Fatalf("got apiUrl %q, want /jmap/api", session.APIURL)
	}
	if _, ok := session.Capabilities["urn:ietf:params:jmap:core"]; !ok {
		t.Fatalf("missing core capability, got %v", session.Capabilities)
	}
}

func TestShellAndAssets(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	req, _ := http.NewRequest(http.MethodGet, s.URL+"/threads", nil)
	req.AddCookie(&http.Cookie{Name: "plmail_theme", Value: "dark"})
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("GET /threads: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", res.StatusCode)
	}
	body := make([]byte, 2048)
	n, _ := res.Body.Read(body)
	page := string(body[:n])
	for _, want := range []string{`data-theme="dark"`, `/assets/main-abc123.js`, `/assets/main-abc123.css`, `id="root"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("shell missing %q:\n%s", want, page)
		}
	}

	asset, err := http.Get(s.URL + "/assets/main-abc123.js")
	if err != nil {
		t.Fatalf("GET asset: %v", err)
	}
	defer asset.Body.Close()
	if asset.StatusCode != http.StatusOK {
		t.Fatalf("asset status %d, want 200", asset.StatusCode)
	}
}

func TestUnknownAPIPathIsNotShell(t *testing.T) {
	s := newTestServer(t)
	defer s.Close()

	res, err := http.Get(s.URL + "/jmap/nope")
	if err != nil {
		t.Fatalf("GET /jmap/nope: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusNotFound {
		t.Fatalf("got status %d, want 404 for an API path", res.StatusCode)
	}
}
