// Package attach serves the bytes of one message part.
//
// The reference has one route for this, `/mail/attachment/{id}`
// (AttachmentController.php:145). The port needs the same bytes on two URLs,
// because a stored body already names the reference's path while a JMAP client
// only knows the blob id its session advertised:
//
//   - `GET /mail/attachment/{id}` is what a sanitised body references. A `cid:`
//     image is rewritten to this path at import time and frozen into
//     body_html_safe, so a cid image renders only if this route answers.
//   - `GET /jmap/download/{accountId}/{blobId}/{name}` is the URL the session
//     advertises. The library's own download route (go-jmapserver@v0.1.4,
//     server.go:404-420) answers every blob as application/octet-stream, and an
//     image needs its declared type, so this package registers a more specific
//     `GET` pattern over it. Go's mux prefers the more specific pattern and does
//     not report a conflict (server.go:113-115 registers the method-less one).
//
// Both routes do the same three things: authenticate the app password, resolve
// one part that belongs to the account that credential authenticates, and answer
// the bytes with the type the sender declared.
package attach

import (
	"context"
	"errors"
	"log"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/store"
)

// partPrefix marks a blob id that names a message part rather than an upload.
// The two namespaces are separate integer sequences, so an id alone would be
// ambiguous: part 3 and upload 3 are different bytes. A JMAP blob id is opaque to
// the client (RFC 8620 6.1), so the prefix is ours to choose.
const partPrefix = "p"

// Server answers the two attachment routes.
type Server struct {
	// Store resolves a part, and the account it belongs to.
	Store *store.Store

	// Blobs reads the bytes a part row points at.
	Blobs *blob.Store

	// Auth resolves an app password to the account it may act on. It is the same
	// function the JMAP config authenticates with, so a request reads a part only
	// for the account it has already proved.
	Auth func(ctx context.Context, username, token string) (accountID int32, ok bool)

	// Session resolves the browser's session cookie to the account it may read.
	//
	// Only the body route consults it, and only when no app password was sent. The
	// sanitised body the reader draws names this path: a cid image was rewritten
	// to /mail/attachment/{id} at import time, and the browser that loads it holds
	// a cookie, not a mail client's token. The reference answers the same path
	// behind ROLE_USER for that reason (InlineAttachmentController.php:27). The
	// download route above keeps its credential rule: a JMAP client has no cookie
	// to offer, and one route accepting both is enough.
	Session func(r *http.Request) (accountID int32, ok bool)
}

// Register adds both routes to mux. The caller registers them on the JMAP mux,
// after the library has registered its own download route.
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("GET /jmap/download/", s.handleDownload)
	mux.HandleFunc("GET /mail/attachment/{id}", s.handleAttachment)
}

// handleDownload answers the session's download URL:
// `/jmap/download/{accountId}/{blobId}/{name}`.
//
// The account id in the path is not the check. A URL segment is the client's to
// write, so reading it would let any authenticated caller name somebody else's
// account; the credential decides, and the query is scoped to it. The trailing
// name is ignored for the same reason: the row already holds the sender's
// filename, and a name a client supplied must never become a path or a header.
func (s *Server) handleDownload(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/jmap/download/")
	segments := strings.Split(rest, "/")
	if len(segments) < 2 || segments[1] == "" {
		http.Error(w, "bad path", http.StatusBadRequest)
		return
	}

	accountID, ok := s.authenticate(r)
	if !ok {
		unauthorized(w)
		return
	}

	blobID := segments[1]
	if raw, isPart := strings.CutPrefix(blobID, partPrefix); isPart {
		id, err := strconv.Atoi(raw)
		if err != nil {
			notFound(w)
			return
		}
		s.servePart(w, r, accountID, int32(id))
		return
	}

	// A bare number is an upload: the id UploadBlob returned and Email/import
	// consumes.
	id, err := strconv.Atoi(blobID)
	if err != nil {
		notFound(w)
		return
	}
	path, contentType, _, err := s.Store.UploadedBlobForAccount(r.Context(), int32(id), accountID)
	if err != nil {
		notFound(w)
		return
	}
	data, err := s.Blobs.Read(path)
	if err != nil {
		log.Printf("attach: upload %d is recorded but unreadable: %v", id, err)
		notFound(w)
		return
	}
	writeBytes(w, contentType, "", "attachment", data)
}

// handleAttachment answers the path a sanitised body references,
// `/mail/attachment/{id}`, with the part id the cid resolver wrote into it.
//
// The caller is either a mail client holding an app password or the browser
// drawing a body, which holds the session cookie instead. Both resolve to one
// account, and the part is read only for that account.
func (s *Server) handleAttachment(w http.ResponseWriter, r *http.Request) {
	accountID, ok := s.authenticate(r)
	if !ok && s.Session != nil {
		accountID, ok = s.Session(r)
	}
	if !ok {
		unauthorized(w)
		return
	}
	id, err := strconv.Atoi(r.PathValue("id"))
	if err != nil {
		notFound(w)
		return
	}
	s.servePart(w, r, accountID, int32(id))
}

// servePart answers the bytes of one part, scoped to the authenticated account.
//
// Everything that is not "this part, on this account, with its file present" is
// a 404: a different answer for "exists, not yours" would turn a guessed id into
// a way to probe another account.
func (s *Server) servePart(w http.ResponseWriter, r *http.Request, accountID, partID int32) {
	part, err := s.Store.PartFileForAccount(r.Context(), partID, accountID)
	if err != nil {
		if !errors.Is(err, pgx.ErrNoRows) {
			log.Printf("attach: part %d lookup failed: %v", partID, err)
		}
		notFound(w)
		return
	}
	if part.StoragePath == "" {
		// A part imported before its bytes were kept has no file to serve. The row
		// is real, so say not found rather than 500.
		notFound(w)
		return
	}
	data, err := s.Blobs.Read(part.StoragePath)
	if err != nil {
		log.Printf("attach: part %d points at %q, unreadable: %v", partID, part.StoragePath, err)
		notFound(w)
		return
	}
	writeBytes(w, part.ContentType, part.Filename, part.Disposition, data)
}

// authenticate resolves the request's credentials the way the JMAP surface does:
// a Bearer token shaped `email:token` or a bare token, Basic auth, or an
// `access_token` query parameter (go-jmapserver@v0.1.4/server.go:175-196).
func (s *Server) authenticate(r *http.Request) (int32, bool) {
	username, token := credentials(r)
	if token == "" || s.Auth == nil {
		return 0, false
	}
	return s.Auth(r.Context(), username, token)
}

func credentials(r *http.Request) (username, token string) {
	if header := r.Header.Get("Authorization"); strings.HasPrefix(header, "Bearer ") {
		value := strings.TrimPrefix(header, "Bearer ")
		if name, secret, ok := strings.Cut(value, ":"); ok {
			return name, secret
		}
		return "", value
	}
	if name, secret, ok := r.BasicAuth(); ok {
		return name, secret
	}
	value := r.URL.Query().Get("access_token")
	if name, secret, ok := strings.Cut(value, ":"); ok {
		return name, secret
	}
	return "", value
}

// writeBytes answers one file with the type the sender declared.
//
// The headers are there because mail is user content on the app's own origin: a
// browser must not sniff a part into something executable, and the sender's
// filename belongs in Content-Disposition, encoded by mime so a quote or a
// newline in it cannot end the header.
func writeBytes(w http.ResponseWriter, contentType, filename, disposition string, data []byte) {
	if contentType == "" {
		contentType = "application/octet-stream"
	}
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.Itoa(len(data)))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "private, max-age=0")
	if filename != "" {
		kind := "attachment"
		if disposition == "inline" {
			kind = "inline"
		}
		if value := mime.FormatMediaType(kind, map[string]string{"filename": filename}); value != "" {
			h.Set("Content-Disposition", value)
		}
	}
	_, _ = w.Write(data)
}

func unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="jmap"`)
	http.Error(w, "unauthorized", http.StatusUnauthorized)
}

func notFound(w http.ResponseWriter) {
	http.Error(w, "not found", http.StatusNotFound)
}
