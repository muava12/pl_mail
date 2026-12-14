package mail

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"strconv"
)

// The browser's folder surface: the tree with its counters, the three folder
// writes, and filing a message into a folder.
//
// Same reason as the draft routes (draft_http.go:14-22): the shell holds a sealed
// session cookie and the JMAP surface takes an app password, so this is a second
// entry point, never a second implementation. Every route calls the JMAP method
// the mail clients use — Mailbox/get, Mailbox/set, Email/set — and reports the
// refusal that method gave it.

// Folders is the browser's folder surface.
type Folders struct {
	// Mail answers the JMAP methods. Nil is not usable: every route goes
	// through it.
	Mail *Handler

	// Account resolves the account this session reads and writes, from the
	// request the cookie arrived on. Nil refuses every request: an unscoped
	// browser surface is a hole, not a default.
	Account func(*http.Request) (int32, bool)
}

// folderEntry is one folder as the tree draws it: the counters the mailbox row
// already stores, and the id of the folder that holds it.
type folderEntry struct {
	ID       string `json:"id"`
	Name     string `json:"name"`
	ParentID string `json:"parentId,omitempty"`
	Role     string `json:"role,omitempty"`
	Total    int    `json:"total"`
	Unread   int    `json:"unread"`
}

// Register puts the folder routes on the server's mux.
func (f *Folders) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/mail/folders", f.guard(f.list))
	mux.HandleFunc("POST /api/mail/folders", f.guard(f.create))
	mux.HandleFunc("PUT /api/mail/folders/{id}", f.guard(f.rename))
	mux.HandleFunc("DELETE /api/mail/folders/{id}", f.guard(f.destroy))
	mux.HandleFunc("POST /api/mail/move", f.guard(f.move))
}

// guard refuses a request before it can read or write anything, and hands the
// route the account the session owns.
func (f *Folders) guard(next func(http.ResponseWriter, *http.Request, int32)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if f.Account == nil {
			writeError(w, http.StatusUnauthorized, "Sign in to change a folder.")
			return
		}
		account, ok := f.Account(r)
		if !ok || account == 0 {
			writeError(w, http.StatusUnauthorized, "Sign in to change a folder.")
			return
		}
		next(w, r, account)
	}
}

// writeFolderMethodError answers a method-level refusal with the sentence the
// method carries. Anything else is one plain failure, for the reason
// writeMethodError gives (draft_http.go:423).
func writeFolderMethodError(w http.ResponseWriter, err error) {
	var methodErr *MethodError
	if errors.As(err, &methodErr) && methodErr.Type != CodeServerFail {
		writeError(w, http.StatusBadRequest, methodErr.Description)
		return
	}
	log.Printf("jmap: folder: %v", err)
	writeError(w, http.StatusServiceUnavailable, "The server could not change the folder.")
}

// list reads Mailbox/get for the account the session owns. It calls the method
// with that account rather than through Handle, because the route proved the
// account itself and the handler behind these routes carries no account list to
// resolve one against (draft_http.go:14-22 does the same for a draft).
func (f *Folders) list(w http.ResponseWriter, r *http.Request, account int32) {
	result, err := f.Mail.mailboxGet(r.Context(), account)
	if err != nil {
		writeFolderMethodError(w, err)
		return
	}
	entries, ok := foldersOf(result)
	if !ok {
		writeError(w, http.StatusServiceUnavailable, "The folders could not be read.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"folders": entries})
}

// foldersOf reads Mailbox/get's list into the entries the tree draws. parentId
// is already resolved there, from the paths (mailbox_set.go:196-215).
func foldersOf(result any) ([]folderEntry, bool) {
	body, ok := result.(map[string]any)
	if !ok {
		return nil, false
	}
	list, ok := body["list"].([]map[string]any)
	if !ok {
		return nil, false
	}

	entries := make([]folderEntry, 0, len(list))
	for _, row := range list {
		entry := folderEntry{}
		entry.ID, _ = row["id"].(string)
		entry.Name, _ = row["name"].(string)
		entry.ParentID, _ = row["parentId"].(string)
		entry.Role, _ = row["role"].(string)
		if total, ok := row["totalEmails"].(int); ok {
			entry.Total = total
		}
		if unread, ok := row["unreadEmails"].(int); ok {
			entry.Unread = unread
		}
		entries = append(entries, entry)
	}
	return entries, true
}

func (f *Folders) create(w http.ResponseWriter, r *http.Request, account int32) {
	var in struct {
		Name     string `json:"name"`
		ParentID string `json:"parentId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "The folder could not be read.")
		return
	}

	create := map[string]any{"name": in.Name}
	if in.ParentID != "" {
		create["parentId"] = in.ParentID
	}
	answer, err := f.Mail.mailboxSet(r.Context(), account, mustJSON(map[string]any{
		"create": map[string]any{"new": create},
	}))
	if err != nil {
		writeFolderMethodError(w, err)
		return
	}

	id, failure := createdID(answer)
	if failure != "" {
		writeError(w, http.StatusBadRequest, failure)
		return
	}
	f.Mail.notify()
	writeJSON(w, http.StatusCreated, map[string]any{"folder": folderEntry{
		ID:       id,
		Name:     in.Name,
		ParentID: in.ParentID,
	}})
}

func (f *Folders) rename(w http.ResponseWriter, r *http.Request, account int32) {
	id, ok := folderPathID(w, r)
	if !ok {
		return
	}
	var in struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "The folder could not be read.")
		return
	}

	answer, err := f.Mail.mailboxSet(r.Context(), account, mustJSON(map[string]any{
		"update": map[string]any{strconv.Itoa(int(id)): map[string]any{"name": in.Name}},
	}))
	if err != nil {
		writeFolderMethodError(w, err)
		return
	}
	if failure := folderFailure(answer, "notUpdated", "The folder was not renamed."); failure != "" {
		writeError(w, http.StatusBadRequest, failure)
		return
	}

	f.Mail.notify()
	writeJSON(w, http.StatusOK, map[string]any{"folder": folderEntry{ID: strconv.Itoa(int(id)), Name: in.Name}})
}

// destroy removes a folder. `?empty=1` is the person's confirmation that the
// messages in it may go: without it a folder that still holds any is refused
// with the method's own mailboxHasEmail (mailbox_set.go:19-21).
func (f *Folders) destroy(w http.ResponseWriter, r *http.Request, account int32) {
	id, ok := folderPathID(w, r)
	if !ok {
		return
	}
	empty := r.URL.Query().Get("empty") == "1"

	answer, err := f.Mail.mailboxSet(r.Context(), account, mustJSON(map[string]any{
		"destroy":               []string{strconv.Itoa(int(id))},
		"onDestroyRemoveEmails": empty,
	}))
	if err != nil {
		writeFolderMethodError(w, err)
		return
	}
	if failure := folderFailure(answer, "notDestroyed", "The folder was not destroyed."); failure != "" {
		writeError(w, http.StatusConflict, failure)
		return
	}

	f.Mail.notify()
	writeJSON(w, http.StatusOK, map[string]any{"destroyed": strconv.Itoa(int(id))})
}

// move files one message into one folder, which may be any folder of the
// account including a nested one. It is Email/set with a mailboxIds patch, the
// same write a mail client makes.
func (f *Folders) move(w http.ResponseWriter, r *http.Request, account int32) {
	var in struct {
		EmailID   string `json:"emailId"`
		MailboxID string `json:"mailboxId"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&in); err != nil {
		writeError(w, http.StatusBadRequest, "The move could not be read.")
		return
	}
	if in.EmailID == "" || in.MailboxID == "" {
		writeError(w, http.StatusBadRequest, "emailId and mailboxId are required.")
		return
	}

	answer, err := f.Mail.emailSet(r.Context(), account, mustJSON(map[string]any{
		"update": map[string]any{in.EmailID: map[string]any{
			"mailboxIds": map[string]bool{in.MailboxID: true},
		}},
	}))
	if err != nil {
		writeFolderMethodError(w, err)
		return
	}
	if failure := folderFailure(answer, "notUpdated", "The folder was not renamed."); failure != "" {
		writeError(w, http.StatusBadRequest, failure)
		return
	}

	f.Mail.notify()
	writeJSON(w, http.StatusOK, map[string]any{"emailId": in.EmailID, "mailboxId": in.MailboxID})
}

// folderFailure is the sentence a refused write answers with. A SetError carries
// a description for every type but notFound, and notFound has to be a failure
// too: a route that answered 200 for it would tell the browser a write landed
// when the object was never there (draft_http.go:312-325 reads a description
// alone, which is why this one exists).
func folderFailure(answer any, key, fallback string) string {
	body, ok := answer.(map[string]any)
	if !ok {
		return fallback
	}
	failed, _ := body[key].(map[string]any)
	for _, entry := range failed {
		object, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		if description, ok := object["description"].(string); ok && description != "" {
			return description
		}
		if kind, ok := object["type"].(string); ok && kind != "" {
			return "The server refused it (" + kind + ")."
		}
	}
	return ""
}

// folderPathID reads the folder id from the path.
func folderPathID(w http.ResponseWriter, r *http.Request) (int32, bool) {
	number, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || number <= 0 {
		writeError(w, http.StatusNotFound, "No such folder.")
		return 0, false
	}
	return int32(number), true
}

// mustJSON marshals an argument object the routes build themselves. The values
// are strings and bools, so the only failure is a programming error, and an
// empty object answers it with the method's own invalidArguments.
func mustJSON(body map[string]any) json.RawMessage {
	data, err := json.Marshal(body)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return data
}
