package selftest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"

	"github.com/muava12/pl_mail/server/internal/auth"
)

// The rows this package reads are the account table's, so the fake speaks the
// same ten values in the same order. Anything else is a mistake worth a failure,
// not a silent zero.
type fakeRows struct {
	rows   [][]any
	at     int
	closed bool
	err    error
}

func (r *fakeRows) Close()                                       { r.closed = true }
func (r *fakeRows) Err() error                                   { return r.err }
func (r *fakeRows) CommandTag() pgconn.CommandTag                { return pgconn.CommandTag{} }
func (r *fakeRows) FieldDescriptions() []pgconn.FieldDescription { return nil }
func (r *fakeRows) Values() ([]any, error)                       { return nil, errors.New("values not read") }
func (r *fakeRows) RawValues() [][]byte                          { return nil }
func (r *fakeRows) Conn() *pgx.Conn                              { return nil }
func (r *fakeRows) TypeMap() *pgtype.Map                         { return nil }

func (r *fakeRows) Next() bool {
	if r.closed || r.at >= len(r.rows) {
		return false
	}
	r.at++
	return true
}

func (r *fakeRows) Scan(dest ...any) error {
	if r.at < 1 || r.at > len(r.rows) {
		return errors.New("scan called without a row")
	}
	values := r.rows[r.at-1]
	if len(dest) != len(values) {
		return fmt.Errorf("scan %d values into %d destinations", len(values), len(dest))
	}
	for i, d := range dest {
		switch p := d.(type) {
		case *string:
			text, ok := values[i].(string)
			if !ok {
				return fmt.Errorf("column %d is %T, not a string", i, values[i])
			}
			*p = text
		case *int:
			number, ok := values[i].(int)
			if !ok {
				return fmt.Errorf("column %d is %T, not an int", i, values[i])
			}
			*p = number
		default:
			return fmt.Errorf("column %d: unsupported destination %T", i, d)
		}
	}
	return nil
}

// fakeRow answers the one value the database check counts.
type fakeRow struct {
	tables int
	err    error
}

func (r fakeRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return errors.New("expected one destination")
	}
	out, ok := dest[0].(*int)
	if !ok {
		return errors.New("expected *int")
	}
	*out = r.tables
	return nil
}

// fakeSource answers the schema counts, the account rows and the api_token
// counts. Each question is recognised by the table it names, so a query this fake
// does not know fails loudly instead of reading as a zero.
type fakeSource struct {
	tables   int
	accounts [][]any
	queryErr error

	// The app-password row's two questions: how many credentials are active, how
	// many rows there are, and which digests an active row carries.
	activeTokens int
	totalTokens  int
	tokenMatches map[string]int
	tokenErr     error
}

func (f fakeSource) QueryRow(_ context.Context, sql string, args ...any) pgx.Row {
	if strings.Contains(sql, "api_token") {
		if strings.Contains(sql, "token_hash") {
			if f.tokenErr != nil {
				return matchRow{err: f.tokenErr}
			}
			hash, _ := args[0].(string)
			return matchRow{matches: f.tokenMatches[hash]}
		}
		return tokenCountRow{active: f.activeTokens, total: f.totalTokens, err: f.tokenErr}
	}
	return fakeRow{tables: f.tables}
}

// tokenCountRow answers the one row the app-password check counts: the active
// credentials, and every row there is.
type tokenCountRow struct {
	active, total int
	err           error
}

func (r tokenCountRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 2 {
		return fmt.Errorf("expected two destinations, got %d", len(dest))
	}
	active, ok := dest[0].(*int)
	if !ok {
		return errors.New("expected *int for the active count")
	}
	total, ok := dest[1].(*int)
	if !ok {
		return errors.New("expected *int for the total count")
	}
	*active, *total = r.active, r.total
	return nil
}

// matchRow answers the digest lookup: how many active rows the hash matched.
type matchRow struct {
	matches int
	err     error
}

func (r matchRow) Scan(dest ...any) error {
	if r.err != nil {
		return r.err
	}
	if len(dest) != 1 {
		return errors.New("expected one destination")
	}
	out, ok := dest[0].(*int)
	if !ok {
		return errors.New("expected *int")
	}
	*out = r.matches
	return nil
}

func (f fakeSource) Query(_ context.Context, sql string, _ ...any) (pgx.Rows, error) {
	if strings.Contains(sql, "pg_extension") {
		return &fakeRows{rows: [][]any{{"vector"}}}, nil
	}
	if f.queryErr != nil {
		return nil, f.queryErr
	}
	return &fakeRows{rows: f.accounts}, nil
}

// accountRow is one account table row in the order loadAccounts reads it.
func accountRow(email, imapHost string, imapPort int, imapUser, imapPassword,
	smtpHost string, smtpPort int, smtpEncryption, smtpUser, smtpPassword string) []any {
	return []any{email, imapHost, imapPort, imapUser, imapPassword,
		smtpHost, smtpPort, smtpEncryption, smtpUser, smtpPassword}
}

// dial is one recorded IMAP login, so a test can assert what the row handed over
// without a mail server.
type dial struct {
	addr, username, password string
}

// recorder is the pair of logins a run calls, with the errors a test wants them
// to answer.
type recorder struct {
	dials   []dial
	logins  []Endpoint
	imapErr error
	smtpErr error
}

func (r *recorder) options(src Source) Options {
	return Options{
		Source: src,
		Queue:  func(context.Context) (Queue, error) { return Queue{}, nil },
		Push:   func() int { return 0 },
		IMAPDial: func(addr, username, password string) (io.Closer, error) {
			r.dials = append(r.dials, dial{addr: addr, username: username, password: password})
			return nil, r.imapErr
		},
		SMTPLogin: func(_ context.Context, ep Endpoint) error {
			r.logins = append(r.logins, ep)
			return r.smtpErr
		},
	}
}

// One healthy account and a server that answers every question: every row passes,
// and the report counts what it drew.
func TestAHealthyServerPassesEveryRow(t *testing.T) {
	rec := &recorder{}
	src := fakeSource{tables: 48, accounts: [][]any{
		accountRow("person@plmail.test", "mail.plmail.test", 993, "person", "secret",
			"smtp.plmail.test", 587, "starttls", "person", "secret"),
	}, activeTokens: 1, totalTokens: 1, tokenMatches: map[string]int{auth.HashAppPassword("plmail_secret"): 1}}
	opts := rec.options(src)
	opts.AppPasswordFile = writeSecret(t, "plmail_secret\n")

	report := Run(context.Background(), opts)

	if !report.OK() {
		t.Fatalf("report not ok: %+v", report)
	}
	if report.Passed != 6 || report.Failed != 0 || report.Skipped != 0 {
		t.Fatalf("counts %+v, want 6 passed", report)
	}
	want := []string{"db", "imap:person@plmail.test", "smtp:person@plmail.test", "app-password", "queue", "push"}
	if len(report.Checks) != len(want) {
		t.Fatalf("%d rows, want %d: %+v", len(report.Checks), len(want), report.Checks)
	}
	for i, key := range want {
		if report.Checks[i].Key != key {
			t.Fatalf("row %d is %q, want %q", i, report.Checks[i].Key, key)
		}
		if report.Checks[i].Status != Pass {
			t.Fatalf("row %q is %q: %s", key, report.Checks[i].Status, report.Checks[i].Detail)
		}
	}
	if got := report.Checks[0].Detail; got != "48 tables, extensions vector" {
		t.Fatalf("database detail %q", got)
	}
}

// A login a server refuses is the error the operator has to read, verbatim, and
// the run says it failed rather than that the server is unhealthy.
func TestARefusedLoginShowsTheServersOwnError(t *testing.T) {
	rec := &recorder{imapErr: errors.New("login person: IMAP4rev2 LOGIN failed: invalid credentials")}
	src := fakeSource{tables: 48, accounts: [][]any{
		accountRow("person@plmail.test", "mail.plmail.test", 0, "person", "secret", "", 0, "", "person", ""),
	}}

	report := Run(context.Background(), rec.options(src))

	row := report.Checks[1]
	if row.Status != Fail {
		t.Fatalf("imap row is %q, want fail", row.Status)
	}
	if !strings.Contains(row.Detail, "invalid credentials") {
		t.Fatalf("detail %q does not carry the server's words", row.Detail)
	}
	if report.OK() {
		t.Fatal("a failed login is not a healthy server")
	}
	// The port was never stored, so the importer's default is what the dial gets.
	if rec.dials[0].addr != "mail.plmail.test:993" {
		t.Fatalf("dialled %q, want the default IMAP port", rec.dials[0].addr)
	}
	if rec.dials[0].password != "secret" {
		t.Fatalf("password %q, want the row's own", rec.dials[0].password)
	}
}

// An account with no submission server is skipped, not failed: calling it broken
// would teach an operator to ignore this screen.
func TestAnAccountWithNoSubmissionServerIsSkippedNotFailed(t *testing.T) {
	rec := &recorder{}
	src := fakeSource{tables: 48, accounts: [][]any{
		accountRow("person@plmail.test", "mail.plmail.test", 993, "person", "secret", "", 0, "", "person", ""),
	}, activeTokens: 1, totalTokens: 1}

	report := Run(context.Background(), rec.options(src))

	if report.Skipped != 2 || report.Failed != 0 || !report.OK() {
		t.Fatalf("counts %+v, want one skip and no failure", report)
	}
	if len(rec.logins) != 0 {
		t.Fatalf("%d submission logins for an account with no submission server", len(rec.logins))
	}
	if row := report.Checks[2]; row.Key != "smtp:person@plmail.test" || row.Status != Skip {
		t.Fatalf("submission row %+v", row)
	}
}

// A stored credential the server cannot open is a failed row that names the
// credential and not the secret, and no connection is attempted.
func TestAnUnopenableCredentialFailsWithoutDialling(t *testing.T) {
	rec := &recorder{}
	opts := rec.options(fakeSource{tables: 48, accounts: [][]any{
		accountRow("person@plmail.test", "mail.plmail.test", 993, "person", "enc:v1:broken", "", 0, "", "person", ""),
	}})
	opts.Decrypt = func(string) (string, error) {
		return "", errors.New("APP_ENCRYPTION_KEY is not set")
	}

	report := Run(context.Background(), opts)

	row := report.Checks[1]
	if row.Status != Fail || !strings.Contains(row.Detail, "APP_ENCRYPTION_KEY") {
		t.Fatalf("credential row %+v", row)
	}
	if strings.Contains(row.Detail, "enc:v1:broken") {
		t.Fatalf("detail carries the stored value: %q", row.Detail)
	}
	if len(rec.dials) != 0 {
		t.Fatalf("%d dials without an openable password", len(rec.dials))
	}
}

// The queue row states the two numbers an operator acts on, and a queue that
// cannot be read is the error, not a zero.
func TestTheQueueRowStatesItsDepthAndOldestAge(t *testing.T) {
	rec := &recorder{}
	opts := rec.options(fakeSource{tables: 48})
	opts.Queue = func(context.Context) (Queue, error) {
		return Queue{Pending: 3, OldestPendingSeconds: 900}, nil
	}

	report := Run(context.Background(), opts)
	row := report.Checks[len(report.Checks)-2]
	if row.Key != "queue" || row.Status != Pass || row.Detail != "3 waiting, oldest 15m" {
		t.Fatalf("queue row %+v", row)
	}

	opts.Queue = func(context.Context) (Queue, error) {
		return Queue{}, errors.New("queue depth: connection refused")
	}
	report = Run(context.Background(), opts)
	row = report.Checks[len(report.Checks)-2]
	if row.Status != Fail || !strings.Contains(row.Detail, "connection refused") {
		t.Fatalf("failed queue row %+v", row)
	}
}

// A server with no database says so three times rather than answering an empty
// report that looks like a healthy instance. A queue that is not wired is a
// fourth row, because a number nobody read is not a number to show.
func TestNoWiringIsFourFailedRowsAndNotAnEmptyReport(t *testing.T) {
	report := Run(context.Background(), Options{})

	if report.Passed != 1 || report.Failed != 4 {
		t.Fatalf("counts %+v, want four failures", report)
	}
	if !strings.Contains(report.Checks[0].Detail, "no database connection") {
		t.Fatalf("database row %+v", report.Checks[0])
	}
}

// An account list the database refuses is one row, and the run still states the
// queue and the push count: the parts that work are worth knowing.
func TestAnUnreadableAccountListDoesNotHideTheRest(t *testing.T) {
	rec := &recorder{}
	report := Run(context.Background(), rec.options(fakeSource{queryErr: errors.New("permission denied for table account")}))

	if report.Checks[1].Key != "accounts" || report.Checks[1].Status != Fail {
		t.Fatalf("accounts row %+v", report.Checks[1])
	}
	if !strings.Contains(report.Checks[1].Detail, "permission denied") {
		t.Fatalf("accounts detail %q", report.Checks[1].Detail)
	}
	last := report.Checks[len(report.Checks)-1]
	if last.Key != "push" || last.Status != Pass {
		t.Fatalf("push row %+v", last)
	}
}

// The submission check must never hand over a message. A fake server answers the
// greeting, EHLO and AUTH, and the test fails if it is ever asked for an envelope.
func TestTheSubmissionCheckLogsInAndNeverSends(t *testing.T) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	defer listener.Close()

	var seen []string
	done := make(chan struct{})
	go func() {
		defer close(done)
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		reader := bufio.NewReader(conn)
		_, _ = conn.Write([]byte("220 fake ESMTP\r\n"))
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			seen = append(seen, line)
			switch {
			case strings.HasPrefix(line, "EHLO"):
				_, _ = conn.Write([]byte("250-fake\r\n250-AUTH PLAIN\r\n250 HELP\r\n"))
			case strings.HasPrefix(line, "AUTH PLAIN"):
				_, _ = conn.Write([]byte("235 2.7.0 accepted\r\n"))
			case strings.HasPrefix(line, "QUIT"):
				_, _ = conn.Write([]byte("221 bye\r\n"))
				return
			default:
				_, _ = conn.Write([]byte("503 5.5.1 unexpected\r\n"))
			}
		}
	}()

	port := listener.Addr().(*net.TCPAddr).Port
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	ep := Endpoint{Host: "127.0.0.1", Port: port, Username: "person", Password: "secret"}
	if err := loginSMTP(ctx, ep); err != nil {
		t.Fatalf("login: %v", err)
	}
	<-done

	for _, line := range seen {
		for _, forbidden := range []string{"MAIL FROM", "RCPT TO", "DATA"} {
			if strings.HasPrefix(line, forbidden) {
				t.Fatalf("the self test sent %q", forbidden)
			}
		}
	}
}

// age is what the copied report says, so each band is spelled once.
func TestAge(t *testing.T) {
	cases := map[int]string{
		0:      "just now",
		45:     "45s",
		900:    "15m",
		7200:   "2h",
		7500:   "2h 5m",
		259200: "3d",
	}
	for seconds, want := range cases {
		if got := age(seconds); got != want {
			t.Fatalf("age(%d) = %q, want %q", seconds, got, want)
		}
	}
}

// A sealed password is opened, and a plaintext one is handed over as it stands:
// the two are the only shapes the column holds.
func TestOpenCredential(t *testing.T) {
	if got, err := openCredential(""); err != nil || got != "" {
		t.Fatalf("empty: %q %v", got, err)
	}
	if got, err := openCredential("plain-secret"); err != nil || got != "plain-secret" {
		t.Fatalf("plaintext: %q %v", got, err)
	}
}

// writeSecret puts one secret in a file and answers its path, the way the
// deployment's app_password file holds it.
func writeSecret(t *testing.T, secret string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "app_password")
	if err := os.WriteFile(path, []byte(secret), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	return path
}

// appPasswordRow is the JMAP app-password row of a report.
func appPasswordRow(t *testing.T, report Report) Check {
	t.Helper()
	for _, c := range report.Checks {
		if c.Key == "app-password" {
			return c
		}
	}
	t.Fatalf("the report has no app-password row: %+v", report.Checks)
	return Check{}
}

// The reported bug: the file on the box stopped matching any api_token row and
// every JMAP call answered 401 with no clue why. The row names the path it read
// and says the file matches no token, so an operator knows which half is stale.
func TestTheSelfTestNamesAFileThatMatchesNoToken(t *testing.T) {
	rec := &recorder{}
	opts := rec.options(fakeSource{tables: 48, activeTokens: 3, totalTokens: 5})
	opts.AppPasswordFile = writeSecret(t, "plmail_stale\n")

	row := appPasswordRow(t, Run(context.Background(), opts))

	if row.Status != Fail {
		t.Fatalf("row %+v, want a failure", row)
	}
	if !strings.Contains(row.Detail, "does not match any token") {
		t.Fatalf("detail %q does not say the file matches no token", row.Detail)
	}
	if !strings.Contains(row.Detail, opts.AppPasswordFile) {
		t.Fatalf("detail %q does not name the file it read", row.Detail)
	}
	if strings.Contains(row.Detail, "plmail_stale") {
		t.Fatalf("detail carries the secret: %q", row.Detail)
	}
}

// A table with no credential at all is the other half of the same bug, and it
// reads differently: there is nothing to mint against, so it says what to run.
func TestTheSelfTestSaysTheTableHasNoActiveRow(t *testing.T) {
	rec := &recorder{}
	report := Run(context.Background(), rec.options(fakeSource{tables: 48}))

	row := appPasswordRow(t, report)
	if row.Status != Fail || !strings.Contains(row.Detail, "has no active row") {
		t.Fatalf("row %+v", row)
	}
	if !strings.Contains(row.Detail, "plmail app-password") {
		t.Fatalf("detail %q does not name the command that fixes it", row.Detail)
	}
}

// A server with credentials but no configured file says that, rather than
// failing a check it cannot run: there is no path to compare against.
func TestTheSelfTestSaysWhenNoPasswordFileIsConfigured(t *testing.T) {
	rec := &recorder{}
	report := Run(context.Background(), rec.options(fakeSource{tables: 48, activeTokens: 2, totalTokens: 2}))

	row := appPasswordRow(t, report)
	if row.Status != Skip {
		t.Fatalf("row %+v, want a skip", row)
	}
	if !strings.Contains(row.Detail, "PLMAIL_APP_PASSWORD_FILE") || !strings.Contains(row.Detail, "2 active app passwords") {
		t.Fatalf("detail %q", row.Detail)
	}
}

// A configured file the process cannot read is a failure that names the path and
// the reason, because that is also how a JMAP client's 401 starts.
func TestTheSelfTestReportsAnUnreadableOrEmptyFile(t *testing.T) {
	rec := &recorder{}
	opts := rec.options(fakeSource{tables: 48, activeTokens: 1, totalTokens: 1})
	opts.AppPasswordFile = filepath.Join(t.TempDir(), "missing")

	row := appPasswordRow(t, Run(context.Background(), opts))
	if row.Status != Fail || !strings.Contains(row.Detail, "cannot read") {
		t.Fatalf("missing file row %+v", row)
	}

	opts.AppPasswordFile = writeSecret(t, "  \n")
	row = appPasswordRow(t, Run(context.Background(), opts))
	if row.Status != Fail || !strings.Contains(row.Detail, "is empty") {
		t.Fatalf("empty file row %+v", row)
	}
}

// The happy path: the file's secret hashes to a row that may still authenticate.
func TestTheSelfTestPassesWhenTheFileMatchesAnActiveToken(t *testing.T) {
	rec := &recorder{}
	opts := rec.options(fakeSource{tables: 48, activeTokens: 2, totalTokens: 3,
		tokenMatches: map[string]int{auth.HashAppPassword("plmail_live"): 1}})
	opts.AppPasswordFile = writeSecret(t, "plmail_live")

	row := appPasswordRow(t, Run(context.Background(), opts))
	if row.Status != Pass {
		t.Fatalf("row %+v", row)
	}
	if !strings.Contains(row.Detail, "matches one of 2 active tokens") {
		t.Fatalf("detail %q", row.Detail)
	}
}
