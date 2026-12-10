package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestServer() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", handleHealthz)
	mux.HandleFunc("GET /.well-known/jmap", handleSession)
	mux.HandleFunc("GET /jmap/session", handleSession)
	return httptest.NewServer(mux)
}

func TestHealthz(t *testing.T) {
	s := newTestServer()
	defer s.Close()

	res, err := http.Get(s.URL + "/healthz")
	if err != nil {
		t.Fatalf("GET /healthz: %v", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		t.Fatalf("got status %d, want 200", res.StatusCode)
	}
	body, _ := io.ReadAll(res.Body)
	if string(body) != "ok" {
		t.Fatalf("got body %q, want ok", string(body))
	}
}

func TestSessionRequiresAppPassword(t *testing.T) {
	s := newTestServer()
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
		ctype := res.Header.Get("Content-Type")
		if !strings.HasPrefix(ctype, "application/problem+json") {
			t.Fatalf("%s: got content type %q, want application/problem+json", name, ctype)
		}
		res.Body.Close()
	}
}

func TestSessionWithAppPassword(t *testing.T) {
	s := newTestServer()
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
