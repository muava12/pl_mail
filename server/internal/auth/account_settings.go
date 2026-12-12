// Settings → Accounts (#93).
//
// One person, one mail account was the shape every route assumed, and the only
// thing a screen could change was that account's IMAP host (#83). A self test that
// needs a second mailbox, another provider or a clean removal had no way in. This
// file is the list, the add, the edit, the removal, and the connection test that
// runs before a save.
//
// Two rules run through it. A password is sealed with server/internal/enc and is
// never a field of anything this file answers: HasPassword is what a screen masks
// with. And an empty password on the form keeps the sealed one already stored, so
// editing a host does not forget the secret.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
	stdSync "sync"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/enc"
	"github.com/muava12/pl_mail/server/internal/imap"
	"github.com/muava12/pl_mail/server/internal/smtp"
)

// ErrNoSuchAccount means the id names no account this person owns.
var ErrNoSuchAccount = errors.New("no such account")

// ErrLastAccount means the removal would leave the person with no mail account at
// all: every view route, the importer and the calendar read one.
var ErrLastAccount = errors.New("the last account cannot be removed")

// The ports a field left at zero becomes: the ones an IMAP and a submission
// server answer on.
const (
	DefaultIMAPPort = 993
	DefaultSMTPPort = 587
)

// checkTimeout bounds one login attempt. A host that blackholes the packet would
// otherwise hold the button for as long as the request is allowed to live.
const checkTimeout = 20 * time.Second

// AccountServer is one side of an account as the list reads it. The password is
// not a field, on purpose: no route can open it.
type AccountServer struct {
	Host        string
	Port        int
	Username    string
	HasPassword bool
}

// AccountSettings is one row of the settings list: what the screen shows and what
// the edit form starts from.
type AccountSettings struct {
	ID        int32
	Label     string
	Email     string
	IsPrimary bool
	IMAP      AccountServer
	SMTP      AccountServer
}

// AccountInput is the add form and the edit form. An empty password keeps the
// sealed one already stored.
//
// The outgoing password falls back to the incoming one, because a provider that
// wants no separate submission password is the common case and the form must not
// ask for the same secret twice. The fallback is written into smtp_password on a
// save, so what the Test connection button proved is what the queue will use.
type AccountInput struct {
	Label    string
	Email    string
	IMAPHost string
	IMAPPort int
	IMAPUser string
	IMAPPass string
	SMTPHost string
	SMTPPort int
	SMTPUser string
	SMTPPass string
}

// CheckOutcome is one server's answer: whether the login worked, and the server's
// own sentence when it did not.
type CheckOutcome struct {
	OK    bool
	Error string
}

// CheckResult is what the Test connection button shows. Both halves run, because
// a screen that stops at the first failure hides the second problem behind the
// first one.
type CheckResult struct {
	IMAP CheckOutcome
	SMTP CheckOutcome
}

// accountColumns is the row as every method here reads it. A NULL host answers
// "", and that empty string is what makes the inbox ask for one instead of drawing
// an empty list.
const accountColumns = `
	SELECT id, COALESCE(name, ''), COALESCE(email, username), is_primary,
	       COALESCE(imap_host, ''), COALESCE(imap_port, 0), COALESCE(username, ''),
	       (password IS NOT NULL AND password <> ''),
	       COALESCE(smtp_host, ''), COALESCE(smtp_port, 0), COALESCE(smtp_username, username, ''),
	       (smtp_password IS NOT NULL AND smtp_password <> '')
	FROM account`

// scanAccount reads one row of accountColumns.
func scanAccount(row pgx.Row) (AccountSettings, error) {
	var out AccountSettings
	err := row.Scan(&out.ID, &out.Label, &out.Email, &out.IsPrimary,
		&out.IMAP.Host, &out.IMAP.Port, &out.IMAP.Username, &out.IMAP.HasPassword,
		&out.SMTP.Host, &out.SMTP.Port, &out.SMTP.Username, &out.SMTP.HasPassword)
	if err != nil {
		return AccountSettings{}, err
	}
	// A port that was never stored is the port the screen offers, not zero.
	if out.IMAP.Port == 0 {
		out.IMAP.Port = DefaultIMAPPort
	}
	if out.SMTP.Port == 0 {
		out.SMTP.Port = DefaultSMTPPort
	}
	return out, nil
}

// Accounts lists every mail account this person owns, the primary one first.
func (s *Service) Accounts(ctx context.Context, userID int32) ([]AccountSettings, error) {
	rows, err := s.db.Query(ctx, accountColumns+`
		WHERE usr_id = $1
		ORDER BY is_primary DESC, sort_order, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list accounts of user %d: %w", userID, err)
	}
	defer rows.Close()

	out := make([]AccountSettings, 0, 4)
	for rows.Next() {
		row, err := scanAccount(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// Account reads one account this person owns. An id belonging to somebody else is
// ErrNoSuchAccount, never a row.
func (s *Service) Account(ctx context.Context, userID, id int32) (AccountSettings, error) {
	row, err := scanAccount(s.db.QueryRow(ctx, accountColumns+` WHERE id = $1 AND usr_id = $2`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AccountSettings{}, ErrNoSuchAccount
	}
	if err != nil {
		return AccountSettings{}, fmt.Errorf("read account %d: %w", id, err)
	}
	return row, nil
}

// clean trims the form and refuses what cannot work, with a sentence a person
// reads. It runs before anything is sealed or dialled, so a half-filled form
// never reaches a server.
func (in *AccountInput) clean() error {
	in.Label = strings.TrimSpace(in.Label)
	in.Email = strings.TrimSpace(in.Email)
	in.IMAPHost = strings.TrimSpace(in.IMAPHost)
	in.IMAPUser = strings.TrimSpace(in.IMAPUser)
	in.SMTPHost = strings.TrimSpace(in.SMTPHost)
	in.SMTPUser = strings.TrimSpace(in.SMTPUser)

	switch {
	case in.Email == "" || !strings.Contains(in.Email, "@"):
		return &BadInput{"Enter the email address of the account, for example you@example.com."}
	case in.IMAPHost == "":
		return &BadInput{"Enter the address of the incoming mail server, for example mail.example.com."}
	case in.IMAPUser == "":
		return &BadInput{"Enter the username the incoming mail server knows you by."}
	case in.SMTPHost == "":
		return &BadInput{"Enter the address of the outgoing mail server, for example mail.example.com."}
	}

	switch {
	case in.IMAPPort == 0:
		in.IMAPPort = DefaultIMAPPort
	case in.IMAPPort < 1 || in.IMAPPort > 65535:
		return &BadInput{"The incoming port must be a number between 1 and 65535."}
	}
	switch {
	case in.SMTPPort == 0:
		in.SMTPPort = DefaultSMTPPort
	case in.SMTPPort < 1 || in.SMTPPort > 65535:
		return &BadInput{"The outgoing port must be a number between 1 and 65535."}
	}

	if in.Label == "" {
		in.Label = in.Email
	}
	// The column is varchar(255), so a label cut here is better than a save that
	// fails on a word nobody would have read to the end anyway.
	if len(in.Label) > 255 {
		in.Label = in.Label[:255]
	}
	return nil
}

// sealPasswords answers the two values the write stores: the incoming secret the
// person typed, and the outgoing one, which falls back to it.
func sealPasswords(in AccountInput) (sealedIMAP, sealedSMTP string, err error) {
	if in.IMAPPass != "" {
		if sealedIMAP, err = sealAccountPassword(in.IMAPPass); err != nil {
			return "", "", err
		}
	}
	switch {
	case in.SMTPPass != "":
		sealedSMTP, err = sealAccountPassword(in.SMTPPass)
	case in.IMAPPass != "":
		sealedSMTP, err = sealAccountPassword(in.IMAPPass)
	}
	if err != nil {
		return "", "", err
	}
	return sealedIMAP, sealedSMTP, nil
}

// CreateAccount adds one account. The first account a person makes is their
// primary one, which is what the view routes and the importer read.
func (s *Service) CreateAccount(ctx context.Context, userID int32, in AccountInput) (AccountSettings, error) {
	if err := in.clean(); err != nil {
		return AccountSettings{}, err
	}
	sealedIMAP, sealedSMTP, err := sealPasswords(in)
	if err != nil {
		return AccountSettings{}, err
	}

	var id int32
	err = s.db.QueryRow(ctx, `
		INSERT INTO account (name, email, username, auth_type, password,
		                     imap_host, imap_port, imap_encryption,
		                     smtp_host, smtp_port, smtp_encryption, smtp_username, smtp_password,
		                     created_at, updated_at, usr_id, is_primary, graph_delta_links,
		                     incoming_protocol, sort_order)
		VALUES ($1, $2, $3, 'password', NULLIF($4, ''),
		        $5, $6, 'ssl',
		        $7, $8, $9, NULLIF($10, ''), NULLIF($11, ''),
		        now(), now(), $12,
		        NOT EXISTS (SELECT 1 FROM account WHERE usr_id = $12),
		        '{}'::json, 'imap',
		        (SELECT COALESCE(MAX(sort_order), 0) + 1 FROM account WHERE usr_id = $12))
		RETURNING id`,
		in.Label, in.Email, in.IMAPUser, sealedIMAP,
		in.IMAPHost, in.IMAPPort,
		in.SMTPHost, in.SMTPPort, submissionEncryption(in.SMTPPort), in.SMTPUser, sealedSMTP,
		userID).Scan(&id)
	if err != nil {
		return AccountSettings{}, fmt.Errorf("insert account for user %d: %w", userID, err)
	}
	return s.Account(ctx, userID, id)
}

// UpdateAccount writes the form onto one account this person owns. A password left
// empty keeps the sealed one already there, which is how the masked field says
// "unchanged".
func (s *Service) UpdateAccount(ctx context.Context, userID, id int32, in AccountInput) (AccountSettings, error) {
	if err := in.clean(); err != nil {
		return AccountSettings{}, err
	}
	sealedIMAP, sealedSMTP, err := sealPasswords(in)
	if err != nil {
		return AccountSettings{}, err
	}

	tag, err := s.db.Exec(ctx, `
		UPDATE account
		SET name = $3,
		    email = $4,
		    username = $5,
		    imap_host = $6,
		    imap_port = $7,
		    imap_encryption = 'ssl',
		    password = CASE WHEN $8 = '' THEN password ELSE $8 END,
		    smtp_host = $9,
		    smtp_port = $10,
		    smtp_encryption = $11,
		    smtp_username = NULLIF($12, ''),
		    smtp_password = CASE WHEN $13 = '' THEN smtp_password ELSE $13 END,
		    updated_at = now()
		WHERE id = $1 AND usr_id = $2`,
		id, userID, in.Label, in.Email, in.IMAPUser, in.IMAPHost, in.IMAPPort, sealedIMAP,
		in.SMTPHost, in.SMTPPort, submissionEncryption(in.SMTPPort), in.SMTPUser, sealedSMTP)
	if err != nil {
		return AccountSettings{}, fmt.Errorf("update account %d: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return AccountSettings{}, ErrNoSuchAccount
	}
	return s.Account(ctx, userID, id)
}

// DeleteAccount removes one account and everything hung off it, which the frozen
// schema cascades. The last account is refused: a person with none has no mailbox
// to show and no address to send from.
//
// A removed primary account promotes the oldest remaining one, so the routes that
// read "the primary account" keep answering a row.
func (s *Service) DeleteAccount(ctx context.Context, userID, id int32) error {
	tx, err := s.db.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin account removal: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var total int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM account WHERE usr_id = $1`, userID).Scan(&total); err != nil {
		return fmt.Errorf("count accounts of user %d: %w", userID, err)
	}

	// The flag is read before the row goes: is_primary decides whether the rest
	// of the person's accounts need one promoted, and RETURNING on a DELETE
	// answers a tag that carries no column.
	var primary bool
	err = tx.QueryRow(ctx, `SELECT is_primary FROM account WHERE id = $1 AND usr_id = $2`, id, userID).Scan(&primary)
	if errors.Is(err, pgx.ErrNoRows) {
		return ErrNoSuchAccount
	}
	if err != nil {
		return fmt.Errorf("read account %d: %w", id, err)
	}
	if total <= 1 {
		return ErrLastAccount
	}
	if _, err := tx.Exec(ctx, `DELETE FROM account WHERE id = $1 AND usr_id = $2`, id, userID); err != nil {
		return fmt.Errorf("delete account %d: %w", id, err)
	}

	if primary {
		if _, err := tx.Exec(ctx, `
			UPDATE account SET is_primary = true, updated_at = now()
			WHERE id = (SELECT id FROM account WHERE usr_id = $1 ORDER BY sort_order, id LIMIT 1)`,
			userID); err != nil {
			return fmt.Errorf("promote an account of user %d: %w", userID, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit account removal: %w", err)
	}
	return nil
}

// effectivePasswords answers the two secrets a check dials with: what was typed,
// or the sealed one already stored for this account, opened here and returned to
// nobody but the dial.
func (s *Service) effectivePasswords(ctx context.Context, userID, accountID int32, in AccountInput) (string, string, error) {
	var storedIMAP, storedSMTP *string
	if accountID != 0 {
		err := s.db.QueryRow(ctx, `SELECT password, smtp_password FROM account WHERE id = $1 AND usr_id = $2`,
			accountID, userID).Scan(&storedIMAP, &storedSMTP)
		if errors.Is(err, pgx.ErrNoRows) {
			return "", "", ErrNoSuchAccount
		}
		if err != nil {
			return "", "", fmt.Errorf("read account %d: %w", accountID, err)
		}
	}

	stored := func(sealed *string) (string, error) {
		if sealed == nil || *sealed == "" {
			return "", nil
		}
		return enc.Open(*sealed)
	}

	imapPass := in.IMAPPass
	if imapPass == "" {
		var err error
		if imapPass, err = stored(storedIMAP); err != nil {
			return "", "", fmt.Errorf("open the stored incoming password: %w", err)
		}
	}

	smtpPass := in.SMTPPass
	if smtpPass == "" {
		smtpPass = in.IMAPPass
	}
	if smtpPass == "" {
		var err error
		if smtpPass, err = stored(storedSMTP); err != nil {
			return "", "", fmt.Errorf("open the stored outgoing password: %w", err)
		}
	}
	// The same fallback a save makes, so a check on an account saved before this
	// screen existed still dials with the credential the queue would use.
	if smtpPass == "" {
		smtpPass = imapPass
	}
	return imapPass, smtpPass, nil
}

// CheckAccount proves both logins against the real servers, before anything is
// saved. An account id lets the check borrow the passwords already stored for an
// edit where the masked fields were left empty.
//
// It answers 200 with the two outcomes rather than an error status: a refused
// login is the answer this route exists to carry, not a failure of the route.
func (s *Service) CheckAccount(ctx context.Context, userID, accountID int32, in AccountInput) (CheckResult, error) {
	if err := in.clean(); err != nil {
		return CheckResult{}, err
	}
	imapPass, smtpPass, err := s.effectivePasswords(ctx, userID, accountID, in)
	if err != nil {
		return CheckResult{}, err
	}

	imapUser := in.IMAPUser
	smtpUser := in.SMTPUser
	if smtpUser == "" {
		smtpUser = imapUser
	}

	var (
		out  CheckResult
		wg   stdSync.WaitGroup
		addr = net.JoinHostPort(in.IMAPHost, strconv.Itoa(in.IMAPPort))
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		// A login attempt has its own deadline: a host that never answers must
		// not hold the button longer than a person would wait.
		dialCtx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		err := s.imapLogin(dialCtx, addr, imapUser, imapPass)
		out.IMAP = CheckOutcome{OK: err == nil}
		if err != nil {
			out.IMAP.Error = err.Error()
		}
	}()
	go func() {
		defer wg.Done()
		dialCtx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		err := s.smtpLogin(dialCtx, smtp.Config{
			Host: in.SMTPHost, Port: in.SMTPPort, Username: smtpUser, Password: smtpPass,
			Encryption: submissionEncryption(in.SMTPPort),
		})
		out.SMTP = CheckOutcome{OK: err == nil}
		if err != nil {
			out.SMTP.Error = err.Error()
		}
	}()
	wg.Wait()
	return out, nil
}

// imapLogin is the incoming half of a check. A nil field means the real transport,
// so a test can answer without a mail server.
func (s *Service) imapLogin(ctx context.Context, addr, username, password string) error {
	if s.imapCheck != nil {
		return s.imapCheck(ctx, addr, username, password)
	}
	// The dial is bounded already; the library's own dial has no context, so the
	// deadline is honoured by answering when it has passed.
	done := make(chan error, 1)
	go func() { done <- imap.Verify(addr, username, password, imap.EncryptionTLS) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return fmt.Errorf("dial %s: %w", addr, ctx.Err())
	}
}

// smtpLogin is the outgoing half.
func (s *Service) smtpLogin(ctx context.Context, cfg smtp.Config) error {
	if s.smtpCheck != nil {
		return s.smtpCheck(ctx, cfg)
	}
	return smtp.Client{}.Verify(ctx, cfg)
}

// submissionEncryption is the TLS mode that goes with a submission port. 465 is
// implicit TLS; every other submission port upgrades with STARTTLS. The value is
// stored, so the queue and the Test connection button cannot disagree about how
// the same account is reached.
func submissionEncryption(port int) string {
	if port == 465 {
		return "ssl"
	}
	return "starttls"
}
