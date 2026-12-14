package calendar

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"
)

// The browser's calendar write surface: read one event, create one, change one,
// delete one.
//
// Same reason as the mail package's folder routes (folders_http.go): the shell
// holds a sealed session cookie and the JMAP surface takes an app password, so this
// is a second entry point, never a second implementation. Every route calls
// CalendarEvent/get or CalendarEvent/set — the methods a phone calls — and answers
// the refusal that method gave it, with the property names a form can point at.

// Events is the browser's calendar surface.
type Events struct {
	// Handler answers the JMAP methods. Nil is not usable: every route goes through
	// it.
	Handler *Handler

	// Account resolves the account this session reads and writes, from the request
	// the cookie arrived on. Nil refuses every request: an unscoped browser surface
	// is a hole, not a default.
	Account func(*http.Request) (int32, bool)
}

// Register puts the calendar routes on the server's mux. The month view's own
// "GET /api/calendar/events" is registered by cmd/plmail, which owns the month
// payload; this adds the write routes and the one-event read beside it.
func (e *Events) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/calendar/events", e.guard(e.create))
	mux.HandleFunc("GET /api/calendar/events/{id}", e.guard(e.read))
	mux.HandleFunc("PUT /api/calendar/events/{id}", e.guard(e.update))
	mux.HandleFunc("DELETE /api/calendar/events/{id}", e.guard(e.destroy))
}

// guard refuses a request before it can read or write anything, and hands the
// route the account the session owns.
//
// The handler is copied per request rather than shared: the account list is what a
// JMAP call is checked against, and one Handler whose list a route rewrote would
// answer a second request for the first person's account.
func (e *Events) guard(next func(http.ResponseWriter, *http.Request, *Handler, int32)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if e.Account == nil || e.Handler == nil {
			writeError(w, http.StatusUnauthorized, "Sign in to change a calendar.")
			return
		}
		account, ok := e.Account(r)
		if !ok || account == 0 {
			writeError(w, http.StatusUnauthorized, "Sign in to change a calendar.")
			return
		}
		handler := *e.Handler
		handler.AccountList = SingleAccount(account)
		next(w, r, &handler, account)
	}
}

// SingleAccount is the one account a browser route proved, in the shape the JMAP
// methods check a call against.
func SingleAccount(accountID int32) []jmapserver.Account {
	return []jmapserver.Account{{ID: jmap.ID(strconv.Itoa(int(accountID)))}}
}

// read answers the event as the editor loads it: the JSCalendar object the JMAP
// method publishes, so the form shows what a phone would show.
func (e *Events) read(w http.ResponseWriter, r *http.Request, h *Handler, account int32) {
	id := r.PathValue("id")
	if _, err := strconv.Atoi(id); err != nil {
		writeError(w, http.StatusBadRequest, "That is not an event id.")
		return
	}

	result, err := h.HandleContext(r.Context(), "CalendarEvent/get",
		json.RawMessage(`{"accountId":"`+strconv.Itoa(int(account))+`","ids":["`+id+`"]}`))
	if err != nil {
		writeMethodRefusal(w, err, "The event could not be read.")
		return
	}
	body, _ := result.(map[string]any)
	list, _ := body["list"].([]map[string]any)
	if len(list) == 0 {
		writeError(w, http.StatusNotFound, "No such event.")
		return
	}
	writeJSON(w, http.StatusOK, list[0])
}

// create answers CalendarEvent/set with one create, and hands back the id the
// server minted.
func (e *Events) create(w http.ResponseWriter, r *http.Request, h *Handler, account int32) {
	properties, ok := readEventBody(w, r)
	if !ok {
		return
	}
	e.write(w, r, h, account, map[string]any{"c1": properties}, "c1", http.StatusCreated)
}

// update answers CalendarEvent/set with one patch.
func (e *Events) update(w http.ResponseWriter, r *http.Request, h *Handler, account int32) {
	id := r.PathValue("id")
	if _, err := strconv.Atoi(id); err != nil {
		writeError(w, http.StatusBadRequest, "That is not an event id.")
		return
	}
	properties, ok := readEventBody(w, r)
	if !ok {
		return
	}
	// The id a patch is keyed by IS the event id in JMAP, not a creation id.
	e.write(w, r, h, account, map[string]any{id: properties}, id, http.StatusOK)
}

// destroy answers CalendarEvent/set with one destroy.
func (e *Events) destroy(w http.ResponseWriter, r *http.Request, h *Handler, account int32) {
	id := r.PathValue("id")
	if _, err := strconv.Atoi(id); err != nil {
		writeError(w, http.StatusBadRequest, "That is not an event id.")
		return
	}

	args, err := json.Marshal(map[string]any{
		"accountId": strconv.Itoa(int(account)),
		"destroy":   []string{id},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The event could not be deleted.")
		return
	}

	result, err := h.HandleContext(r.Context(), "CalendarEvent/set", args)
	if err != nil {
		writeMethodRefusal(w, err, "The event could not be deleted.")
		return
	}
	body, _ := result.(map[string]any)
	if refusal := refusalIn(body, "notDestroyed", id); refusal != nil {
		writeRefusal(w, refusal)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"destroyed": id})
}

// write runs one write and answers what the method said: the id it minted, or the
// refusal with the properties a form points at.
func (e *Events) write(w http.ResponseWriter, r *http.Request, h *Handler, account int32, entries map[string]any, key string, status int) {
	args := map[string]any{"accountId": strconv.Itoa(int(account))}
	switch {
	case r.Method == http.MethodPut:
		args["update"] = entries
	default:
		args["create"] = entries
	}
	encoded, err := json.Marshal(args)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The event could not be saved.")
		return
	}

	result, err := h.HandleContext(r.Context(), "CalendarEvent/set", encoded)
	if err != nil {
		writeMethodRefusal(w, err, "The event could not be saved.")
		return
	}
	body, _ := result.(map[string]any)
	if refusal := refusalIn(body, "notCreated", key); refusal != nil {
		writeRefusal(w, refusal)
		return
	}
	if refusal := refusalIn(body, "notUpdated", key); refusal != nil {
		writeRefusal(w, refusal)
		return
	}

	if r.Method == http.MethodPut {
		writeJSON(w, http.StatusOK, map[string]any{"id": key})
		return
	}
	created, _ := body["created"].(map[string]any)
	entry, _ := created[key].(map[string]any)
	writeJSON(w, status, map[string]any{
		"id":   entry["id"],
		"uid":  entry["uid"],
		"note": "The event was saved.",
	})
}

// readEventBody reads one JSCalendar object the editor built. The size limit is
// the whole body: a calendar event is a few hundred bytes, and a body that is not
// an object is a client error rather than a server one.
func readEventBody(w http.ResponseWriter, r *http.Request) (map[string]any, bool) {
	var properties map[string]any
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(&properties); err != nil {
		writeError(w, http.StatusBadRequest, "The event could not be read.")
		return nil, false
	}
	return properties, true
}

// refusalIn reads one id's SetError out of a method answer.
func refusalIn(body map[string]any, group, id string) map[string]any {
	refusals, ok := body[group].(map[string]any)
	if !ok {
		return nil
	}
	refusal, _ := refusals[id].(map[string]any)
	return refusal
}

// writeRefusal answers a SetError in the shape the form reads: the sentence, the
// type, and the properties to point at.
func writeRefusal(w http.ResponseWriter, refusal map[string]any) {
	description, _ := refusal["description"].(string)
	properties, _ := refusal["properties"]
	payload := map[string]any{"error": description}
	if properties != nil {
		payload["properties"] = properties
	}
	if kind, ok := refusal["type"].(string); ok {
		payload["type"] = kind
	}

	status := http.StatusBadRequest
	if refusal["type"] == "notFound" {
		status = http.StatusNotFound
	}
	writeJSON(w, status, payload)
}

// writeMethodRefusal answers a method-level refusal with the sentence the method
// carries. Anything else is one plain failure: an untyped error's text can name the
// host it dialled or the driver's SQL, and neither is the browser's business.
func writeMethodRefusal(w http.ResponseWriter, err error, fallback string) {
	var methodErr *MethodError
	if errors.As(err, &methodErr) && methodErr.Type != CodeServerFail {
		writeError(w, http.StatusBadRequest, methodErr.Description)
		return
	}
	var refusal *setRefusal
	if errors.As(err, &refusal) && refusal.Type != CodeServerFail {
		writeRefusal(w, refusal.setError())
		return
	}
	log.Printf("jmap: calendar route: %v", err)
	writeError(w, http.StatusServiceUnavailable, fallback)
}

// writeJSON answers one JSON body.
func writeJSON(w http.ResponseWriter, status int, body map[string]any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(body); err != nil {
		log.Printf("jmap: calendar route: encode: %v", err)
	}
}

// writeError answers one failure the way every browser route in this server does.
func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]any{"error": message})
}
