// Package selftest answers from the screen what an operator used to open a shell
// for: are the parts of this server alive right now?
//
// It runs the checks the check scripts run by hand — the database answers, every
// account logs in to its IMAP server and to its submission server — and adds the
// two numbers the operator screen already reads, the send queue's depth and the
// connected push clients (#95). Each row is a pass, a skip for a server the
// account does not have, or the real error, so the screen never says "unhealthy"
// where the operator needs to read what a server said.
//
// Everything here is read only. A check opens a connection, authenticates, reads
// a number and closes: no message is handed to a submission server, no row is
// written, and the frozen schema is not touched. The passwords it needs are
// opened from the reference's enc:v1 format in memory and appear in no detail,
// no log line and no answer.
package selftest

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"net"
	"net/smtp"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
)

// Status is one row's verdict.
type Status string

const (
	// Pass means the check reached the server and got what it expected.
	Pass Status = "pass"
	// Fail means it did not, and Detail carries the error the server or the
	// connection answered. The screen shows it as it came.
	Fail Status = "fail"
	// Skip means there was nothing to check: an account with no submission
	// server is not a broken one, and calling it a failure would teach an
	// operator to ignore this screen.
	Skip Status = "skip"
)

// Check is one row of the screen.
type Check struct {
	// Key is stable across runs, so the screen can keep the row it is redrawing
	// and a person can name one in a report.
	Key string `json:"key"`
	// Title says what was asked, and names the account when it is about one.
	Title string `json:"title"`
	// Status is the verdict.
	Status Status `json:"status"`
	// Detail is what the check found: a fact on a pass, the server's own words
	// on a failure, and the reason there was nothing to do on a skip.
	Detail string `json:"detail"`
}

// Report is every row one run produced, in the order the screen draws them.
type Report struct {
	// At is when the run started, in UTC and RFC 3339, because the checks below
	// it take seconds and a reader has to know which moment the rows describe.
	At string `json:"at"`
	// Passed, Failed and Skipped are the row counts, so the screen does not
	// count the list it was handed.
	Passed  int `json:"passed"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"`
	// Checks is every row, always a list and never null.
	Checks []Check `json:"checks"`
}

// OK reports whether the run found nothing wrong. A skip is not a fault.
func (r Report) OK() bool { return r.Failed == 0 }

// Queue is the part of the send queue a health row states. It is separate from
// the operator screen's Queue so the two views cannot drift: the numbers come
// from that screen's own query, and only the two a verdict needs are here.
type Queue struct {
	// Pending counts the send requests the worker may still take.
	Pending int
	// OldestPendingSeconds is the age of the longest waiting one, zero when the
	// queue is empty.
	OldestPendingSeconds int
}

// Endpoint is one account's submission server as the send worker reads it, with
// the password already opened.
type Endpoint struct {
	Host       string
	Port       int
	Encryption string // "ssl", "starttls", or "" for a relay that asks for no TLS
	Username   string
	Password   string
}

// IMAPDial opens one authenticated IMAP connection and hands back what closes it.
// A test answers without a mail server.
type IMAPDial func(addr, username, password string) (io.Closer, error)

// SMTPLogin authenticates against one submission server. It must not hand over a
// message: the self test proves the login and never sends mail.
type SMTPLogin func(ctx context.Context, ep Endpoint) error

// Source is the slice of pgx this package reads the accounts through. A pool and
// a transaction both satisfy it, so a test drives the same queries.
type Source interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// DefaultTimeout bounds one check. It is the send worker's own dial timeout, so
// a server this screen calls reachable is one the queue can reach too.
const DefaultTimeout = 15 * time.Second

// Options is every edge a run touches, so a test answers for each of them without
// a database and without a mail server.
type Options struct {
	// Source reads the accounts. Nil answers one failed database row.
	Source Source
	// Queue reads the send queue. main wires it to store.LoadQueue, so the two
	// screens cannot disagree about which rows are waiting.
	Queue func(ctx context.Context) (Queue, error)
	// Push is the number of connected push clients. Nil reads as zero, which is
	// what the operator screen says for a server with no counter.
	Push func() int
	// IMAPDial is the IMAP login. Nil dials the account's own server over
	// implicit TLS, the way the importer and the check scripts do.
	IMAPDial IMAPDial
	// SMTPLogin is the submission login. Nil speaks SMTP up to AUTH and stops.
	SMTPLogin SMTPLogin
	// Decrypt opens a stored credential. Nil opens the reference's enc:v1 format
	// through APP_ENCRYPTION_KEY, as the send worker does.
	Decrypt func(string) (string, error)
	// AppPasswordFile is the file this deployment keeps the JMAP app password in,
	// as main reads it from PLMAIL_APP_PASSWORD_FILE. Empty means no file is
	// configured, and the row then says that instead of guessing.
	AppPasswordFile string
	// Now and Timeout are the clock and the bound per check.
	Now     func() time.Time
	Timeout time.Duration
}

// Run reads the instance and answers every row. It is what the route calls.
func Run(ctx context.Context, opts Options) Report {
	opts = opts.defaults()

	report := Report{At: opts.Now().UTC().Format(time.RFC3339), Checks: []Check{}}
	report.add(dbCheck(ctx, opts))

	accounts, err := loadAccounts(ctx, opts.Source)
	switch {
	case err != nil:
		report.add(Check{
			Key: "accounts", Title: "Accounts", Status: Fail,
			Detail: fmt.Sprintf("read the accounts: %v", err),
		})
	default:
		for _, a := range accounts {
			report.add(imapCheck(ctx, opts, a))
			report.add(smtpCheck(ctx, opts, a))
		}
	}

	report.add(appPasswordCheck(ctx, opts))
	report.add(queueCheck(ctx, opts))
	report.add(pushCheck(opts))
	return report
}

// add keeps the counts and the list in step, so no row can be drawn without
// being counted.
func (r *Report) add(c Check) {
	switch c.Status {
	case Pass:
		r.Passed++
	case Fail:
		r.Failed++
	case Skip:
		r.Skipped++
	}
	r.Checks = append(r.Checks, c)
}

// defaults fills every edge the caller left out.
func (o Options) defaults() Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.Timeout <= 0 {
		o.Timeout = DefaultTimeout
	}
	if o.IMAPDial == nil {
		o.IMAPDial = dialIMAP
	}
	if o.SMTPLogin == nil {
		o.SMTPLogin = loginSMTP
	}
	if o.Decrypt == nil {
		o.Decrypt = openCredential
	}
	if o.Push == nil {
		o.Push = func() int { return 0 }
	}
	if o.Queue == nil {
		o.Queue = func(context.Context) (Queue, error) {
			return Queue{}, errors.New("this server reads no send queue")
		}
	}
	return o
}

// dbCheck is the question `plmail dbping` asks: does the frozen schema answer
// this binary? The table and extension counts are the same two facts that
// command logs, so a pass here reads like a pass there.
func dbCheck(ctx context.Context, opts Options) Check {
	c := Check{Key: "db", Title: "Database"}
	if opts.Source == nil {
		c.Status = Fail
		c.Detail = "This server has no database connection."
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	var tables int
	err := opts.Source.QueryRow(ctx, `
		SELECT count(*) FROM information_schema.tables
		WHERE table_schema = 'public' AND table_type = 'BASE TABLE'`).Scan(&tables)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("ping: %v", err)
		return c
	}

	extensions, err := extensionNames(ctx, opts.Source)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("read the extensions: %v", err)
		return c
	}
	c.Status = Pass
	c.Detail = fmt.Sprintf("%d tables, extensions %s", tables, strings.Join(extensions, ", "))
	if len(extensions) == 0 {
		c.Detail = fmt.Sprintf("%d tables, no extension beyond plpgsql", tables)
	}
	return c
}

// extensionNames lists what the schema needs beyond what a stock server installs.
func extensionNames(ctx context.Context, src Source) ([]string, error) {
	rows, err := src.Query(ctx, `
		SELECT extname FROM pg_extension WHERE extname <> 'plpgsql' ORDER BY extname`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var names []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return nil, err
		}
		names = append(names, name)
	}
	return names, rows.Err()
}

// account is one row of the account table as the two login checks need it. It is
// the whole instance and not the operator's own account: the question is whether
// this server can reach every mailbox it serves.
type account struct {
	email string
	imap  endpoint
	smtp  endpoint
}

// endpoint is one server to log in to, and the credential it authenticates with.
type endpoint struct {
	host, encryption, username, password string
	port                                 int
}

// addr is host:port, with the default IMAP port for a row that never stored one.
// It is only used for IMAP: the send worker treats a missing SMTP port as no
// submission server, and this screen says the same thing rather than guessing.
func (e endpoint) addr() string {
	port := e.port
	if port <= 0 {
		port = 993
	}
	return net.JoinHostPort(e.host, strconv.Itoa(port))
}

// loadAccounts reads every account with both servers and both credentials. The
// COALESCEs mirror store.PendingSubmissions: a null smtp_username means the
// account's own username, which is the login this row then proves.
func loadAccounts(ctx context.Context, src Source) ([]account, error) {
	if src == nil {
		return nil, errors.New("this server has no database connection")
	}
	rows, err := src.Query(ctx, `
		SELECT COALESCE(NULLIF(a.email, ''), a.username),
		       COALESCE(a.imap_host, ''), COALESCE(a.imap_port, 0), a.username, COALESCE(a.password, ''),
		       COALESCE(a.smtp_host, ''), COALESCE(a.smtp_port, 0), COALESCE(a.smtp_encryption, ''),
		       COALESCE(a.smtp_username, a.username), COALESCE(a.smtp_password, '')
		FROM account a
		ORDER BY a.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	var out []account
	for rows.Next() {
		var a account
		if err := rows.Scan(&a.email,
			&a.imap.host, &a.imap.port, &a.imap.username, &a.imap.password,
			&a.smtp.host, &a.smtp.port, &a.smtp.encryption, &a.smtp.username, &a.smtp.password); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// imapCheck logs in to one account's IMAP server. The dial selects INBOX the way
// the importer does, so a mailbox the server refuses to open is a failed row and
// not a pass that hides it.
func imapCheck(ctx context.Context, opts Options, a account) Check {
	c := Check{Key: "imap:" + a.email, Title: "IMAP login " + a.email}
	if a.imap.host == "" {
		c.Status = Skip
		c.Detail = "This account has no IMAP host, so there is nothing to log in to."
		return c
	}
	password, err := opts.Decrypt(a.imap.password)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("open the stored password: %v", err)
		return c
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	conn, err := opts.IMAPDial(a.imap.addr(), a.imap.username, password)
	if err != nil {
		c.Status = Fail
		c.Detail = err.Error()
		return c
	}
	if conn != nil {
		_ = conn.Close()
	}
	c.Status = Pass
	c.Detail = fmt.Sprintf("logged in as %s at %s", a.imap.username, a.imap.addr())
	return c
}

// smtpCheck logs in to one account's submission server and hands over nothing.
func smtpCheck(ctx context.Context, opts Options, a account) Check {
	c := Check{Key: "smtp:" + a.email, Title: "SMTP login " + a.email}
	if a.smtp.host == "" || a.smtp.port <= 0 {
		c.Status = Skip
		c.Detail = "This account has no submission server, so there is nothing to log in to."
		return c
	}
	password, err := opts.Decrypt(a.smtp.password)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("open the stored password: %v", err)
		return c
	}
	ep := Endpoint{
		Host:       a.smtp.host,
		Port:       a.smtp.port,
		Encryption: a.smtp.encryption,
		Username:   a.smtp.username,
		Password:   password,
	}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	if err := opts.SMTPLogin(ctx, ep); err != nil {
		c.Status = Fail
		c.Detail = err.Error()
		return c
	}
	c.Status = Pass
	addr := net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
	if ep.Username == "" {
		c.Detail = fmt.Sprintf("connected to %s, which asks for no login", addr)
		return c
	}
	c.Detail = fmt.Sprintf("logged in as %s at %s, nothing sent", ep.Username, addr)
	return c
}

// appPasswordCheck answers the question a bare 401 leaves open: does the app
// password this deployment hands its clients exist in the api_token table?
//
// It exists because two things hold the same secret and nothing compared them
// (#181). The row was minted once, the file was edited by hand, and every JMAP
// call answered 401 with no clue which half was stale. So the file is hashed the
// way the authenticator hashes it and looked up, and the row names the path it
// read: an operator reads one line and knows whether to mint a new password or
// fix the file the client points at.
//
// The secret itself never reaches a detail, a log line or this answer. Only its
// digest is queried, and only a count comes back.
func appPasswordCheck(ctx context.Context, opts Options) Check {
	c := Check{Key: "app-password", Title: "JMAP app password"}
	if opts.Source == nil {
		c.Status = Fail
		c.Detail = "This server has no database connection."
		return c
	}

	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	// One query answers both counts: the credentials that may still authenticate,
	// and every row there is, so a revocation can be told from a missing row.
	var active, total int
	err := opts.Source.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE revoked_at IS NULL), count(*) FROM api_token`).
		Scan(&active, &total)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("read the app passwords: %v", err)
		return c
	}

	if opts.AppPasswordFile == "" {
		if active == 0 {
			c.Status = Fail
			c.Detail = fmt.Sprintf("No valid app password: the api_token table has no active row%s. "+
				"Mint one with `plmail app-password -email <address> -write <path>`.", countNote(total))
			return c
		}
		c.Status = Skip
		c.Detail = fmt.Sprintf("%s. This server sets no PLMAIL_APP_PASSWORD_FILE, so there is no file to compare with them.",
			plural(active, "active app password", "active app passwords"))
		return c
	}

	contents, err := os.ReadFile(opts.AppPasswordFile)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("No valid app password: this server cannot read %s: %v.", opts.AppPasswordFile, err)
		return c
	}

	// A file written by `echo` ends in a newline and one written by the subcommand
	// does not. Both hold the same secret, so the whitespace around it is dropped.
	secret := strings.TrimSpace(string(contents))
	if secret == "" {
		c.Status = Fail
		c.Detail = fmt.Sprintf("No valid app password: %s is empty.", opts.AppPasswordFile)
		return c
	}

	var matching int
	err = opts.Source.QueryRow(ctx, `
		SELECT count(*) FROM api_token WHERE token_hash = $1 AND revoked_at IS NULL`,
		auth.HashAppPassword(secret)).Scan(&matching)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("look up the app password from %s: %v", opts.AppPasswordFile, err)
		return c
	}

	if matching > 0 {
		c.Status = Pass
		c.Detail = fmt.Sprintf("The app password in %s matches an active token.", opts.AppPasswordFile)
		if active > 1 {
			c.Detail = fmt.Sprintf("The app password in %s matches one of %d active tokens.", opts.AppPasswordFile, active)
		}
		return c
	}

	c.Status = Fail
	c.Detail = fmt.Sprintf("No valid app password: file %s does not match any token (%s, %d revoked). "+
		"Mint a new one with `plmail app-password -email <address> -write %s`.",
		opts.AppPasswordFile, plural(active, "active token", "active tokens"), total-active, opts.AppPasswordFile)
	return c
}

// countNote says how many rows are there and revoked, so "no row at all" and
// "only revoked rows" do not read the same on the screen.
func countNote(total int) string {
	switch total {
	case 0:
		return ""
	case 1:
		return " (the one row is revoked)"
	default:
		return fmt.Sprintf(" (all %d rows are revoked)", total)
	}
}

// plural writes a count and its noun the way a person reads it.
func plural(n int, one, many string) string {
	if n == 1 {
		return fmt.Sprintf("1 %s", one)
	}
	return fmt.Sprintf("%d %s", n, many)
}

// queueCheck states the depth the worker is behind by, and how long the oldest
// request has waited: a number that is a second old is a working queue, and the
// same number an hour old is a stuck one.
func queueCheck(ctx context.Context, opts Options) Check {
	c := Check{Key: "queue", Title: "Send queue"}
	ctx, cancel := context.WithTimeout(ctx, opts.Timeout)
	defer cancel()

	q, err := opts.Queue(ctx)
	if err != nil {
		c.Status = Fail
		c.Detail = fmt.Sprintf("read the queue: %v", err)
		return c
	}
	c.Status = Pass
	c.Detail = "Nothing is waiting."
	if q.Pending > 0 {
		c.Detail = fmt.Sprintf("%d waiting, oldest %s", q.Pending, age(q.OldestPendingSeconds))
	}
	return c
}

// pushCheck states how many clients hold the event stream open right now.
func pushCheck(opts Options) Check {
	c := Check{Key: "push", Title: "Push clients", Status: Pass}
	open := opts.Push()
	switch open {
	case 0:
		c.Detail = "No client is connected to the event stream."
	case 1:
		c.Detail = "1 client is connected to the event stream."
	default:
		c.Detail = fmt.Sprintf("%d clients are connected to the event stream.", open)
	}
	return c
}

// age is a count of seconds as a person reads it. It is spelled here rather than
// in the screen because the report a person copies has to say the same thing the
// screen says.
func age(seconds int) string {
	switch {
	case seconds < 1:
		return "just now"
	case seconds < 60:
		return fmt.Sprintf("%ds", seconds)
	case seconds < 3600:
		return fmt.Sprintf("%dm", seconds/60)
	case seconds < 86400:
		hours, minutes := seconds/3600, (seconds%3600)/60
		if minutes == 0 {
			return fmt.Sprintf("%dh", hours)
		}
		return fmt.Sprintf("%dh %dm", hours, minutes)
	default:
		return fmt.Sprintf("%dd", seconds/86400)
	}
}

// openCredential opens a stored password the way the send worker does: a value
// with the reference's prefix is sealed, and anything else is already plaintext.
func openCredential(stored string) (string, error) {
	if stored == "" || !enc.HasPrefix(stored) {
		return stored, nil
	}
	return enc.Open(stored)
}

// dialIMAP is the production login: the importer's own dial over implicit TLS,
// which is the connection the check scripts make.
func dialIMAP(addr, username, password string) (io.Closer, error) {
	client, err := imap.DialTLS(addr, username, password, "INBOX")
	if err != nil {
		return nil, err
	}
	return client, nil
}

// loginSMTP speaks submission up to the authentication and stops there: no
// envelope, no DATA, so nothing can leave the server. The order of the steps is
// the send worker's, because a login this screen calls reachable is one a send
// will reach.
func loginSMTP(ctx context.Context, ep Endpoint) error {
	addr := net.JoinHostPort(ep.Host, strconv.Itoa(ep.Port))
	dialer := &net.Dialer{Timeout: DefaultTimeout}

	var conn net.Conn
	if strings.EqualFold(ep.Encryption, "ssl") {
		raw, err := dialer.DialContext(ctx, "tcp", addr)
		if err != nil {
			return err
		}
		secured := tls.Client(raw, &tls.Config{ServerName: ep.Host})
		if err := secured.HandshakeContext(ctx); err != nil {
			_ = raw.Close()
			return fmt.Errorf("TLS handshake: %w", err)
		}
		conn = secured
	} else {
		var err error
		if conn, err = dialer.DialContext(ctx, "tcp", addr); err != nil {
			return err
		}
	}

	client, err := smtp.NewClient(conn, ep.Host)
	if err != nil {
		_ = conn.Close()
		return err
	}
	defer func() { _ = client.Close() }()

	if strings.EqualFold(ep.Encryption, "starttls") {
		if ok, _ := client.Extension("STARTTLS"); !ok {
			return errors.New("the server does not offer STARTTLS")
		}
		if err := client.StartTLS(&tls.Config{ServerName: ep.Host}); err != nil {
			return fmt.Errorf("STARTTLS: %w", err)
		}
	}

	if ep.Username != "" {
		if ok, _ := client.Extension("AUTH"); ok {
			if err := client.Auth(smtp.PlainAuth("", ep.Username, ep.Password, ep.Host)); err != nil {
				return fmt.Errorf("login %s: %w", ep.Username, err)
			}
		}
	}
	// QUIT ends the session politely. A server that drops the line early has
	// still answered the login, which is the thing this check asked about.
	_ = client.Quit()
	return nil
}
