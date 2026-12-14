//go:build integration

package attach

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/sync"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// seeded is one user with its account, its mailbox and its app password.
type seeded struct {
	AccountID int32
	MailboxID int32
	Token     string
}

func seed(t *testing.T, s *store.Store, label string) seeded {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("%s-%d@plmail.test", label, time.Now().UnixNano())
	token := "token-" + label + "-" + strconv.FormatInt(time.Now().UnixNano(), 10)
	sum := sha256.Sum256([]byte(token))

	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Attach', 'Test', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	var accountID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}', 'imap') RETURNING id`,
		email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}

	if _, err := s.DB().Exec(ctx, `
		INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
		VALUES ('test', $1, 'attach', now(), now(), $2)`,
		hex.EncodeToString(sum[:]), userID); err != nil {
		t.Fatalf("insert app password: %v", err)
	}

	var mailboxID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', 7, true, true, now(), now(), $1) RETURNING id`,
		accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}
	return seeded{AccountID: accountID, MailboxID: mailboxID, Token: token}
}

// oneMessage is a Source that holds exactly one message.
type oneMessage struct{ raw []byte }

func (o oneMessage) HighestUID(context.Context) (uint32, error) { return 1, nil }
func (o oneMessage) Count(context.Context) (int, error)         { return 1, nil }
func (o oneMessage) UIDValidity(context.Context) (uint32, error) {
	return 7, nil
}

func (o oneMessage) UIDs(_ context.Context, _, high uint32, _ int) ([]uint32, error) {
	if high < 1 {
		return nil, nil
	}
	return []uint32{1}, nil
}

func (o oneMessage) Fetch(_ context.Context, uid uint32) (sync.Fetched, error) {
	return sync.Fetched{UID: uid, Raw: o.raw}, nil
}

// cidMessage is a real message: an HTML body that names its image by content id,
// and the image itself as a second part. This is what a mail client has to render.
func cidMessage(png []byte) []byte {
	var b bytes.Buffer
	b.WriteString("From: sender@example.test\r\n")
	b.WriteString("To: rcpt@plmail.test\r\n")
	b.WriteString("Subject: invoice with a logo\r\n")
	b.WriteString("Message-Id: <cid-attach-1@test>\r\n")
	b.WriteString("Date: Mon, 01 Jun 2026 09:00:00 +0000\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/related; boundary=BOUNDARY\r\n")
	b.WriteString("\r\n")
	b.WriteString("--BOUNDARY\r\n")
	b.WriteString("Content-Type: text/html; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("<p>your invoice <img src=\"cid:logo@test\" alt=\"logo\"></p>\r\n")
	b.WriteString("--BOUNDARY\r\n")
	b.WriteString("Content-Type: image/png; name=logo.png\r\n")
	b.WriteString("Content-Id: <logo@test>\r\n")
	b.WriteString("Content-Disposition: inline; filename=logo.png\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	b.WriteString(base64Lines(png))
	b.WriteString("--BOUNDARY--\r\n")
	return b.Bytes()
}

func base64Lines(data []byte) string {
	encoded := base64.StdEncoding.EncodeToString(data)
	var out strings.Builder
	for len(encoded) > 76 {
		out.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	out.WriteString(encoded + "\r\n")
	return out.String()
}

// The acceptance line: a cid image in a real message renders through the
// attachment route, and the bytes come from the blob directory, not the database.
func TestCIDImageRendersThroughTheAttachmentRoute(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer s.Close()
	s.Blobs = &blob.Store{Dir: t.TempDir()}

	own := seed(t, s, "owner")
	stranger := seed(t, s, "stranger")

	png := []byte("\x89PNG\r\n\x1a\nan image a mail client draws")
	im := &sync.Importer{Store: s, Source: oneMessage{raw: cidMessage(png)}, PageSize: 5}
	if err := im.Run(ctx, own.MailboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	var messageID, partID int32
	var storagePath *string
	var body string
	if err := s.DB().QueryRow(ctx, `
		SELECT m.id, COALESCE(m.body_html_safe, '')
		FROM message m WHERE m.mailbox_id = $1`, own.MailboxID).Scan(&messageID, &body); err != nil {
		t.Fatalf("read message: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		SELECT id, storage_path FROM message_part WHERE message_id = $1`, messageID).
		Scan(&partID, &storagePath); err != nil {
		t.Fatalf("read part: %v", err)
	}
	if storagePath == nil || *storagePath == "" {
		t.Fatal("storage_path is empty: the part bytes were not kept")
	}

	// The stored body is what a reader is given, so the rewrite has to be visible
	// there: an <img src="/mail/attachment/N"> the route below answers.
	want := "/mail/attachment/" + strconv.Itoa(int(partID))
	if !strings.Contains(body, want) {
		t.Fatalf("body_html_safe does not reference %s: %q", want, body)
	}
	if strings.Contains(body, "cid:") {
		t.Fatalf("body still carries a cid: reference: %q", body)
	}

	auth := func(ctx context.Context, username, token string) (int32, bool) {
		userID, ok, err := s.AuthAppPassword(ctx, username, token)
		if err != nil || !ok {
			return 0, false
		}
		var accountID int32
		if err := s.DB().QueryRow(ctx, `SELECT id FROM account WHERE usr_id = $1 LIMIT 1`, userID).
			Scan(&accountID); err != nil {
			return 0, false
		}
		return accountID, true
	}
	mux := http.NewServeMux()
	(&Server{Store: s, Blobs: s.Blobs, Auth: auth}).Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	get := func(path, token string) (int, string, []byte) {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		if token != "" {
			req.SetBasicAuth("", token)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, resp.Header.Get("Content-Type"), data
	}

	status, contentType, data := get(want, own.Token)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", want, status)
	}
	if contentType != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", contentType)
	}
	if !bytes.Equal(data, png) {
		t.Fatalf("served bytes = %q, want %q", data, png)
	}

	// The same bytes on the URL the session advertises for a JMAP client.
	downloadPath := "/jmap/download/" + strconv.Itoa(int(own.AccountID)) +
		"/p" + strconv.Itoa(int(partID)) + "/logo.png"
	status, contentType, data = get(downloadPath, own.Token)
	if status != http.StatusOK {
		t.Fatalf("GET %s = %d, want 200", downloadPath, status)
	}
	if contentType != "image/png" {
		t.Fatalf("download Content-Type = %q, want image/png", contentType)
	}
	if !bytes.Equal(data, png) {
		t.Fatalf("downloaded bytes = %q, want %q", data, png)
	}

	// A part that is not on the authenticated account is refused, and refused the
	// same way a part that does not exist is.
	if status, _, _ := get(want, stranger.Token); status != http.StatusNotFound {
		t.Fatalf("GET %s as another account = %d, want 404", want, status)
	}
	if status, _, _ := get(downloadPath, stranger.Token); status != http.StatusNotFound {
		t.Fatalf("GET %s as another account = %d, want 404", downloadPath, status)
	}
	// The path segment a client writes is not the check: naming the owner's account
	// with somebody else's credential still refuses.
	if status, _, _ := get(downloadPath, stranger.Token); status != http.StatusNotFound {
		t.Fatalf("GET with a forged account segment = %d, want 404", status)
	}
	// No credential is a 401, not a 404: the route says how to authenticate.
	if status, _, _ := get(want, ""); status != http.StatusUnauthorized {
		t.Fatalf("GET without a credential = %d, want 401", status)
	}
	// A part id that does not exist.
	if status, _, _ := get("/mail/attachment/999999", own.Token); status != http.StatusNotFound {
		t.Fatalf("GET a missing part = %d, want 404", status)
	}
}

// TestASessionCookieReadsTheBodyPathOnly is the reader's half: the browser that
// draws a message holds a session cookie, not an app password, and every cid
// image in that body names /mail/attachment/{id}. That path takes the cookie,
// scoped to the account the session owns. The download route a JMAP client uses
// does not: one route accepting a cookie is enough, and widening the other would
// hand a browser a surface it has no use for.
func TestASessionCookieReadsTheBodyPathOnly(t *testing.T) {
	dsn := testdb.DSN(t)
	ctx := context.Background()
	s, err := store.Open(ctx, dsn)
	if err != nil {
		t.Skipf("no database at %s: %v", dsn, err)
	}
	defer s.Close()
	s.Blobs = &blob.Store{Dir: t.TempDir()}

	own := seed(t, s, "session")
	png := []byte("\x89PNG\r\n\x1a\nan image a browser draws")
	im := &sync.Importer{Store: s, Source: oneMessage{raw: cidMessage(png)}, PageSize: 5}
	if err := im.Run(ctx, own.MailboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	var messageID, partID int32
	if err := s.DB().QueryRow(ctx, `SELECT id FROM message WHERE mailbox_id = $1`, own.MailboxID).
		Scan(&messageID); err != nil {
		t.Fatalf("read message: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `SELECT id FROM message_part WHERE message_id = $1`, messageID).
		Scan(&partID); err != nil {
		t.Fatalf("read part: %v", err)
	}

	const cookie = "plmail_session"
	session := func(r *http.Request) (int32, bool) {
		value, err := r.Cookie(cookie)
		if err != nil || value.Value != "signed-in" {
			return 0, false
		}
		return own.AccountID, true
	}
	mux := http.NewServeMux()
	(&Server{Store: s, Blobs: s.Blobs, Session: session}).Register(mux)
	server := httptest.NewServer(mux)
	defer server.Close()

	get := func(path string, send bool) int {
		t.Helper()
		req, err := http.NewRequest(http.MethodGet, server.URL+path, nil)
		if err != nil {
			t.Fatalf("build request: %v", err)
		}
		if send {
			req.AddCookie(&http.Cookie{Name: cookie, Value: "signed-in"})
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatalf("GET %s: %v", path, err)
		}
		defer resp.Body.Close()
		data, _ := io.ReadAll(resp.Body)
		if resp.StatusCode == http.StatusOK && !bytes.Equal(data, png) {
			t.Fatalf("GET %s served %q, want %q", path, data, png)
		}
		return resp.StatusCode
	}

	body := "/mail/attachment/" + strconv.Itoa(int(partID))
	if status := get(body, true); status != http.StatusOK {
		t.Fatalf("GET %s with the session cookie = %d, want 200", body, status)
	}
	if status := get(body, false); status != http.StatusUnauthorized {
		t.Fatalf("GET %s without a credential = %d, want 401", body, status)
	}

	download := "/jmap/download/" + strconv.Itoa(int(own.AccountID)) + "/p" +
		strconv.Itoa(int(partID)) + "/logo.png"
	if status := get(download, true); status != http.StatusUnauthorized {
		t.Fatalf("GET %s with only a session cookie = %d, want 401", download, status)
	}
}

// Main states once per package whether this run has a database, instead of every
// test in it failing with a dial error (#178).
func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
