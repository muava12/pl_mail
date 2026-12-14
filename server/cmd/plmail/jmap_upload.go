package main

import (
	"io"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// This file is the /jmap/upload/{accountId}/ route: raw bytes in, a blobId out
// (RFC 8620 §6.1).
//
// The library serves that route itself and hands the bytes to BlobHandler, whose
// methods carry no account (go-jmapserver@v0.1.4 server.go:52-56), so an upload
// was always filed under the handler's DefaultAccount however the URL named the
// account — a client uploading into its second account stored the blob on its
// first, where a later Email/import scoped to the named account could not see it
// (#174). The route names the account, so this route reads it.

// maxUploadSize is what the session document advertises (maxSizeUpload), so a
// client is never refused a body it was told it could send.
const maxUploadSize = 50_000_000

// uploadAccountOf reads the account an upload URL names: the /{accountId}/ path
// segment, which has to be an account the request's credential owns. A stranger's
// id and an id that never existed are alike unknown, so neither can be used to
// probe.
func uploadAccountOf(path string, accounts []auth.Account) (int32, bool) {
	segment, _, _ := strings.Cut(strings.TrimPrefix(path, "/jmap/upload/"), "/")
	for _, account := range accounts {
		if strconv.Itoa(int(account.ID)) == segment {
			return account.ID, true
		}
	}
	return 0, false
}

// serveUpload stores one upload under the account its URL names and answers the
// blob's id, type and size.
func (j *jmapSurface) serveUpload(w http.ResponseWriter, r *http.Request, accounts []auth.Account) {
	accountID, ok := uploadAccountOf(r.URL.Path, accounts)
	if !ok {
		// The reference answers a 404 problem with this type
		// (JmapUploadController:53), and so does this route: an id the caller does
		// not own is not a permission error, it is an account that is not there.
		writeProblem(w, http.StatusNotFound, "urn:ietf:params:jmap:error:accountNotFound", "No such account.")
		return
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, maxUploadSize+1))
	if err != nil {
		writeProblem(w, http.StatusBadRequest, "urn:ietf:params:jmap:error:notJSON", "The upload body could not be read.")
		return
	}
	if len(data) == 0 {
		writeProblem(w, http.StatusBadRequest, "urn:ietf:params:jmap:error:invalidArguments", "The request body is empty.")
		return
	}
	if len(data) > maxUploadSize {
		writeProblem(w, http.StatusRequestEntityTooLarge, "urn:ietf:params:jmap:error:tooLarge",
			"Uploads are limited to "+strconv.Itoa(maxUploadSize)+" bytes.")
		return
	}

	contentType := r.Header.Get("Content-Type")
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	blobID, err := j.mail.handler(accounts).SaveBlob(r.Context(), accountID, contentType, data)
	if err != nil {
		log.Printf("jmap: upload on account %d: %v", accountID, err)
		writeProblem(w, http.StatusInternalServerError, "urn:ietf:params:jmap:error:serverFail", "The upload could not be stored.")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"accountId": strconv.Itoa(int(accountID)),
		"blobId":    blobID,
		"type":      contentType,
		"size":      len(data),
	})
}
