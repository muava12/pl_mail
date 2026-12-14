//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The upload route against real rows: the blob is filed under the account its URL
// names, and an account the caller does not own is a 404 rather than somebody
// else's row (#174).

// addSecondAccount gives the user a second mail account: the one an upload can be
// filed under only when the route reads its URL.
func addSecondAccount(t *testing.T, st *store.Store, u scopeUser) int32 {
	t.Helper()
	var id int32
	if err := st.DB().QueryRow(context.Background(), `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, false, '{}', 'imap')
		RETURNING id`, u.email+"-second", u.userID).Scan(&id); err != nil {
		t.Fatalf("insert second account: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = st.DB().Exec(ctx, `DELETE FROM mailbox WHERE account_id = $1`, id)
		_, _ = st.DB().Exec(ctx, `DELETE FROM account WHERE id = $1`, id)
	})
	return id
}

// dropUploads removes the blob rows a test created. It is registered after the
// account cleanups, so it runs before them: uploaded_blob.account_id has no
// cascade.
func dropUploads(t *testing.T, st *store.Store, accountIDs ...int32) {
	t.Helper()
	t.Cleanup(func() {
		ctx := context.Background()
		for _, id := range accountIDs {
			_, _ = st.DB().Exec(ctx, `DELETE FROM uploaded_blob WHERE account_id = $1`, id)
		}
	})
}

// uploadMessage posts one message body to the upload route as the user, naming the
// account in the URL, and returns the status and the raw answer.
func uploadMessage(t *testing.T, srv *httptest.Server, u scopeUser, accountID int32, contentType, body string) (int, []byte) {
	t.Helper()
	url := fmt.Sprintf("%s/jmap/upload/%d/", srv.URL, accountID)
	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader([]byte(body)))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Authorization", "Basic "+base64.StdEncoding.EncodeToString([]byte(u.email+":"+u.secret)))

	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}
	defer res.Body.Close()
	answer, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatalf("read answer: %v", err)
	}
	return res.StatusCode, answer
}

// uploadAnswer is what the route answers for a stored upload.
type uploadAnswer struct {
	AccountID string `json:"accountId"`
	BlobID    string `json:"blobId"`
	Type      string `json:"type"`
	Size      int    `json:"size"`
}

// The account the URL names is the account the blob is filed under, even when the
// caller owns more than one: on origin/main every upload lands on the first.
func TestUploadIsFiledUnderTheAccountTheURLNames(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))
	t.Setenv("PLMAIL_BLOB_DIR", t.TempDir())

	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t174-upload", true)
	second := addSecondAccount(t, st, alice)
	dropUploads(t, st, alice.accountID, second)

	srv := newScopeServer(t)
	status, raw := uploadMessage(t, srv, alice, second, "message/rfc822", "From: a@plmail.test\r\nSubject: hi\r\n\r\nbody\r\n")
	if status != http.StatusOK {
		t.Fatalf("upload into the second account -> %d: %s", status, raw)
	}
	var answer uploadAnswer
	if err := json.Unmarshal(raw, &answer); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}

	blobID, err := strconv.Atoi(answer.BlobID)
	if err != nil {
		t.Fatalf("blobId %q is not an id: %v", answer.BlobID, err)
	}
	var filedUnder int32
	if err := st.DB().QueryRow(context.Background(),
		`SELECT account_id FROM uploaded_blob WHERE id = $1`, blobID).Scan(&filedUnder); err != nil {
		t.Fatalf("read the upload: %v", err)
	}
	if filedUnder != second {
		t.Fatalf("the upload is filed under account %d, want the account the URL named (%d)", filedUnder, second)
	}
	if answer.AccountID != strconv.Itoa(int(second)) {
		t.Fatalf("answer names account %q, want %d", answer.AccountID, second)
	}
}

// An upload that names another person's account is refused with the type the
// reference uses, and stores nothing.
func TestUploadNamingAForeignAccountIsRefused(t *testing.T) {
	t.Setenv("DATABASE_URL", testdb.DSN(t))
	t.Setenv("PLMAIL_BLOB_DIR", t.TempDir())

	st := openScopeStore(t)
	defer st.Close()

	alice := newScopeUser(t, st, "t174-foreign", true)
	bob := newScopeUser(t, st, "t174-bob", true)
	dropUploads(t, st, alice.accountID, bob.accountID)

	srv := newScopeServer(t)
	before := uploadedBlobs(t, st)

	status, raw := uploadMessage(t, srv, alice, bob.accountID, "message/rfc822", "From: a@plmail.test\r\n\r\nbody\r\n")
	if status != http.StatusNotFound {
		t.Fatalf("upload into another user's account -> %d, want 404: %s", status, raw)
	}
	var problem struct {
		Type   string `json:"type"`
		Detail string `json:"detail"`
	}
	if err := json.Unmarshal(raw, &problem); err != nil {
		t.Fatalf("decode: %v (%s)", err, raw)
	}
	if want := "urn:ietf:params:jmap:error:accountNotFound"; problem.Type != want {
		t.Fatalf("problem type = %q, want %q", problem.Type, want)
	}
	if after := uploadedBlobs(t, st); after != before {
		t.Fatalf("%d uploads were stored by a refused request, want %d", after-before, 0)
	}
}

// uploadedBlobs counts every stored upload, which is what a refused request must
// not add to.
func uploadedBlobs(t *testing.T, st *store.Store) int {
	t.Helper()
	var n int
	if err := st.DB().QueryRow(context.Background(), `SELECT count(*) FROM uploaded_blob`).Scan(&n); err != nil {
		t.Fatalf("count uploads: %v", err)
	}
	return n
}
