package calendar

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	cal "github.com/muava12/pl_mail/server/internal/calendar"
)

// The browser's calendar routes: they go through the JMAP method, and they answer
// what the form can point at. Every route is proved here over a fake store, and the
// wiring a cookie actually reaches is proved in cmd/plmail.

// newEvents is the surface over the fake handler, signed in to account 7.
func newEvents(t *testing.T) (*http.ServeMux, *Handler, *fakeWriter) {
	t.Helper()
	h, _, writer := newSetHandler(t)
	surface := &Events{
		Handler: h,
		Account: func(*http.Request) (int32, bool) { return 7, true },
	}
	mux := http.NewServeMux()
	surface.Register(mux)
	return mux, h, writer
}

func do(t *testing.T, mux *http.ServeMux, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, path, reader)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return body
}

// A create answers the id this server minted, which is what the page then selects.
func TestEventsRouteCreates(t *testing.T) {
	mux, _, writer := newEvents(t)

	rec := do(t, mux, http.MethodPost, "/api/calendar/events", `{
		"calendarIds":{"3":true},"title":"Kickoff","start":"2026-06-02T09:00:00",
		"duration":"PT1H","timeZone":"Europe/Berlin"}`)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	if body["id"] != "42" {
		t.Errorf("id = %v, want 42", body["id"])
	}
	if uid, _ := body["uid"].(string); !strings.HasSuffix(uid, "@plmail") {
		t.Errorf("uid = %v, want the minted one", body["uid"])
	}
	if len(writer.created) != 1 || writer.created[0].Title != "Kickoff" {
		t.Fatalf("writes = %+v", writer.created)
	}
}

// A refusal reaches the form as a sentence and the property to point at.
func TestEventsRouteRefusalNamesTheProperty(t *testing.T) {
	mux, _, writer := newEvents(t)

	rec := do(t, mux, http.MethodPost, "/api/calendar/events",
		`{"calendarIds":{"3":true},"title":"","start":"2026-06-02T09:00:00"}`)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400: %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	if message, _ := body["error"].(string); message == "" {
		t.Errorf("error = %v, want a sentence", body["error"])
	}
	properties, _ := body["properties"].([]any)
	if len(properties) != 1 || properties[0] != "title" {
		t.Errorf("properties = %v, want [title]", body["properties"])
	}
	if len(writer.created) != 0 {
		t.Errorf("a refused create was written: %+v", writer.created)
	}
}

// A patch answers the id it patched, and reaches the store as one write.
func TestEventsRouteUpdates(t *testing.T) {
	mux, handler, writer := newEvents(t)
	handler.Reader.(*fakeReader).events = []cal.Event{storedEvent(9, 3, "series@plmail.test", nil)}

	rec := do(t, mux, http.MethodPut, "/api/calendar/events/9", `{"title":"Quarto Q4"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if decode(t, rec)["id"] != "9" {
		t.Errorf("id = %v, want 9", decode(t, rec)["id"])
	}
	if len(writer.updated) != 1 || writer.updated[0].Title != "Quarto Q4" {
		t.Fatalf("writes = %+v", writer.updated)
	}
}

// Destroy answers the id, and an id that names nothing is 404 rather than 200.
func TestEventsRouteDestroys(t *testing.T) {
	mux, handler, writer := newEvents(t)
	handler.Reader.(*fakeReader).events = []cal.Event{storedEvent(9, 3, "series@plmail.test", nil)}

	rec := do(t, mux, http.MethodDelete, "/api/calendar/events/9", "")
	if rec.Code != http.StatusOK || decode(t, rec)["destroyed"] != "9" {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	if len(writer.deleted) != 1 || writer.deleted[0] != [2]int32{5, 9} {
		t.Fatalf("deletes = %+v, want event 9 for user 5", writer.deleted)
	}

	rec = do(t, mux, http.MethodDelete, "/api/calendar/events/404", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404: %s", rec.Code, rec.Body.String())
	}
	if message, _ := decode(t, rec)["error"].(string); message == "" {
		t.Errorf("error = %v, want a sentence", decode(t, rec)["error"])
	}
}

// The editor loads one event as the JMAP method publishes it, and an id with no
// row is 404.
func TestEventsRouteReadsOne(t *testing.T) {
	mux, handler, _ := newEvents(t)
	handler.Reader.(*fakeReader).events = []cal.Event{storedEvent(9, 3, "series@plmail.test", nil)}

	rec := do(t, mux, http.MethodGet, "/api/calendar/events/9", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status %d, body %s", rec.Code, rec.Body.String())
	}
	body := decode(t, rec)
	if body["id"] != "9" || body["title"] != "Quartalsplanung" {
		t.Errorf("body = %+v, want the event the read path publishes", body)
	}

	rec = do(t, mux, http.MethodGet, "/api/calendar/events/404", "")
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status %d, want 404", rec.Code)
	}

	rec = do(t, mux, http.MethodGet, "/api/calendar/events/not-a-number", "")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status %d, want 400", rec.Code)
	}
}

// A surface with no account resolved refuses every route: an unscoped browser
// write is a hole, not a default.
func TestEventsRouteRefusesAnUnscopedSession(t *testing.T) {
	h, _, _ := newSetHandler(t)
	surface := &Events{Handler: h, Account: func(*http.Request) (int32, bool) { return 0, false }}
	mux := http.NewServeMux()
	surface.Register(mux)

	for _, call := range []struct{ method, path string }{
		{http.MethodPost, "/api/calendar/events"},
		{http.MethodGet, "/api/calendar/events/9"},
		{http.MethodPut, "/api/calendar/events/9"},
		{http.MethodDelete, "/api/calendar/events/9"},
	} {
		rec := do(t, mux, call.method, call.path, `{}`)
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session -> %d, want 401", call.method, call.path, rec.Code)
		}
	}
}
