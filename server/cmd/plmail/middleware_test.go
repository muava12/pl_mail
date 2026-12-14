package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// captureLog points the stdlib logger at a buffer for one test and puts it back.
func captureLog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	before := log.Writer()
	log.SetOutput(&buf)
	t.Cleanup(func() { log.SetOutput(before) })
	return &buf
}

func okHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"ok":true}`))
	})
}

// A panic must reach the client as the JSON body every other route writes, not
// as a closed socket (issue #170).
func TestRecoverPanicAnswers500WithAJSONBody(t *testing.T) {
	logs := captureLog(t)
	handler := withMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		panic("the handler gave up")
	}))

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/threads", nil))

	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("status = %d, want %d", rec.Code, http.StatusInternalServerError)
	}
	var body map[string]string
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("body is not JSON: %v: %s", err, rec.Body.String())
	}
	if body["error"] == "" {
		t.Errorf("body carries no error: %s", rec.Body.String())
	}
	if !strings.Contains(rec.Body.String(), "could not finish that") {
		t.Errorf("body = %s, want the fixed sentence", rec.Body.String())
	}
	if !strings.Contains(logs.String(), "the handler gave up") {
		t.Errorf("the log lost the panic: %s", logs.String())
	}
}

// The access line carries the path and never the query string: a query can hold
// a token, and this line is kept in the operator's ring (issue #170).
func TestAccessLogCarriesThePathNotTheQuery(t *testing.T) {
	logs := captureLog(t)
	handler := withMiddleware(okHandler())

	rec := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodGet, "/api/mail/search?q=invoice&token=plmail_secret", nil)
	handler.ServeHTTP(rec, request)

	line := logs.String()
	if !strings.Contains(line, "GET /api/mail/search 200") {
		t.Errorf("line = %q, want method, path and status", line)
	}
	for _, secret := range []string{"token", "plmail_secret", "invoice", "?"} {
		if strings.Contains(line, secret) {
			t.Errorf("line carries %q: %q", secret, line)
		}
	}
	if !strings.HasSuffix(strings.TrimSpace(line), "ms") {
		t.Errorf("line carries no elapsed time: %q", line)
	}
}

// Three headers, on the answer of every route, including the one the recover
// writes (issue #170).
func TestSecurityHeadersOnEveryAnswer(t *testing.T) {
	want := map[string]string{
		"X-Content-Type-Options": "nosniff",
		"Referrer-Policy":        "strict-origin-when-cross-origin",
		"X-Frame-Options":        "SAMEORIGIN",
	}

	handlers := map[string]http.Handler{
		"a route": withMiddleware(okHandler()),
		"a panic": withMiddleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
			panic("the handler gave up")
		})),
	}

	captureLog(t)
	for name, handler := range handlers {
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/mail/folders", nil))
		for header, value := range want {
			if got := rec.Header().Get(header); got != value {
				t.Errorf("%s: %s = %q, want %q", name, header, got, value)
			}
		}
	}
}

// The event stream asks for a Flusher, so the wrapper must forward it: without
// this the JMAP event stream stops streaming (issue #170).
func TestStatusRecorderFlushes(t *testing.T) {
	captureLog(t)
	handler := withMiddleware(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		flusher, ok := w.(http.Flusher)
		if !ok {
			t.Error("the wrapped writer is not a Flusher")
			return
		}
		flusher.Flush()
	}))
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/jmap/eventsource", nil))
	if !rec.Flushed {
		t.Error("Flush did not reach the response writer")
	}
}
