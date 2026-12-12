package selftest

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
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

// fakeSource answers the schema counts and the account rows, and nothing else.
type fakeSource struct {
	tables   int
	accounts [][]any
	queryErr error
}

func (f fakeSource) QueryRow(context.Context, string, ...any) pgx.Row {
	return fakeRow{tables: f.tables}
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
	}}

	report := Run(context.Background(), rec.options(src))

	if !report.OK() {
		t.Fatalf("report not ok: %+v", report)
	}
	if report.Passed != 5 || report.Failed != 0 || report.Skipped != 0 {
		t.Fatalf("counts %+v, want 5 passed", report)
	}
	want := []string{"db", "imap:person@plmail.test", "smtp:person@plmail.test", "queue", "push"}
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
	}}

	report := Run(context.Background(), rec.options(src))

	if report.Skipped != 1 || report.Failed != 0 || !report.OK() {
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

// A server with no database says so twice rather than answering an empty report
// that looks like a healthy instance. A queue that is not wired is a third row,
// because a number nobody read is not a number to show.
func TestNoWiringIsThreeFailedRowsAndNotAnEmptyReport(t *testing.T) {
	report := Run(context.Background(), Options{})

	if report.Passed != 1 || report.Failed != 3 {
		t.Fatalf("counts %+v, want three failures", report)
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
