package mail

import (
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/compose"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The compose window's other three questions: what a reply or a forward opens
// with, which signature is in force, and which files hang off the draft.
//
// They are routes of the same browser surface as the drafts themselves
// (draft_http.go) and for the same reason: the browser holds a sealed session
// cookie, not an app password, so the JMAP methods above cannot answer it. Each
// one is a thin read or write over internal/compose and internal/store — the
// decisions live there, where a test can call them without a request.

// MaxAttachmentBytes is the ceiling for one uploaded file, the reference's own
// (src/Service/Mail/DraftAttachmentService.php:37). A refusal here is a sentence
// in the window rather than a request the server reads 25 MB of first.
const MaxAttachmentBytes = 25 * 1024 * 1024

// signatureLimit is what "user".signature holds: varchar(255) in the frozen
// schema. A longer sign-off is refused with a sentence, because the alternative is
// a database error for something a person typed.
const signatureLimit = 255

// composeBody is what a reply or a forward opens the window with. The signature
// travels beside the body rather than inside it: the window shows it as its own
// block, and the queue appends it once when the message is assembled. That is what
// keeps it out of the stored draft and out of a second copy after an edit.
type composeBody struct {
	MessageID string           `json:"messageId"`
	Mode      string           `json:"mode"`
	To        []draftRecipient `json:"to"`
	Cc        []draftRecipient `json:"cc"`
	Subject   string           `json:"subject"`
	Body      string           `json:"body"`
	Signature string           `json:"signature"`
}

// identityBody is the identity a client may send as, as the settings screen and
// the composer's signature block read it.
type identityBody struct {
	Name      string `json:"name"`
	Email     string `json:"email"`
	Signature string `json:"signature"`
}

// RegisterCompose puts the compose routes on the server's mux. It is separate from
// Register so the draft routes and these two can be read as what they are: one
// surface, two subjects.
func (d *Drafts) RegisterCompose(mux *http.ServeMux) {
	mux.HandleFunc("POST /api/compose/reply", d.guard(d.reply))
	mux.HandleFunc("GET /api/identity", d.guard(d.readIdentity))
	mux.HandleFunc("PUT /api/identity", d.guard(d.writeIdentity))
	mux.HandleFunc("POST /api/blob", d.guard(d.uploadBlob))
	mux.HandleFunc("GET /api/drafts/{id}/attachments", d.guard(d.listAttachments))
	mux.HandleFunc("POST /api/drafts/{id}/attachments", d.guard(d.addAttachment))
	mux.HandleFunc("DELETE /api/drafts/{id}/attachments/{partId}", d.guard(d.removeAttachment))
}

// reply seeds the window from the message being answered.
func (d *Drafts) reply(w http.ResponseWriter, r *http.Request, account int32) {
	var in struct {
		MessageID string `json:"messageId"`
		Mode      string `json:"mode"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "The message being answered could not be read.")
		return
	}

	mode, ok := compose.ParseMode(in.Mode)
	if !ok {
		writeError(w, http.StatusBadRequest, "A message is replied to, replied to all, or forwarded.")
		return
	}
	messageID, err := strconv.Atoi(strings.TrimSpace(in.MessageID))
	if err != nil || messageID <= 0 {
		writeError(w, http.StatusBadRequest, "No message to answer.")
		return
	}

	source, err := d.Mail.Store.ComposeSourceOf(r.Context(), account, int32(messageID))
	if err != nil {
		if errors.Is(err, store.ErrNoMessage) {
			writeError(w, http.StatusNotFound, "That message is gone.")
			return
		}
		writeError(w, http.StatusServiceUnavailable, "The message could not be read.")
		return
	}
	own, err := d.Mail.Store.OwnAddresses(r.Context(), account)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The message could not be read.")
		return
	}

	draft := compose.Build(mode, compose.Source{
		Subject:    source.Subject,
		From:       compose.Address{Name: source.From.Name, Email: source.From.Email},
		ReplyTo:    composeAddresses(source.ReplyTo),
		To:         composeAddresses(source.To),
		Cc:         composeAddresses(source.Cc),
		ReceivedAt: source.ReceivedAt,
		Body:       source.Body,
		Own:        own,
	})

	writeJSON(w, http.StatusOK, composeBody{
		MessageID: strconv.Itoa(int(messageID)),
		Mode:      string(mode),
		To:        recipients(toStoreAddresses(draft.To)),
		Cc:        recipients(toStoreAddresses(draft.Cc)),
		Subject:   draft.Subject,
		Body:      draft.Body,
		Signature: d.signatureOf(r, account),
	})
}

// readIdentity answers the name, address and signature in force.
func (d *Drafts) readIdentity(w http.ResponseWriter, r *http.Request, account int32) {
	identity, ok := d.identity(w, r, account)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, identity)
}

// writeIdentity saves the signature from the settings screen.
//
// The signature is the only property this route writes: the display name is set
// through Identity/set, where the reference asks for it, and a second writer to the
// same column is a second meaning for it.
func (d *Drafts) writeIdentity(w http.ResponseWriter, r *http.Request, account int32) {
	var in struct {
		Signature *string `json:"signature"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "The signature could not be read.")
		return
	}
	if in.Signature == nil {
		writeError(w, http.StatusBadRequest, "Send the signature to save.")
		return
	}

	signature := strings.TrimRight(*in.Signature, " \t\r\n")
	if len(signature) > signatureLimit {
		writeError(w, http.StatusBadRequest,
			"A signature holds at most 255 characters. Shorten it and save again.")
		return
	}
	if err := d.Mail.Store.UpdateIdentity(r.Context(), account, nil, &signature); err != nil {
		writeError(w, http.StatusServiceUnavailable, "The signature could not be saved.")
		return
	}

	identity, ok := d.identity(w, r, account)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, identity)
}

// uploadBlob stores one attached file and answers the id the draft link takes.
//
// One request per file, whatever the person then does with the draft: the file is
// uploaded once and the draft is edited with ids afterwards, which is what keeps a
// keystroke from re-uploading anything.
func (d *Drafts) uploadBlob(w http.ResponseWriter, r *http.Request, account int32) {
	if d.Blobs == nil {
		writeError(w, http.StatusServiceUnavailable, "Attachments cannot be stored right now.")
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, MaxAttachmentBytes+1<<20)
	file, header, err := r.FormFile("file")
	if err != nil {
		writeError(w, http.StatusBadRequest, "No file arrived. Pick the file again.")
		return
	}
	defer func() { _ = file.Close() }()

	data, err := io.ReadAll(io.LimitReader(file, MaxAttachmentBytes+1))
	if err != nil {
		writeError(w, http.StatusBadRequest, "The file could not be read. Try again.")
		return
	}
	if len(data) > MaxAttachmentBytes {
		writeError(w, http.StatusRequestEntityTooLarge,
			"A file can be at most 25 MB. Send this one another way.")
		return
	}

	path, err := d.Blobs.Save(data)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The file could not be stored. Try again.")
		return
	}

	contentType := declaredType(header.Filename, data)
	id, err := d.Mail.Store.SaveUploadedBlob(r.Context(), account, path, contentType, len(data))
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The file could not be stored. Try again.")
		return
	}

	writeJSON(w, http.StatusCreated, map[string]any{
		"blobId":      strconv.Itoa(int(id)),
		"name":        filepath.Base(header.Filename),
		"contentType": contentType,
		"size":        len(data),
	})
}

// listAttachments answers the strip the window draws.
func (d *Drafts) listAttachments(w http.ResponseWriter, r *http.Request, account int32) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	parts, err := d.Mail.Store.DraftAttachments(r.Context(), account, messageID)
	if err != nil {
		writeError(w, http.StatusServiceUnavailable, "The attachments could not be read.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"attachments": parts})
}

// addAttachment hangs one uploaded file off the draft.
func (d *Drafts) addAttachment(w http.ResponseWriter, r *http.Request, account int32) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}

	var in struct {
		BlobID string `json:"blobId"`
		Name   string `json:"name"`
	}
	if err := readJSON(w, r, &in); err != nil {
		writeError(w, http.StatusBadRequest, "The attachment could not be read.")
		return
	}
	uploadID, err := strconv.Atoi(strings.TrimSpace(in.BlobID))
	if err != nil || uploadID <= 0 {
		writeError(w, http.StatusBadRequest, "Upload the file first, then attach it.")
		return
	}

	part, err := d.Mail.Store.AddDraftAttachment(r.Context(), account, messageID, int32(uploadID), in.Name)
	if err != nil {
		d.writeAttachmentError(w, err)
		return
	}

	d.Mail.notify()
	writeJSON(w, http.StatusCreated, map[string]any{"attachment": part})
}

// removeAttachment takes one file off the draft.
func (d *Drafts) removeAttachment(w http.ResponseWriter, r *http.Request, account int32) {
	messageID, ok := pathID(w, r)
	if !ok {
		return
	}
	partID, err := strconv.Atoi(r.PathValue("partId"))
	if err != nil {
		writeError(w, http.StatusNotFound, "No such attachment.")
		return
	}

	if err := d.Mail.Store.RemoveDraftAttachment(r.Context(), account, messageID, int32(partID)); err != nil {
		d.writeAttachmentError(w, err)
		return
	}

	d.Mail.notify()
	writeJSON(w, http.StatusOK, map[string]any{"removed": true})
}

// writeAttachmentError turns the store's two refusals into the sentences a window
// shows: a draft that is not there, and an upload that is not this account's.
func (d *Drafts) writeAttachmentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, store.ErrNoDraft):
		writeError(w, http.StatusNotFound, "Save the draft before attaching a file.")
	case errors.Is(err, store.ErrNoMessage):
		writeError(w, http.StatusNotFound, "Upload the file again.")
	default:
		writeError(w, http.StatusServiceUnavailable, "The attachment could not be saved. Try again.")
	}
}

// identity reads the account's one identity, with the signature the composer
// shows and the settings screen saves.
func (d *Drafts) identity(w http.ResponseWriter, r *http.Request, account int32) (identityBody, bool) {
	list, err := d.Mail.Store.Identities(r.Context(), account)
	if err != nil || len(list) == 0 {
		writeError(w, http.StatusServiceUnavailable, "The account could not be read.")
		return identityBody{}, false
	}
	one := list[0]
	return identityBody{Name: one.Name, Email: one.Email, Signature: one.Signature}, true
}

// signatureOf is the sign-off in force, or the empty string when there is none.
func (d *Drafts) signatureOf(r *http.Request, account int32) string {
	list, err := d.Mail.Store.Identities(r.Context(), account)
	if err != nil || len(list) == 0 {
		return ""
	}
	return list[0].Signature
}

// declaredType is the type the part is served with: the browser's guess when it
// has one, and the extension's otherwise, because a file stored as
// application/octet-stream arrives as one nobody can open.
func declaredType(name string, data []byte) string {
	if byExtension := mime.TypeByExtension(filepath.Ext(name)); byExtension != "" {
		return byExtension
	}
	if len(data) > 0 {
		return http.DetectContentType(data)
	}
	return "application/octet-stream"
}

func composeAddresses(list []store.ComposeAddress) []compose.Address {
	out := make([]compose.Address, 0, len(list))
	for _, address := range list {
		out = append(out, compose.Address{Name: address.Name, Email: address.Email})
	}
	return out
}

func toStoreAddresses(list []compose.Address) []store.DraftAddress {
	out := make([]store.DraftAddress, 0, len(list))
	for _, address := range list {
		out = append(out, store.DraftAddress{Name: address.Name, Address: address.Email})
	}
	return out
}

// readJSON reads a bounded body, refusing malformed JSON with a sentence instead
// of a stack trace. It is readDraftInput without the draft shape.
func readJSON(w http.ResponseWriter, r *http.Request, into any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 256<<10)).Decode(into)
}
