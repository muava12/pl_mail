package mail

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/blob"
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

	// Account resolves the account this session reads and writes, from the
	// request the cookie arrived on. Nil refuses every request: an unscoped
	// browser surface is a hole, not a default.
	Account func(*http.Request) (int32, bool)

	// Blobs stores an attached file's bytes. Nil refuses the upload route with a
	// sentence rather than writing a row that points at nothing.
	Blobs *blob.Store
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

// guard refuses a request before it can read or write anything, and hands the
// route the account the session owns.
func (d *Drafts) guard(next func(http.ResponseWriter, *http.Request, int32)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if d.Account == nil {
			writeError(w, http.StatusUnauthorized, "Sign in to write a draft.")
			return
		}
		account, ok := d.Account(r)
		if !ok || account == 0 {
			writeError(w, http.StatusUnauthorized, "Sign in to write a draft.")
			return
		}
		next(w, r, account)
	}
}

// draftBody is what the composer sends and reads back: the things a person
// writes, and nothing about the row that holds them. The list carries preview
// instead of body, so drawing the folder does not read every draft's text.
type draftBody struct {
	ID      string           `json:"id"`
	Subject string           `json:"subject"`
	To      []draftRecipient `json:"to"`
	Cc      []draftRecipient `json:"cc"`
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
	Cc      []draftRecipient `json:"cc"`
	Body    *string          `json:"body"`
	// MessageID is the message a reply answers, as POST /api/compose/reply
	// named it: the seed the window opened with, not the draft row. Only a
	// create reads it, because a draft's parent is decided once, when the
	// window opens (#97).
	MessageID string `json:"messageId"`
}

func (d *Drafts) list(w http.ResponseWriter, r *http.Request, account int32) {
	mailbox, err := d.Mail.Store.EnsureDraftMailbox(r.Context(), account)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The drafts folder could not be read.")
		return
	}
	rows, err := d.Mail.Store.Drafts(r.Context(), account, mailbox, 100)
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

func (d *Drafts) create(w http.ResponseWriter, r *http.Request, account int32) {
	in, ok := readDraftInput(w, r)
	if !ok {
		return
	}

	// The message a reply answers is read before the row exists: a reply whose
	// parent cannot be read must not first become a draft that threads nowhere.
	inReplyTo, references, ok := d.threading(w, r, account, in.MessageID)
	if !ok {
		return
	}

	answer, err := d.Mail.emailSet(r.Context(), account, setArgs(in, ""))
	if err != nil {
		writeMethodError(w, err)
		return
	}
	id, fail := createdID(answer)
	if fail != "" {
		writeError(w, http.StatusBadRequest, fail)
		return
	}

	if len(inReplyTo) > 0 {
		number, convErr := strconv.Atoi(id)
		if convErr != nil {
			writeError(w, http.StatusInternalServerError, "The draft was saved, but its thread could not be stored.")
			return
		}
		if err := d.Mail.Store.SetDraftThreading(r.Context(), account, int32(number), inReplyTo, references); err != nil {
			writeError(w, http.StatusServiceUnavailable, "The draft was saved, but the message it answers could not be stored.")
			return
		}
	}

	d.Mail.notify()
	writeJSON(w, http.StatusCreated, map[string]any{"draft": draftBody{ID: id}})
}

// threading reads the chain a reply continues, from the seed id the composer
// carried into the create. No seed is a message written from scratch or a
// forward: both answer nothing, and in_reply_to and thread_references stay null.
//
// A message with no Message-ID of its own continues nothing either, so the chain
// is empty and the draft threads by subject, exactly as the reference does.
func (d *Drafts) threading(w http.ResponseWriter, r *http.Request, account int32, seed string) ([]string, []string, bool) {
	seed = strings.TrimSpace(seed)
	if seed == "" {
		return nil, nil, true
	}

	number, err := strconv.Atoi(seed)
	if err != nil || number <= 0 {
		writeError(w, http.StatusBadRequest, "No message to answer.")
		return nil, nil, false
	}

	inReplyTo, references, err := d.Mail.Store.ReplyChainOf(r.Context(), account, int32(number))
	if err != nil {
		if errors.Is(err, store.ErrNoMessage) {
			writeError(w, http.StatusNotFound, "That message is gone.")
			return nil, nil, false
		}
		writeError(w, http.StatusServiceUnavailable, "The message being answered could not be read.")
		return nil, nil, false
	}
	return inReplyTo, references, true
}

func (d *Drafts) read(w http.ResponseWriter, r *http.Request, account int32) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	draft, err := d.Mail.Store.Draft(r.Context(), account, messageID)
	if err != nil {
		writeError(w, http.StatusNotFound, "That draft is gone.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft": draftBody{
		ID:      strconv.Itoa(int(messageID)),
		Subject: draft.Subject,
		To:      recipients(draft.To),
		Cc:      recipients(draft.Cc),
		Body:    draft.Body,
	}})
}

func (d *Drafts) update(w http.ResponseWriter, r *http.Request, account int32) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}
	in, ok := readDraftInput(w, r)
	if !ok {
		return
	}

	answer, err := d.Mail.emailSet(r.Context(), account, setArgs(in, strconv.Itoa(int(messageID))))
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
func (d *Drafts) send(w http.ResponseWriter, r *http.Request, account int32) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	args, err := json.Marshal(map[string]any{
		"accountId": strconv.Itoa(int(account)),
		"create": map[string]any{
			"send": map[string]any{"emailId": strconv.Itoa(int(messageID))},
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The send could not be recorded.")
		return
	}

	answer, err := d.Mail.submissionSet(r.Context(), account, args)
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
func (d *Drafts) unsend(w http.ResponseWriter, r *http.Request, account int32) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	args, err := json.Marshal(map[string]any{
		"accountId": strconv.Itoa(int(account)),
		"update": map[string]any{
			submissionID(messageID): map[string]any{"undoStatus": "canceled"},
		},
	})
	if err != nil {
		writeError(w, http.StatusInternalServerError, "The send could not be cancelled.")
		return
	}

	answer, err := d.Mail.submissionSet(r.Context(), account, args)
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
	if in.Cc != nil {
		props["cc"] = jmapRecipients(in.Cc)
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
// carries. Anything else is one plain failure: an error that reached here with
// no sentence of its own is the store's, and its text names the host it dialled
// (issue #169).
func writeMethodError(w http.ResponseWriter, err error) {
	var methodErr *MethodError
	if errors.As(err, &methodErr) && methodErr.Type != CodeServerFail {
		writeError(w, http.StatusBadRequest, methodErr.Description)
		return
	}
	log.Printf("jmap: draft: %v", err)
	writeError(w, http.StatusServiceUnavailable, "The server could not save the draft.")
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}
