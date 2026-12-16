//go:build integration

package mail

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/sendqueue"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The browser's compose surface against real rows: what a reply-all addresses,
// what a quote says, which signature is in force, and what the queue hands the
// transport once files are attached.
//
// The last of those is the reason this file exists. "Uploaded once" and "one part
// per attachment" are statements about a row, a file and an assembled message
// together, and no unit test can make them.

// composeFixture makes a user, an account and an inbox, and removes them after. It
// answers the account's own address too: a reply-all is defined by what it leaves
// out, and only the fixture knows which address that is.
func composeFixture(t *testing.T) (*store.Store, int32, int32, string) {
	t.Helper()
	ctx := context.Background()

	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)

	email := fmt.Sprintf("compose-test-%d@plmail.test", time.Now().UnixNano())
	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Ada', 'Lovelace', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}

	var accountID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, $2, 'password', now(), now(), $3, true, '{}', 'imap')
		RETURNING id`, email, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}

	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = s.DB().Exec(ctx, `DELETE FROM mailbox WHERE account_id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM account WHERE id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM "user" WHERE id = $1`, userID)
	})

	var mailboxID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', 1, true, true, now(), now(), $1)
		RETURNING id`, accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}
	return s, accountID, mailboxID, email
}

// arrived inserts one message the reply will answer: a colleague's mail, sent to
// the account and copied to one other address, with a Reply-To in its header bag.
func arrived(t *testing.T, s *store.Store, accountID, mailboxID int32, own string) int32 {
	t.Helper()
	ctx := context.Background()

	to, _ := json.Marshal([]map[string]string{
		{"name": "Ada", "address": own},
		{"name": "Team", "address": "team@plmail.test"},
	})
	cc, _ := json.Marshal([]map[string]string{{"name": "Ops", "address": "ops@plmail.test"}})
	headers, _ := json.Marshal(map[string]string{"reply-to": "Answers <answers@plmail.test>"})

	var id int32
	err := s.DB().QueryRow(ctx, `
		INSERT INTO message (mailbox_id, account_id, imap_uid, subject, from_address, from_name,
		                     to_addresses, cc_addresses, headers, received_at, body_text,
		                     flags, cancelled, has_attachments, created_at, updated_at)
		VALUES ($1, $2, 1, 'Quarterly numbers', 'priya@plmail.test', 'Priya Raman',
		        $3, $4, $5, '2026-03-04 15:07:00', E'Here are the numbers.\nSecond line.',
		        '[]'::json, false, false, now(), now())
		RETURNING id`, mailboxID, accountID, to, cc, headers).Scan(&id)
	if err != nil {
		t.Fatalf("insert arrived message: %v", err)
	}
	if err := s.ThreadMessage(ctx, id); err != nil {
		t.Fatalf("thread message: %v", err)
	}
	return id
}

// composeMux is the browser surface as main builds it: the draft routes and the
// compose routes, both scoped to one account.
func composeMux(s *store.Store, accountID int32, blobs *blob.Store) *http.ServeMux {
	drafts := &Drafts{
		Mail:    &Handler{Store: s, DefaultAccount: accountID, Blobs: blobs},
		Blobs:   blobs,
		Account: func(*http.Request) (int32, bool) { return accountID, true },
	}

	mux := http.NewServeMux()
	drafts.Register(mux)
	drafts.RegisterCompose(mux)
	return mux
}

func request(t *testing.T, mux *http.ServeMux, method, path string, body any) (int, map[string]any) {
	t.Helper()

	var payload []byte
	switch typed := body.(type) {
	case nil:
	case string:
		payload = []byte(typed)
	default:
		var err error
		payload, err = json.Marshal(body)
		if err != nil {
			t.Fatalf("marshal request: %v", err)
		}
	}

	request := httptest.NewRequest(method, path, bytes.NewReader(payload))
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)

	answer := map[string]any{}
	_ = json.Unmarshal(recorder.Body.Bytes(), &answer)
	return recorder.Code, answer
}

// A reply-all reaches the sender, copies the original's To and Cc minus the
// account's own addresses, and quotes the original's sender, date and text.
func TestReplyAllBuildsRecipientsAndQuote(t *testing.T) {
	s, accountID, mailboxID, own := composeFixture(t)
	original := arrived(t, s, accountID, mailboxID, own)
	mux := composeMux(s, accountID, &blob.Store{Dir: t.TempDir()})

	status, answer := request(t, mux, http.MethodPost, "/api/compose/reply",
		map[string]any{"messageId": strconv.Itoa(int(original)), "mode": "reply-all"})
	if status != http.StatusOK {
		t.Fatalf("status %d: %v", status, answer)
	}

	if got := addressesOf(t, answer["to"]); got != "answers@plmail.test" {
		t.Errorf("To = %s, want the Reply-To the sender named", got)
	}
	if got := addressesOf(t, answer["cc"]); got != "team@plmail.test, ops@plmail.test" {
		t.Errorf("Cc = %s, want everyone but the account's own address", got)
	}
	if answer["subject"] != "Re: Quarterly numbers" {
		t.Errorf("subject = %v", answer["subject"])
	}

	body, _ := answer["body"].(string)
	for _, want := range []string{
		"On Wed, Mar 4, 2026 at 3:07 pm, Priya Raman <priya@plmail.test> wrote:",
		"> Here are the numbers.",
		"> Second line.",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("quote is missing %q:\n%s", want, body)
		}
	}
}

// The signature shown by the window is the one the settings screen saved, and the
// queue appends it exactly once — including after the draft was edited again.
func TestSignatureIsSavedOnceAndAppendedOnce(t *testing.T) {
	s, accountID, mailboxID, own := composeFixture(t)
	original := arrived(t, s, accountID, mailboxID, own)
	blobs := &blob.Store{Dir: t.TempDir()}
	mux := composeMux(s, accountID, blobs)

	signature := "Ada Lovelace\nada@plmail.test"
	status, answer := request(t, mux, http.MethodPut, "/api/identity", map[string]any{"signature": signature})
	if status != http.StatusOK {
		t.Fatalf("save signature: status %d: %v", status, answer)
	}
	if answer["signature"] != signature {
		t.Fatalf("saved signature = %v", answer["signature"])
	}

	_, reply := request(t, mux, http.MethodPost, "/api/compose/reply",
		map[string]any{"messageId": strconv.Itoa(int(original)), "mode": "reply"})
	if reply["signature"] != signature {
		t.Fatalf("the window showed signature %v", reply["signature"])
	}

	draftID := createDraft(t, mux, map[string]any{
		"subject": reply["subject"],
		"to":      reply["to"],
		"cc":      reply["cc"],
		"body":    "Answered above.\n" + reply["body"].(string),
	})
	// An edit that touches the body again must not add a second sign-off: the
	// signature lives on the user row and is appended at assembly, not stored.
	status, answer = request(t, mux, http.MethodPut, "/api/drafts/"+draftID, map[string]any{
		"body": "Answered again.\n" + reply["body"].(string),
	})
	if status != http.StatusOK {
		t.Fatalf("edit draft: status %d: %v", status, answer)
	}

	sent := normalise(send(t, s, accountID, draftID, blobs, "Answered again."))
	if got := strings.Count(sent, signature); got != 1 {
		t.Fatalf("the sent message carries %d signatures:\n%s", got, sent)
	}
	if got := strings.Count(sent, "-- \n"); got != 1 {
		t.Fatalf("the sent message carries %d signature separators:\n%s", got, sent)
	}
}

// A file is uploaded once, listed, and removable — and the message that leaves
// afterwards carries it as its own part.
func TestAttachmentIsUploadedOnceListedRemovedAndSent(t *testing.T) {
	s, accountID, _, _ := composeFixture(t)
	blobs := &blob.Store{Dir: t.TempDir()}
	mux := composeMux(s, accountID, blobs)

	draftID := createDraft(t, mux, map[string]any{"subject": "with a file", "to": []map[string]string{
		{"name": "", "email": "priya@plmail.test"},
	}})

	first := upload(t, mux, "numbers.csv", []byte("quarter,total\nQ1,10\n"))
	keep := upload(t, mux, "logo.png", []byte{0x89, 0x50, 0x4e, 0x47})

	for _, file := range []map[string]string{first, keep} {
		status, answer := request(t, mux, http.MethodPost, "/api/drafts/"+draftID+"/attachments", file)
		if status != http.StatusCreated {
			t.Fatalf("attach %v: status %d: %v", file["name"], status, answer)
		}
	}

	_, listing := request(t, mux, http.MethodGet, "/api/drafts/"+draftID+"/attachments", nil)
	attachments, _ := listing["attachments"].([]any)
	if len(attachments) != 2 {
		t.Fatalf("%d attachments listed, want 2: %v", len(attachments), listing)
	}

	// The file the window removes is the one that never leaves.
	removed := attachments[0].(map[string]any)
	status, answer := request(t, mux, http.MethodDelete,
		"/api/drafts/"+draftID+"/attachments/"+strconv.Itoa(int(removed["partId"].(float64))), nil)
	if status != http.StatusOK {
		t.Fatalf("remove attachment: status %d: %v", status, answer)
	}
	_, listing = request(t, mux, http.MethodGet, "/api/drafts/"+draftID+"/attachments", nil)
	attachments, _ = listing["attachments"].([]any)
	if len(attachments) != 1 {
		t.Fatalf("%d attachments after removal, want 1", len(attachments))
	}

	sent := send(t, s, accountID, draftID, blobs, "with a file")
	if !strings.Contains(sent, "Subject: with a file") {
		t.Errorf("the sent message lost its subject:\n%s", sent)
	}
	_, fileParts := partsOf(t, sent)
	if len(fileParts) != 1 {
		t.Fatalf("%d file parts, want the one that was kept", len(fileParts))
	}
	if fileParts[0].filename != "logo.png" {
		t.Errorf("kept file = %q, want logo.png", fileParts[0].filename)
	}

}

// createDraft saves a draft through the browser's own route and answers its id.
func createDraft(t *testing.T, mux *http.ServeMux, fields map[string]any) string {
	t.Helper()
	status, answer := request(t, mux, http.MethodPost, "/api/drafts", fields)
	if status != http.StatusCreated {
		t.Fatalf("create draft: status %d: %v", status, answer)
	}
	draft, _ := answer["draft"].(map[string]any)
	id, _ := draft["id"].(string)
	if id == "" {
		t.Fatalf("create draft answered no id: %v", answer)
	}
	return id
}

// upload posts one file to the blob route and answers what the attach call needs.
func upload(t *testing.T, mux *http.ServeMux, name string, data []byte) map[string]string {
	t.Helper()

	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	part, err := writer.CreateFormFile("file", name)
	if err != nil {
		t.Fatalf("form file: %v", err)
	}
	if _, err := part.Write(data); err != nil {
		t.Fatalf("write file: %v", err)
	}
	if err := writer.Close(); err != nil {
		t.Fatalf("close form: %v", err)
	}

	request := httptest.NewRequest(http.MethodPost, "/api/blob", &body)
	request.Header.Set("Content-Type", writer.FormDataContentType())
	recorder := httptest.NewRecorder()
	mux.ServeHTTP(recorder, request)
	if recorder.Code != http.StatusCreated {
		t.Fatalf("upload %s: status %d: %s", name, recorder.Code, recorder.Body.String())
	}

	answer := map[string]any{}
	_ = json.Unmarshal(recorder.Body.Bytes(), &answer)
	blobID, _ := answer["blobId"].(string)
	if blobID == "" {
		t.Fatalf("upload %s answered no blobId: %s", name, recorder.Body.String())
	}
	return map[string]string{"blobId": blobID, "name": name}
}

// send marks the draft submitted and runs one queue pass, answering the message
// the transport was handed that carries marker.
func send(t *testing.T, s *store.Store, accountID int32, rawID string, blobs *blob.Store, marker string) string {
	t.Helper()
	ctx := context.Background()

	id, err := strconv.Atoi(rawID)
	if err != nil {
		t.Fatalf("draft id %q: %v", rawID, err)
	}
	if err := s.MarkSubmission(ctx, accountID, int32(id), 0); err != nil {
		t.Fatalf("mark submission: %v", err)
	}
	// The account this fixture made has no SMTP server, and the worker skips a row
	// without one. Sending needs a host it will not reach: the fake sender answers
	// before any connection is opened.
	if _, err := s.DB().Exec(ctx, `
		UPDATE account SET smtp_host = 'smtp.plmail.test', smtp_port = 587,
		                   smtp_username = username, smtp_encryption = 'starttls'
		 WHERE id = $1`, accountID); err != nil {
		t.Fatalf("set smtp: %v", err)
	}

	sent := &captureSender{}
	worker := &sendqueue.Worker{Store: s, Sender: sent, Blobs: blobs, Limit: 100}
	if _, err := worker.RunOnce(ctx); err != nil {
		t.Fatalf("run queue: %v", err)
	}

	// The queue drains the whole database, not this fixture's row, so the message
	// is picked out by text only this draft holds.
	for _, message := range sent.all() {
		if strings.Contains(message, marker) {
			return message
		}
	}
	t.Fatalf("no sent message carried %q; the queue sent %d", marker, len(sent.all()))
	return ""
}

// captureSender records what the queue handed over, and to which server: a
// second account is proven by the host its message went through, not only by the
// bytes (#218).
type captureSender struct {
	mu       sync.Mutex
	messages []string
	hosts    map[string]string
}

func (c *captureSender) Send(_ context.Context, cfg smtp.Config, raw []byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.messages = append(c.messages, string(raw))
	if c.hosts == nil {
		c.hosts = map[string]string{}
	}
	c.hosts[string(raw)] = cfg.Host
	return nil
}

func (c *captureSender) all() []string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]string{}, c.messages...)
}

// hostOf is the server one captured message was handed to.
func (c *captureSender) hostOf(message string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.hosts[message]
}

// partsOf splits the sent message into its text part and its file parts.
func partsOf(t *testing.T, raw string) (string, []part) {
	t.Helper()

	split := strings.Index(raw, "\r\n\r\n")
	if split < 0 {
		t.Fatalf("sent message has no header block:\n%s", raw)
	}
	header, body := raw[:split], raw[split+4:]

	contentType := ""
	for _, line := range strings.Split(header, "\r\n") {
		if strings.HasPrefix(line, "Content-Type: ") {
			contentType = strings.TrimPrefix(line, "Content-Type: ")
		}
	}
	mediaType, parameters, err := mime.ParseMediaType(contentType)
	if err != nil {
		t.Fatalf("Content-Type %q: %v", contentType, err)
	}
	if mediaType != "multipart/mixed" {
		return body, nil
	}

	reader := multipart.NewReader(strings.NewReader(body), parameters["boundary"])
	text := ""
	files := []part{}
	for {
		next, err := reader.NextPart()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(next)
		name := next.Header.Get("Content-Disposition")
		disposition, dispositionParameters, _ := mime.ParseMediaType(name)
		if disposition == "attachment" {
			files = append(files, part{filename: dispositionParameters["filename"], body: string(data)})
			continue
		}
		text = string(data)
	}
	return text, files
}

type part struct {
	filename string
	body     string
}

// addressesOf renders one recipient list of the answer as "a@x, b@y".
func addressesOf(t *testing.T, value any) string {
	t.Helper()
	entries, _ := value.([]any)
	out := make([]string, 0, len(entries))
	for _, entry := range entries {
		address, _ := entry.(map[string]any)
		email, _ := address["email"].(string)
		out = append(out, email)
	}
	return strings.Join(out, ", ")
}

// normalise puts the sent bytes into the line endings a comparison reads: the
// message carries CRLF, and the signature the settings screen saved does not.
func normalise(raw string) string {
	return strings.ReplaceAll(raw, "\r\n", "\n")
}

// TwoAccounts is a person with a second mail account of their own: the row the
// composer offers as a second From identity, and the mailbox a draft is filed in
// when that identity is chosen (#218).
//
// It is created here rather than borrowed from a real host: these credentials do
// not exist on the owner's second mailbox, and the point of the test is the
// wiring, not a server.
func twoAccounts(t *testing.T, s *store.Store, first int32) (int32, string) {
	t.Helper()
	ctx := context.Background()

	var userID int32
	if err := s.DB().QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, first).Scan(&userID); err != nil {
		t.Fatalf("user of account %d: %v", first, err)
	}
	email := fmt.Sprintf("second-%d@plmail.test", time.Now().UnixNano())

	var id int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id,
		                     is_primary, graph_delta_links, incoming_protocol, smtp_host,
		                     smtp_port, smtp_username, smtp_encryption)
		VALUES ($1, $2, 'password', now(), now(), $3, false, '{}', 'imap',
		        'smtp.second.test', 587, $1, 'starttls')
		RETURNING id`, email, email, userID).Scan(&id); err != nil {
		t.Fatalf("insert second account: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = s.DB().Exec(ctx, `DELETE FROM mailbox WHERE account_id = $1`, id)
		_, _ = s.DB().Exec(ctx, `DELETE FROM message WHERE account_id = $1`, id)
		_, _ = s.DB().Exec(ctx, `DELETE FROM account WHERE id = $1`, id)
	})
	return id, email
}

// TestTwoAccountsOfferTwoIdentitiesAndSendFromTheChosenOne is the ticket's second
// acceptance criterion: the composer offers one identity per account, and a
// message written on the second one leaves from that account's address over that
// account's SMTP server.
func TestTwoAccountsOfferTwoIdentitiesAndSendFromTheChosenOne(t *testing.T) {
	s, first, _, firstEmail := composeFixture(t)
	second, secondEmail := twoAccounts(t, s, first)
	blobs := &blob.Store{Dir: t.TempDir()}

	// The resolver main builds: the account the request names when this person
	// owns it, the first one otherwise.
	owned := map[string]int32{"": first, strconv.Itoa(int(first)): first, strconv.Itoa(int(second)): second}
	drafts := &Drafts{
		Mail:  &Handler{Store: s, DefaultAccount: first, Blobs: blobs},
		Blobs: blobs,
		Account: func(r *http.Request) (int32, bool) {
			id, ok := owned[r.URL.Query().Get("account")]
			return id, ok
		},
	}
	mux := http.NewServeMux()
	drafts.Register(mux)
	drafts.RegisterCompose(mux)

	// One identity per account: the address is the account's, and it is the one
	// the window draws in its From.
	for _, step := range []struct {
		query string
		want  string
	}{
		{"", firstEmail},
		{"?account=" + strconv.Itoa(int(second)), secondEmail},
	} {
		status, answer := request(t, mux, http.MethodGet, "/api/identity"+step.query, nil)
		if status != http.StatusOK {
			t.Fatalf("identity%s: status %d: %v", step.query, status, answer)
		}
		if answer["email"] != step.want {
			t.Errorf("identity%s = %v, want %s", step.query, answer["email"], step.want)
		}
	}

	// A draft written from the second identity is filed in the second account,
	// which is what makes the queue put that account's From on the wire.
	id := createDraftWith(t, mux, "/api/drafts?account="+strconv.Itoa(int(second)), map[string]any{
		"subject": "from the second mailbox",
		"to":      []map[string]string{{"name": "Zoe", "email": "zoe@plmail.test"}},
		"body":    "hello from the second mailbox",
	})
	var filedIn int32
	if err := s.DB().QueryRow(context.Background(),
		`SELECT account_id FROM message WHERE id = $1`, id).Scan(&filedIn); err != nil {
		t.Fatalf("read the draft's account: %v", err)
	}
	if filedIn != second {
		t.Fatalf("draft filed in account %d, want the chosen %d", filedIn, second)
	}

	// The same draft is not readable through the first account.
	if status, _ := request(t, mux, http.MethodGet, "/api/drafts/"+strconv.Itoa(int(id)), nil); status == http.StatusOK {
		t.Fatalf("the second account's draft answered on the first account")
	}

	// The send is recorded against the second account, and the queue assembles the
	// message with that account's From and hands it to that account's SMTP server.
	status, answer := request(t, mux, http.MethodPost,
		"/api/drafts/"+strconv.Itoa(int(id))+"/send?account="+strconv.Itoa(int(second)), nil)
	if status != http.StatusOK {
		t.Fatalf("send: status %d: %v", status, answer)
	}

	sent := sendFromAccount(t, s, second, strconv.Itoa(int(id)), blobs, "hello from the second mailbox")
	if !strings.Contains(sent.message, "From: "+secondEmail) {
		t.Errorf("the message did not leave from the chosen account:\n%s", sent.message)
	}
	if sent.host != "smtp.second.test" {
		t.Errorf("sent through %q, want the chosen account's own SMTP host", sent.host)
	}
}

// createDraftWith saves a draft on the account the path names and answers its id.
func createDraftWith(t *testing.T, mux *http.ServeMux, path string, fields map[string]any) int32 {
	t.Helper()
	status, answer := request(t, mux, http.MethodPost, path, fields)
	if status != http.StatusCreated {
		t.Fatalf("create draft on %s: status %d: %v", path, status, answer)
	}
	draft, _ := answer["draft"].(map[string]any)
	raw, _ := draft["id"].(string)
	id, err := strconv.Atoi(raw)
	if err != nil {
		t.Fatalf("draft id %q: %v", raw, err)
	}
	return int32(id)
}

// sentMessage is what the queue handed the transport: the assembled message and
// the server it was handed to.
type sentMessage struct {
	message string
	host    string
}

// sendFromAccount makes the draft due at once, runs the queue, and answers the one
// message carrying marker. It is the `send` helper with the account named, so a
// test reads which server carried it.
func sendFromAccount(t *testing.T, s *store.Store, accountID int32, rawID string, blobs *blob.Store, marker string) sentMessage {
	t.Helper()
	ctx := context.Background()

	id, err := strconv.Atoi(rawID)
	if err != nil {
		t.Fatalf("draft id %q: %v", rawID, err)
	}
	if err := s.MarkSubmission(ctx, accountID, int32(id), 0); err != nil {
		t.Fatalf("mark submission: %v", err)
	}

	sent := &captureSender{}
	worker := &sendqueue.Worker{Store: s, Sender: sent, Blobs: blobs, Limit: 100}
	if _, err := worker.RunOnce(ctx); err != nil {
		t.Fatalf("run queue: %v", err)
	}

	for _, message := range sent.all() {
		if strings.Contains(message, marker) {
			return sentMessage{message: message, host: sent.hostOf(message)}
		}
	}
	t.Fatalf("no sent message carried %q; the queue sent %d", marker, len(sent.all()))
	return sentMessage{}
}
