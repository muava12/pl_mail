//go:build integration

package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"testing"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// Email/import and the blob routes are the two ways a client hands the server
// bytes. Both take an id from the client — a mailbox id, a blob id — and an id is
// a small integer, so the account that owns it has to be part of the read.
//
// These three checks fail on the code before issue #164: a foreign mailbox
// accepted, another account's upload readable by id, and a second import
// overwriting the first message in the same mailbox.

// importFixture makes a user, an account and one inbox, and removes them after.
// The account is the unit these checks are about, so every fixture is its own.
func importFixture(t *testing.T, s *store.Store) (accountID, mailboxID int32) {
	t.Helper()
	ctx := context.Background()

	email := fmt.Sprintf("import-test-%d-%s@plmail.test", time.Now().UnixNano(), t.Name())
	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Import', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		// account.usr_id is a plain foreign key, so the account goes first and the
		// schema cascades from it to mailboxes, messages, parts and locations.
		if _, err := s.DB().Exec(context.Background(), `DELETE FROM account WHERE usr_id = $1`, userID); err != nil {
			t.Errorf("cleanup: delete account of user %d: %v", userID, err)
		}
		if _, err := s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID); err != nil {
			t.Errorf("cleanup: delete user %d: %v", userID, err)
		}
	})

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', true, true, now(), now(), $1)
		RETURNING id`, accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}
	return accountID, mailboxID
}

// importHandler is the handler a request gets: it serves one credential's
// accounts, and files uploads under the account that credential proved.
func importHandler(t *testing.T, s *store.Store, blobs *blob.Store, accountID int32) *Handler {
	t.Helper()
	return &Handler{
		Store:          s,
		Blobs:          blobs,
		DefaultAccount: accountID,
		AccountList:    []jmapserver.Account{{ID: jmap.ID(strconv.Itoa(int(accountID))), Name: "import@plmail.test"}},
	}
}

// rfc822Message is a one-part message with nothing in it but a subject, which is
// all an import check needs to tell two messages apart.
func rfc822Message(subject string) []byte {
	return []byte("From: Ada Lovelace <ada@plmail.test>\r\n" +
		"To: Grace Hopper <grace@plmail.test>\r\n" +
		"Subject: " + subject + "\r\n" +
		"Date: Mon, 14 Dec 2026 10:00:00 +0000\r\n" +
		"Message-ID: <" + subject + "@plmail.test>\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Body of " + subject + ".\r\n")
}

// importRequest is what a client sends Email/import: one uploaded blob filed into
// one mailbox.
func importRequest(accountID, mailboxID int32, blobID string) json.RawMessage {
	args, err := json.Marshal(map[string]any{
		"accountId": strconv.Itoa(int(accountID)),
		"emails": map[string]any{
			"k0": map[string]any{
				"blobId":     blobID,
				"mailboxIds": map[string]bool{strconv.Itoa(int(mailboxID)): true},
			},
		},
	})
	if err != nil {
		panic(err)
	}
	return args
}

// importAnswer is the two maps an Email/import call answers with.
func importAnswer(t *testing.T, resp any) (created, notCreated map[string]any) {
	t.Helper()
	answer, ok := resp.(map[string]any)
	if !ok {
		t.Fatalf("Email/import answered %T, not an object", resp)
	}
	created, _ = answer["created"].(map[string]any)
	notCreated, _ = answer["notCreated"].(map[string]any)
	return created, notCreated
}

// subjectsIn reads the subjects stored in one mailbox, so a check can say which
// messages survived rather than only how many.
func subjectsIn(t *testing.T, s *store.Store, mailboxID int32) []string {
	t.Helper()
	rows, err := s.DB().Query(context.Background(),
		`SELECT COALESCE(subject, '') FROM message WHERE mailbox_id = $1 ORDER BY id`, mailboxID)
	if err != nil {
		t.Fatalf("read subjects of mailbox %d: %v", mailboxID, err)
	}
	defer rows.Close()
	var subjects []string
	for rows.Next() {
		var subject string
		if err := rows.Scan(&subject); err != nil {
			t.Fatalf("scan subject: %v", err)
		}
		subjects = append(subjects, subject)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read subjects of mailbox %d: %v", mailboxID, err)
	}
	return subjects
}

// TestImportRefusesAnotherAccountsMailbox is the cross-account write: account A
// names account B's mailbox and the message must not land there.
func TestImportRefusesAnotherAccountsMailbox(t *testing.T) {
	ctx := context.Background()
	s := openImportStore(t)
	blobs := &blob.Store{Dir: t.TempDir()}

	accountA, _ := importFixture(t, s)
	_, mailboxB := importFixture(t, s)

	handlerA := importHandler(t, s, blobs, accountA)
	blobID := handlerA.UploadBlob("message/rfc822", rfc822Message("intruder"))
	if blobID == "" {
		t.Fatal("upload of the message bytes failed")
	}

	resp, err := handlerA.emailImport(ctx, accountA, importRequest(accountA, mailboxB, blobID))
	if err != nil {
		t.Fatalf("Email/import answered a method error for a mailbox it does not own: %v", err)
	}
	created, notCreated := importAnswer(t, resp)
	if len(created) != 0 {
		t.Fatalf("account %d imported into another account's mailbox %d: created=%v", accountA, mailboxB, created)
	}
	refusal, ok := notCreated["k0"].(map[string]any)
	if !ok {
		t.Fatalf("Email/import neither created nor refused: %v", notCreated)
	}
	if kind, _ := refusal["type"].(string); kind != "forbidden" && kind != CodeAccountNotFound {
		t.Fatalf("refusal type is %q, want forbidden or %s", kind, CodeAccountNotFound)
	}

	if subjects := subjectsIn(t, s, mailboxB); len(subjects) != 0 {
		t.Fatalf("mailbox %d of another account holds %v after the refused import", mailboxB, subjects)
	}
}

// TestImportCannotReadAnotherAccountsBlob is the cross-account read: a blob id is
// a small integer, so a credential that guesses one must be answered as if the
// blob did not exist.
func TestImportCannotReadAnotherAccountsBlob(t *testing.T) {
	ctx := context.Background()
	s := openImportStore(t)
	blobs := &blob.Store{Dir: t.TempDir()}

	accountA, _ := importFixture(t, s)
	accountB, mailboxB := importFixture(t, s)

	handlerA := importHandler(t, s, blobs, accountA)
	handlerB := importHandler(t, s, blobs, accountB)

	blobID := handlerA.UploadBlob("message/rfc822", rfc822Message("private"))
	if blobID == "" {
		t.Fatal("upload of the message bytes failed")
	}

	if data, ok := handlerB.DownloadBlob(blobID); ok {
		t.Fatalf("account %d read blob %s of account %d (%d bytes)", accountB, blobID, accountA, len(data))
	}
	// The owner still reads its own upload: the fix must scope the lookup, not
	// close the route.
	if data, ok := handlerA.DownloadBlob(blobID); !ok || len(data) == 0 {
		t.Fatalf("account %d can no longer read its own blob %s", accountA, blobID)
	}

	resp, err := handlerB.emailImport(ctx, accountB, importRequest(accountB, mailboxB, blobID))
	if err != nil {
		t.Fatalf("Email/import answered a method error for a foreign blob: %v", err)
	}
	created, notCreated := importAnswer(t, resp)
	if len(created) != 0 {
		t.Fatalf("account %d imported another account's blob: created=%v", accountB, created)
	}
	if _, ok := notCreated["k0"]; !ok {
		t.Fatalf("Email/import neither created nor refused the foreign blob: %v", notCreated)
	}
	if subjects := subjectsIn(t, s, mailboxB); len(subjects) != 0 {
		t.Fatalf("mailbox %d holds %v after the refused import", mailboxB, subjects)
	}
}

// TestTwoImportsIntoOneMailboxKeepBothMessages is the silent data loss: a second
// import into the same mailbox must not overwrite the first message.
func TestTwoImportsIntoOneMailboxKeepBothMessages(t *testing.T) {
	ctx := context.Background()
	s := openImportStore(t)
	blobs := &blob.Store{Dir: t.TempDir()}

	accountA, mailboxA := importFixture(t, s)
	handler := importHandler(t, s, blobs, accountA)

	for _, subject := range []string{"first", "second"} {
		blobID := handler.UploadBlob("message/rfc822", rfc822Message(subject))
		if blobID == "" {
			t.Fatalf("upload of %q failed", subject)
		}
		resp, err := handler.emailImport(ctx, accountA, importRequest(accountA, mailboxA, blobID))
		if err != nil {
			t.Fatalf("import of %q answered %v", subject, err)
		}
		created, notCreated := importAnswer(t, resp)
		if len(created) != 1 {
			t.Fatalf("import of %q created %v, refused %v", subject, created, notCreated)
		}
	}

	subjects := subjectsIn(t, s, mailboxA)
	if len(subjects) != 2 {
		t.Fatalf("mailbox %d holds %d message(s) %v after two imports, want 2", mailboxA, len(subjects), subjects)
	}
	held := map[string]bool{}
	for _, subject := range subjects {
		held[subject] = true
	}
	if !held["first"] || !held["second"] {
		t.Fatalf("mailbox %d holds %v, want both imported subjects", mailboxA, subjects)
	}
}

// openImportStore opens the pool for one check and closes it last, after the
// fixture's own cleanup has run.
func openImportStore(t *testing.T) *store.Store {
	t.Helper()
	s, err := store.Open(context.Background(), testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// Main states once per package whether this run has a database, instead of every
// test in it failing with a dial error (#178).
func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
