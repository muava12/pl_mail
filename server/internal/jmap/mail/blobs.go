package mail

import (
	"context"
	"errors"
	"log"
	"strconv"
)

// The blob methods: an upload's bytes into the store, and back out to the account that
// owns them. The library's own routes carry no account, so the account is named here
// and checked on the way out (#174).

// SaveBlob stores an uploaded file under accountID and returns its id as a string,
// which is the blobId a client then uses in Email/import. A failure comes back as
// an error so the route can answer it, rather than as an empty id.
func (h *Handler) SaveBlob(ctx context.Context, accountID int32, contentType string, data []byte) (string, error) {
	if h.Blobs == nil {
		return "", errors.New("no blob store")
	}
	path, err := h.Blobs.Save(data)
	if err != nil {
		return "", err
	}
	id, err := h.Store.SaveUploadedBlob(ctx, accountID, path, contentType, len(data))
	if err != nil {
		return "", err
	}
	return strconv.Itoa(int(id)), nil
}

// UploadBlob stores an uploaded file under the account this handler files uploads
// for, and returns its id.
//
// It is the library's BlobHandler (go-jmapserver@v0.1.4 server.go:52-56), which
// carries no account, so the library's own upload route can only use
// DefaultAccount. The /jmap/upload/ route in cmd/plmail reads the account its URL
// names and calls SaveBlob instead (#174).
func (h *Handler) UploadBlob(contentType string, data []byte) string {
	id, err := h.SaveBlob(context.Background(), h.DefaultAccount, contentType, data)
	if err != nil {
		log.Printf("jmap: upload: %v", err)
		return ""
	}
	return id
}

// DownloadBlob returns the bytes behind a blob id, but only when an account this
// handler answers for owns the upload.
//
// The route carries no account of its own (go-jmapserver@v0.1.4 reads
// /jmap/download/{accountId}/{blobId}/{name} and passes only the blob id), so the
// answer is scoped to what this handler was built for: the accounts the request's
// credential proved it owns. A blob id from any other account is reported missing,
// which is the same answer an id that never existed gets.
func (h *Handler) DownloadBlob(blobID string) ([]byte, bool) {
	if h.Blobs == nil {
		return nil, false
	}
	id, err := strconv.Atoi(blobID)
	if err != nil {
		return nil, false
	}
	for _, accountID := range h.blobAccounts() {
		path, _, _, err := h.Store.UploadedBlobForAccount(context.Background(), int32(id), accountID)
		if err != nil {
			continue
		}
		data, err := h.Blobs.Read(path)
		if err != nil {
			return nil, false
		}
		return data, true
	}
	return nil, false
}

// blobAccounts is every account a download here may resolve a blob on: the ones
// this handler advertises, plus the account an upload is filed under.
func (h *Handler) blobAccounts() []int32 {
	seen := make(map[int32]bool, len(h.AccountList)+1)
	ids := make([]int32, 0, len(h.AccountList)+1)
	for _, account := range h.AccountList {
		id, err := strconv.ParseInt(string(account.ID), 10, 32)
		if err != nil || seen[int32(id)] {
			continue
		}
		seen[int32(id)] = true
		ids = append(ids, int32(id))
	}
	if h.DefaultAccount != 0 && !seen[h.DefaultAccount] {
		ids = append(ids, h.DefaultAccount)
	}
	return ids
}
