package mail

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
)

// The browser writes a draft through the same two methods a mail client uses:
// Email/set create makes one and Email/set update edits it, and a send is
// EmailSubmission/set. This file is the thin HTTP face of that: the shell holds a
// sealed session cookie, and the JMAP surface above takes an app password, so a
// second entry point is needed rather than a second implementation.
//
// Every route answers the same JSON shapes, and every write reports the refusal
// the method gave it: a client that is told nothing believes the draft was saved.

// Drafts is the browser's draft surface.
type Drafts struct {
	// Mail answers the JMAP methods. Nil is not usable: every route writes
	// through it.
	Mail *Handler

	// Account is the account the browser session reads and writes. A single
	// user installation has one, and the session cookie carries no account.
	Account int32

	// Authorized refuses a request with no valid session. Nil refuses every
	// request: an anonymous write surface is a hole, not a default.
	Authorized func(*http.Request) bool
}

// Register puts the draft routes on the server's mux.
func (d *Drafts) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/drafts", d.guard(d.list))
	mux.HandleFunc("POST /api/drafts", d.guard(d.create))
	mux.HandleFunc("GET /api/drafts/{id}", d.guard(d.read))
	mux.HandleFunc("PUT /api/drafts/{id}", d.guard(d.update))
	mux.HandleFunc("POST /api/drafts/{id}/send", d.guard(d.send))
	mux.HandleFunc("DELETE /api/drafts/{id}/send", d.guard(d.unsend))
}

// guard refuses a request before it can read or write anything.
func (d *Drafts) guard(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Authorized == nil || !d.Authorized(r) {
			writeError(w, http.StatusUnauthorized, "Sign in to write a draft.")
			return
		}
		next(w, r)
	}
}

// draftBody is what the composer sends and reads back: the three things a person
// writes, and nothing about the row that holds them. The list carries preview
// instead of body, so drawing the folder does not read every draft's text.
type draftBody struct {
	ID      string           `json:"id"`
	Subject string           `json:"subject"`
	To      []draftRecipient `json:"to"`
	Body    string           `json:"body,omitempty"`
	Preview string           `json:"preview,omitempty"`
}

// draftRecipient is one address in the browser's shape. The composer shows the
// name when there is one, so both halves travel.
type draftRecipient struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}

// draftInput is a create or an update as the browser sends it.
type draftInput struct {
	Subject *string          `json:"subject"`
	To      []draftRecipient `json:"to"`
	Body    *string          `json:"body"`
}

func (d *Drafts) list(w http.ResponseWriter, r *http.Request) {
	mailbox, err := d.Mail.Store.EnsureDraftMailbox(r.Context(), d.Account)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The drafts folder could not be read.")
		return
	}
	rows, err := d.Mail.Store.Drafts(r.Context(), d.Account, mailbox, 100)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The drafts folder could not be read.")
		return
	}

	out := make([]draftBody, 0, len(rows))
	for _, row := range rows {
		out = append(out, draftBody{
			ID:      strconv.Itoa(int(row.ID)),
			Subject: row.Subject,
			To:      recipients(row.To),
			Preview: row.Preview,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"drafts": out})
}

func (d *Drafts) create(w http.ResponseWriter, r *http.Request) {
	in, ok := readDraftInput(w, r)
	if !ok {
		return
	}

	answer, err := d.Mail.emailSet(r.Context(), d.Account, setArgs(in, ""))
	if err != nil {
		writeMethodError(w, err)
		return
	}
	id, fail := createdID(answer)
	if fail != "" {
		writeError(w, http.StatusBadRequest, fail)
		return
	}

	d.Mail.notify()
	writeJSON(w, http.StatusCreated, map[string]any{"draft": draftBody{ID: id}})
}

func (d *Drafts) read(w http.ResponseWriter, r *http.Request) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	draft, err := d.Mail.Store.Draft(r.Context(), d.Account, messageID)
	if err != nil {
		writeError(w, http.StatusNotFound, "That draft is gone.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft": draftBody{
		ID:      strconv.Itoa(int(messageID)),
		Subject: draft.Subject,
		To:      recipients(draft.To),
		Body:    draft.Body,
	}})
}

func (d *Drafts) update(w http.ResponseWriter, r *http.Request) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}
	in, ok := readDraftInput(w, r)
	if !ok {
		return
	}

	answer, err := d.Mail.emailSet(r.Context(), d.Account, setArgs(in, strconv.Itoa(int(messageID))))
	if err != nil {
		writeMethodError(w, err)
		return
	}
	if fail := firstFailure(answer, "notUpdated"); fail != "" {
		writeError(w, http.StatusBadRequest, fail)
		return
	}

	d.Mail.notify()
	writeJSON(w, http.StatusOK, map[string]any{"draft": draftBody{ID: strconv.Itoa(int(messageID))}})
}

// send records the send request. The row is due after the undo window, so the
// browser shows that window with the server's own deadline in it.
func (d *Drafts) send(w http.ResponseWriter, r *http.Request) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	args, err := json.Marshal(map[string]any{
		"accountId": strconv.Itoa(int(d.Account)),
		"create": map[string]any{
			"send": map[string]any{"emailId": strconv.Itoa(int(messageID))},
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The send could not be recorded.")
		return
	}

	answer, err := d.Mail.submissionSet(r.Context(), d.Account, args)
	if err != nil {
		writeMethodError(w, err)
		return
	}
	if fail := firstFailure(answer, "notCreated"); fail != "" {
		writeError(w, http.StatusBadRequest, fail)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"submissionId": submissionID(messageID),
		"undoUntil":    time.Now().Add(UndoWindow).UTC().Format(time.RFC3339),
		"undoSeconds":  int(UndoWindow.Seconds()),
	})
}

// unsend is the undo. It cancels the submission on the server, so the queue
// never takes the message; a browser that only hid the banner would be a lie.
func (d *Drafts) unsend(w http.ResponseWriter, r *http.Request) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	args, err := json.Marshal(map[string]any{
		"accountId": strconv.Itoa(int(d.Account)),
		"update": map[string]any{
			submissionID(messageID): map[string]any{"undoStatus": "canceled"},
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The send could not be cancelled.")
		return
	}

	answer, err := d.Mail.submissionSet(r.Context(), d.Account, args)
	if err != nil {
		writeMethodError(w, err)
		return
	}
	if fail := firstFailure(answer, "notUpdated"); fail != "" {
		writeError(w, http.StatusConflict, fail)
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{"undoStatus": "canceled"})
}

// notify wakes the event stream after a write. A handler built without a hub
// still answers.
func (h *Handler) notify() {
	if h.Notify != nil {
		h.Notify()
	}
}

// setArgs is one Email/set call: a create when there is no id, an update when
// there is one. A nil field is left out, which is what "unchanged" means to the
// method.
func setArgs(in draftInput, id string) json.RawMessage {
	props := map[string]any{"keywords": map[string]bool{"$draft": true}}
	if in.Subject != nil {
		props["subject"] = *in.Subject
	}
	if in.To != nil {
		props["to"] = jmapRecipients(in.To)
	}
	if in.Body != nil {
		props["bodyValues"] = map[string]any{"body": map[string]any{"value": *in.Body}}
		props["textBody"] = []map[string]any{{"partId": "body", "type": "text/plain"}}
	}

	args := map[string]any{}
	if id == "" {
		args["create"] = map[string]any{"draft": props}
	} else {
		args["update"] = map[string]any{id: props}
	}

	raw, _ := json.Marshal(args)
	return raw
}

// jmapRecipients renders the browser's addresses as the JMAP EmailAddress list
// Email/set reads.
func jmapRecipients(list []draftRecipient) []map[string]any {
	out := make([]map[string]any, 0, len(list))
	for _, entry := range list {
		out = append(out, map[string]any{"name": entry.Name, "email": entry.Email})
	}
	return out
}

// recipients renders stored addresses for the browser.
func recipients(list []store.DraftAddress) []draftRecipient {
	out := make([]draftRecipient, 0, len(list))
	for _, entry := range list {
		out = append(out, draftRecipient{Name: entry.Name, Email: entry.Address})
	}
	return out
}

// createdID reads the id Email/set minted, or the refusal in words.
func createdID(answer any) (string, string) {
	body, ok := answer.(map[string]any)
	if !ok {
		return "", "The draft was not saved."
	}
	created, _ := body["created"].(map[string]any)
	for _, entry := range created {
		if object, ok := entry.(map[string]any); ok {
			if id, ok := object["id"].(string); ok {
				return id, ""
			}
		}
	}
	return "", failureText(body, "notCreated")
}

// firstFailure reads the refusal Email/set wrote for the one thing a route asked
// it to do.
func firstFailure(answer any, key string) string {
	body, ok := answer.(map[string]any)
	if !ok {
		return "The server refused the change."
	}
	return failureText(body, key)
}

func failureText(body map[string]any, key string) string {
	failed, _ := body[key].(map[string]any)
	for _, entry := range failed {
		if object, ok := entry.(map[string]any); ok {
			if description, ok := object["description"].(string); ok && description != "" {
				return description
			}
		}
	}
	return ""
}

// readDraftInput reads the composer's body, refusing malformed JSON with a
// sentence instead of a stack trace.
func readDraftInput(w http.ResponseWriter, r *http.Request) (draftInput, bool) {
	var in draftInput
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "The draft could not be read.")
		return draftInput{}, false
	}
	return in, true
}

// pathID reads the draft id from the path.
func pathID(w http.ResponseWriter, r *http.Request) (int32, bool) {
	number, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		writeError(w, http.StatusNotFound, "No such draft.")
		return 0, false
	}
	return int32(number), true
}

// writeMethodError answers a method-level refusal with the sentence the method
// carries, and anything else as one plain failure.
func writeMethodError(w http.ResponseWriter, err error) {
	description := err.Error()
	if description == "" || strings.Contains(description, "could not answer") {
		writeError(w, http.StatusServiceUnavailable, "The server could not save the draft.")
		return
	}
	writeError(w, http.StatusBadRequest, description)
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
