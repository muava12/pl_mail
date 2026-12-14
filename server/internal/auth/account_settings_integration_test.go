//go:build integration

package auth

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/store"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/smtp"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The accounts screen seals both passwords with APP_ENCRYPTION_KEY, which this
// package reads once per process. Setting it here keeps that path real: the write
// stores an enc:v1 box and the check has to open it back.
//
// The marker is what the keyless test in session_test.go reads: enc caches the key
// on its first call, so a process that always has one cannot observe the keyless
// path. Without the integration tag this file is compiled out and that test runs.
func TestMain(m *testing.M) {
	if os.Getenv("APP_ENCRYPTION_KEY") == "" {
		// base64 of 32 bytes; not a secret, and this process only.
		_ = os.Setenv("APP_ENCRYPTION_KEY", "cGxtYWlsLXRlc3Qta2V5LWZvci0zMi1ieXRlcy1vayE=")
		_ = os.Setenv(keyInjectedMarker, "1")
	}
	os.Exit(testdb.Main(m))
}

// accountsUser makes one person on the isolated pool and answers the service and
// their id. Every account test starts from a person of its own, so a count of
// accounts is a fact about that person and not about the shared database.
func accountsUser(t *testing.T) (*Service, *pgxpool.Pool, int32) {
	t.Helper()
	ctx := context.Background()
	pool := isolatedPool(t)

	var userID int32
	err := pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Accounts', 'Test', now(), now())
		RETURNING id`, fmt.Sprintf("accounts-%d@plmail.test", time.Now().UnixNano())).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	return NewService(store.New(pool)), pool, userID
}

// accountInput is one filled-in form: an IMAP server and an SMTP server, each with
// a username and a password.
func accountInput(label, email, secret string) AccountInput {
	return AccountInput{
		Label: label, Email: email,
		IMAPHost: "imap." + email, IMAPPort: 993, IMAPUser: email, IMAPPass: secret,
		SMTPHost: "smtp." + email, SMTPPort: 587, SMTPUser: "", SMTPPass: "",
	}
}

// The screen's four jobs, in the order a person does them: add a second account,
// edit the first, remove one, and be refused when the removal would leave no
// account at all.
func TestIntegrationAccountSettingsCRUD(t *testing.T) {
	ctx := context.Background()
	svc, pool, userID := accountsUser(t)

	const firstSecret = "first-mail-password"
	first, err := svc.CreateAccount(ctx, userID, accountInput("Work", "first@example.test", firstSecret))
	if err != nil {
		t.Fatalf("create the first account: %v", err)
	}
	if !first.IsPrimary {
		t.Fatal("the first account is not primary: the rest of the app reads one")
	}
	if !first.IMAP.HasPassword || !first.SMTP.HasPassword {
		t.Fatalf("created account = %+v, want both passwords masked as stored", first)
	}
	// The transports the form asks for are what the row holds, so the importer and
	// the queue dial what the screen showed. A form that names none is the port's
	// own default: implicit TLS for 993, STARTTLS for a submission port.
	if first.IMAP.Encryption != EncryptionSSL || first.SMTP.Encryption != EncryptionStartTLS {
		t.Fatalf("created account = %q/%q, want ssl/starttls from the ports",
			first.IMAP.Encryption, first.SMTP.Encryption)
	}

	chosen := accountInput("Second", "chosen@example.test", "chosen-password")
	chosen.IMAPEncryption, chosen.SMTPEncryption = EncryptionStartTLS, EncryptionNone
	chosenAccount, err := svc.CreateAccount(ctx, userID, chosen)
	if err != nil {
		t.Fatalf("create an account with a transport of its own: %v", err)
	}
	if chosenAccount.IMAP.Encryption != EncryptionStartTLS || chosenAccount.SMTP.Encryption != EncryptionNone {
		t.Fatalf("stored transports = %q/%q, want the ones the form asked for",
			chosenAccount.IMAP.Encryption, chosenAccount.SMTP.Encryption)
	}
	if err := svc.DeleteAccount(ctx, userID, chosenAccount.ID); err != nil {
		t.Fatalf("remove the account the test added: %v", err)
	}

	second, err := svc.CreateAccount(ctx, userID, accountInput("Second", "second@example.test", "second-password"))
	if err != nil {
		t.Fatalf("create the second account: %v", err)
	}
	if second.IsPrimary {
		t.Fatal("the second account became primary")
	}
	if id := second.ID; id == first.ID {
		t.Fatal("the second account reused the first id")
	}

	// The list is primary first, which is the order the screen draws.
	list, err := svc.Accounts(ctx, userID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 2 || list[0].ID != first.ID || list[1].ID != second.ID {
		t.Fatalf("list = %+v, want the primary account first", list)
	}

	// The stored incoming secret is an enc:v1 box, never the words that were typed,
	// and the outgoing one fell back to it: a provider that wants no separate
	// submission password is the common case.
	var storedIMAP, storedSMTP string
	if err := pool.QueryRow(ctx, `SELECT password, smtp_password FROM account WHERE id = $1`, first.ID).
		Scan(&storedIMAP, &storedSMTP); err != nil {
		t.Fatalf("read the stored secrets: %v", err)
	}
	for name, sealed := range map[string]string{"incoming": storedIMAP, "outgoing": storedSMTP} {
		if !enc.HasPrefix(sealed) {
			t.Fatalf("%s password = %q, want an %s box", name, sealed, enc.Prefix)
		}
		if strings.Contains(sealed, firstSecret) {
			t.Fatalf("%s password holds the plaintext", name)
		}
		opened, err := enc.Open(sealed)
		if err != nil || opened != firstSecret {
			t.Fatalf("%s password opens to %q (%v), want what was typed", name, opened, err)
		}
	}

	// The edit: a new host, the password field left empty. The sealed value must
	// still be the one the first save wrote.
	edit := accountInput("Work mail", "first@example.test", "")
	edit.IMAPHost = "mail.first.example.test"
	edited, err := svc.UpdateAccount(ctx, userID, first.ID, edit)
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if edited.IMAP.Host != "mail.first.example.test" || edited.Label != "Work mail" {
		t.Fatalf("updated account = %+v, want the new host and label", edited)
	}
	if !edited.IMAP.HasPassword {
		t.Fatal("an empty password field dropped the stored password")
	}
	var after string
	if err := pool.QueryRow(ctx, `SELECT password FROM account WHERE id = $1`, first.ID).Scan(&after); err != nil {
		t.Fatalf("re-read the password: %v", err)
	}
	if after != storedIMAP {
		t.Fatal("an empty password field rewrote the sealed password")
	}

	// A removal the person confirmed.
	if err := svc.DeleteAccount(ctx, userID, second.ID); err != nil {
		t.Fatalf("remove the second account: %v", err)
	}
	if list, err = svc.Accounts(ctx, userID); err != nil || len(list) != 1 {
		t.Fatalf("accounts after the removal = %+v (%v), want one", list, err)
	}

	// The last account is refused: a person with none has no mailbox and no
	// address to send from.
	if err := svc.DeleteAccount(ctx, userID, first.ID); !errors.Is(err, ErrLastAccount) {
		t.Fatalf("removing the last account = %v, want ErrLastAccount", err)
	}
	if _, err := svc.Account(ctx, userID, 999999); !errors.Is(err, ErrNoSuchAccount) {
		t.Fatalf("reading an unknown account = %v, want ErrNoSuchAccount", err)
	}
}

// A primary account that is removed promotes the oldest remaining one, so the
// routes that read "the primary account" keep answering a row.
func TestIntegrationRemovingThePrimaryPromotesAnother(t *testing.T) {
	ctx := context.Background()
	svc, _, userID := accountsUser(t)

	first, err := svc.CreateAccount(ctx, userID, accountInput("One", "one@example.test", "one-password"))
	if err != nil {
		t.Fatalf("create the first account: %v", err)
	}
	second, err := svc.CreateAccount(ctx, userID, accountInput("Two", "two@example.test", "two-password"))
	if err != nil {
		t.Fatalf("create the second account: %v", err)
	}

	if err := svc.DeleteAccount(ctx, userID, first.ID); err != nil {
		t.Fatalf("remove the primary account: %v", err)
	}
	list, err := svc.Accounts(ctx, userID)
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(list) != 1 || list[0].ID != second.ID || !list[0].IsPrimary {
		t.Fatalf("accounts = %+v, want the remaining one promoted", list)
	}
}

// Test connection on an edit: the masked fields are empty, so the check borrows
// the sealed passwords and dials with the ones a save would use. Both servers are
// answered by recorded probes, so no mail server is needed and the arguments are
// the assertion.
func TestIntegrationCheckUsesTheStoredCredentials(t *testing.T) {
	ctx := context.Background()
	svc, pool, userID := accountsUser(t)

	const secret = "stored-mail-password"
	created, err := svc.CreateAccount(ctx, userID, accountInput("Work", "owner@example.test", secret))
	if err != nil {
		t.Fatalf("create: %v", err)
	}

	var (
		imapAddr, imapUser, imapPass string
		smtpCfg                      smtp.Config
	)
	svc.imapCheck = func(_ context.Context, addr, user, password string, _ imap.Encryption) error {
		imapAddr, imapUser, imapPass = addr, user, password
		return nil
	}
	svc.smtpCheck = func(_ context.Context, cfg smtp.Config) error {
		smtpCfg = cfg
		return nil
	}

	// The form as the screen sends it for an edit: the host is shown, both masked
	// password fields are empty.
	result, err := svc.CheckAccount(ctx, userID, created.ID, AccountInput{
		Label: "Work", Email: "owner@example.test",
		IMAPHost: "imap.owner@example.test", IMAPPort: 993, IMAPUser: "owner@example.test", IMAPPass: "",
		SMTPHost: "smtp.owner@example.test", SMTPPort: 587, SMTPUser: "", SMTPPass: "",
	})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if !result.IMAP.OK || !result.SMTP.OK {
		t.Fatalf("result = %+v, want both logins to have answered", result)
	}
	if imapAddr != "imap.owner@example.test:993" || imapUser != "owner@example.test" {
		t.Fatalf("imap dialled %s as %s, want the typed host, port and username", imapAddr, imapUser)
	}
	if imapPass != secret {
		t.Fatalf("imap password = %q, want the sealed one opened", imapPass)
	}
	// An empty outgoing username means the incoming one: the same fallback the
	// queue makes, so the check proves the credential a send will use.
	if smtpCfg.Username != "owner@example.test" || smtpCfg.Password != secret {
		t.Fatalf("smtp = %+v, want the incoming username and the opened password", smtpCfg)
	}
	if smtpCfg.Encryption != "starttls" {
		t.Fatalf("smtp encryption = %q, want starttls on 587", smtpCfg.Encryption)
	}

	// A check saves nothing: the person is still editing, and a refused login must
	// not leave a half-good account behind.
	if list, err := svc.Accounts(ctx, userID); err != nil || len(list) != 1 {
		t.Fatalf("accounts after a check = %+v (%v), want the one that was there", list, err)
	}
	if list, err := svc.Accounts(ctx, userID); err == nil && list[0].Label != "Work" {
		t.Fatalf("the check rewrote the account: %+v", list[0])
	}
	_ = pool
}

// The two outcomes are separate on purpose: a refused password on the incoming
// server must not hide a closed port on the outgoing one.
func TestIntegrationCheckReportsBothServers(t *testing.T) {
	ctx := context.Background()
	svc, _, userID := accountsUser(t)

	created, err := svc.CreateAccount(ctx, userID, accountInput("Work", "owner@example.test", "secret"))
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	svc.imapCheck = func(context.Context, string, string, string, imap.Encryption) error {
		return errors.New("login owner@example.test: imap: NO [AUTHENTICATIONFAILED] invalid credentials")
	}
	svc.smtpCheck = func(context.Context, smtp.Config) error {
		return errors.New("dial tcp 127.0.0.1:1: connect: connection refused")
	}

	result, err := svc.CheckAccount(ctx, userID, created.ID, AccountInput{
		Email: "owner@example.test", IMAPHost: "imap.owner@example.test", IMAPUser: "owner@example.test",
		SMTPHost: "127.0.0.1", SMTPPort: 1, SMTPUser: "owner@example.test",
	})
	if err != nil {
		t.Fatalf("check: %v", err)
	}
	if result.IMAP.OK || !strings.Contains(result.IMAP.Error, "AUTHENTICATIONFAILED") {
		t.Fatalf("imap = %+v, want the server's own refusal", result.IMAP)
	}
	if result.SMTP.OK || !strings.Contains(result.SMTP.Error, "connection refused") {
		t.Fatalf("smtp = %+v, want the transport's own refusal", result.SMTP)
	}
}

// A form that cannot work is refused before any server is dialled, with a sentence
// a person reads.
func TestIntegrationAccountInputIsCheckedBeforeAnyWrite(t *testing.T) {
	ctx := context.Background()
	svc, _, userID := accountsUser(t)

	for _, tc := range []struct {
		name string
		in   AccountInput
		want string
	}{
		{"no email", AccountInput{IMAPHost: "h", IMAPUser: "u", SMTPHost: "h"}, "email address"},
		{"no incoming host", AccountInput{Email: "a@b.test", IMAPUser: "u", SMTPHost: "h"}, "incoming mail server"},
		{"no incoming user", AccountInput{Email: "a@b.test", IMAPHost: "h", SMTPHost: "h"}, "username"},
		{"no outgoing host", AccountInput{Email: "a@b.test", IMAPHost: "h", IMAPUser: "u"}, "outgoing mail server"},
		{"port out of range", AccountInput{Email: "a@b.test", IMAPHost: "h", IMAPUser: "u", IMAPPort: 70000, SMTPHost: "h"}, "between 1 and 65535"},
	} {
		if _, err := svc.CreateAccount(ctx, userID, tc.in); err == nil {
			t.Fatalf("%s: no refusal", tc.name)
		} else {
			var bad *BadInput
			if !errors.As(err, &bad) || !strings.Contains(bad.Message, tc.want) {
				t.Fatalf("%s: error = %v, want a sentence about %q", tc.name, err, tc.want)
			}
		}
	}
	if list, err := svc.Accounts(ctx, userID); err != nil || len(list) != 0 {
		t.Fatalf("accounts = %+v (%v), want none: a refused form stored a row", list, err)
	}
}
