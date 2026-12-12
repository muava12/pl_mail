//go:build integration

package selftest

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
)

// The account query is a statement about the frozen schema, so this test writes
// real rows and reads them back through a run: a COALESCE that disagrees with the
// send worker's is the one failure a fake source cannot show. The logins are
// recorded rather than dialled, so no mail server is needed here.

func testDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
}

func TestTheAccountQueryReadsBothServersAndTheirCredentials(t *testing.T) {
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, testDSN())
	if err != nil {
		t.Fatalf("pool: %v", err)
	}
	defer pool.Close()

	suffix := time.Now().UnixNano()
	email := fmt.Sprintf("selftest-%d@plmail.test", suffix)
	var userID int32
	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Self', 'Test', now(), now()) RETURNING id`,
		email).Scan(&userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	// smtp_username and smtp_encryption are left null on purpose: the run has to
	// fall back to the account's own username and to no TLS, which is what the
	// send worker does with the same columns.
	var accountID int32
	if err := pool.QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol,
		                     imap_host, imap_port, password,
		                     smtp_host, smtp_port, smtp_password)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}', 'imap',
		        'mail.plmail.test', 993, 'imap-secret',
		        'smtp.plmail.test', 587, 'smtp-secret') RETURNING id`,
		email, userID).Scan(&accountID); err != nil {
		t.Fatalf("account: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM account WHERE id = $1`, accountID)
	})

	rec := &recorder{}
	opts := rec.options(pool)
	report := Run(ctx, opts)

	// The run answers for every account on the instance, so this test asserts on
	// its own rows and not on the counts.
	var imapRow, smtpRow *Check
	for i := range report.Checks {
		switch report.Checks[i].Key {
		case "imap:" + email:
			imapRow = &report.Checks[i]
		case "smtp:" + email:
			smtpRow = &report.Checks[i]
		}
	}
	if imapRow == nil || smtpRow == nil {
		t.Fatalf("no rows for %s: %+v", email, report.Checks)
	}
	if imapRow.Status != Pass || smtpRow.Status != Pass {
		t.Fatalf("rows: imap %+v, smtp %+v", imapRow, smtpRow)
	}

	// The database may hold other accounts, so the assertions find this one's.
	var imapLogin *dial
	for i := range rec.dials {
		if rec.dials[i].username == email {
			imapLogin = &rec.dials[i]
		}
	}
	if imapLogin == nil {
		t.Fatalf("no IMAP login for %s: %+v", email, rec.dials)
	}
	if imapLogin.addr != "mail.plmail.test:993" || imapLogin.password != "imap-secret" {
		t.Fatalf("IMAP login %+v, want the stored host, username and plaintext password", *imapLogin)
	}
	var login *Endpoint
	for i := range rec.logins {
		if rec.logins[i].Username == email {
			login = &rec.logins[i]
		}
	}
	if login == nil {
		t.Fatalf("no submission login for %s: %+v", email, rec.logins)
	}
	if login.Password != "smtp-secret" {
		t.Fatalf("submission login %+v, want the account's own username and the stored password", login)
	}
	if login.Host != "smtp.plmail.test" || login.Port != 587 || login.Encryption != "" {
		t.Fatalf("submission endpoint %+v, want the stored host, port and no encryption", login)
	}
}
