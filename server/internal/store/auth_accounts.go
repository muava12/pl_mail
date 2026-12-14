package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// This file is the account table behind Settings → Accounts (#93): the list, the
// add, the edit, the removal, and the two sealed secrets a connection test needs.
// The form's rules, the port defaults and the sealing live in internal/auth; here
// are only the statements.

// Sentinel errors a caller maps to its own refusal.
var (
	// ErrNoSuchAccount is an id that names no account this person owns.
	ErrNoSuchAccount = errors.New("no such account")
	// ErrLastAccount is a removal that would leave the person with no mail
	// account at all: every view route, the importer and the calendar read one.
	ErrLastAccount = errors.New("the last account cannot be removed")
)

// AccountServer is one side of an account as the settings list reads it. The
// password is not a field, on purpose: no route can open it. Encryption is how the
// socket for this half is opened ("ssl", "starttls" or "none"); it is stored, so
// the importer, the queue and the screen cannot disagree about the same account.
type AccountServer struct {
	Host        string
	Port        int
	Encryption  string
	Username    string
	HasPassword bool
}

// AccountSettings is one row of the settings list: what the screen shows and what
// the edit form starts from. A port that was never stored is read as 0, and the
// caller offers its own default.
type AccountSettings struct {
	ID        int32
	Label     string
	Email     string
	IsPrimary bool
	IMAP      AccountServer
	SMTP      AccountServer
}

// accountColumns is the row as every method here reads it. A NULL host answers "",
// and that empty string is what makes the inbox ask for one instead of drawing an
// empty list.
const accountColumns = `
	SELECT id, COALESCE(name, ''), COALESCE(email, username), is_primary,
	       COALESCE(imap_host, ''), COALESCE(imap_port, 0), COALESCE(imap_encryption, ''), COALESCE(username, ''),
	       (password IS NOT NULL AND password <> ''),
	       COALESCE(smtp_host, ''), COALESCE(smtp_port, 0), COALESCE(smtp_encryption, ''), COALESCE(smtp_username, username, ''),
	       (smtp_password IS NOT NULL AND smtp_password <> '')
	FROM account`

// scanAccount reads one row of accountColumns.
func scanAccount(row pgx.Row) (AccountSettings, error) {
	var out AccountSettings
	err := row.Scan(&out.ID, &out.Label, &out.Email, &out.IsPrimary,
		&out.IMAP.Host, &out.IMAP.Port, &out.IMAP.Encryption, &out.IMAP.Username, &out.IMAP.HasPassword,
		&out.SMTP.Host, &out.SMTP.Port, &out.SMTP.Encryption, &out.SMTP.Username, &out.SMTP.HasPassword)
	if err != nil {
		return AccountSettings{}, err
	}
	return out, nil
}

// SettingsAccounts lists every mail account this person owns, the primary one
// first.
func (s *Store) SettingsAccounts(ctx context.Context, userID int32) ([]AccountSettings, error) {
	rows, err := s.pool.Query(ctx, accountColumns+`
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

// SettingsAccount reads one account this person owns. An id belonging to somebody
// else is ErrNoSuchAccount, never a row.
func (s *Store) SettingsAccount(ctx context.Context, userID, id int32) (AccountSettings, error) {
	row, err := scanAccount(s.pool.QueryRow(ctx, accountColumns+` WHERE id = $1 AND usr_id = $2`, id, userID))
	if errors.Is(err, pgx.ErrNoRows) {
		return AccountSettings{}, ErrNoSuchAccount
	}
	if err != nil {
		return AccountSettings{}, fmt.Errorf("read account %d: %w", id, err)
	}
	return row, nil
}

// AccountsByUser lists the mail accounts this user owns, the primary one first.
//
// It reads the row per call rather than a list held since boot: an account created
// while the server runs has to answer on the next request, and a credential for a
// user who has no account yet must answer 401, not somebody else's mail.
func (s *Store) AccountsByUser(ctx context.Context, userID int32) ([]Account, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, COALESCE(email, username) FROM account
		WHERE usr_id = $1
		ORDER BY is_primary DESC, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list accounts of user %d: %w", userID, err)
	}
	defer rows.Close()

	var out []Account
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Email); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// AccountWrite is one filled-in form after sealing: the values a save stores. An
// empty SealedPassword keeps the one already there, which is how a masked field
// says "unchanged".
type AccountWrite struct {
	Label              string
	Email              string
	Username           string
	SealedPassword     string
	IMAPHost           string
	IMAPPort           int
	IMAPEncryption     string
	SMTPHost           string
	SMTPPort           int
	SMTPEncryption     string
	SMTPUsername       string
	SealedSMTPPassword string
}

// InsertAccount adds one account and answers its id. The first account a person
// makes is their primary one, and it sorts after the ones already there.
func (s *Store) InsertAccount(ctx context.Context, userID int32, in AccountWrite) (int32, error) {
	var id int32
	err := s.pool.QueryRow(ctx, `
		INSERT INTO account (name, email, username, auth_type, password,
		                     imap_host, imap_port, imap_encryption,
		                     smtp_host, smtp_port, smtp_encryption, smtp_username, smtp_password,
		                     created_at, updated_at, usr_id, is_primary, graph_delta_links,
		                     incoming_protocol, sort_order)
		VALUES ($1, $2, $3, 'password', NULLIF($4, ''),
		        $5, $6, $7,
		        $8, $9, $10, NULLIF($11, ''), NULLIF($12, ''),
		        now(), now(), $13,
		        NOT EXISTS (SELECT 1 FROM account WHERE usr_id = $13),
		        '{}'::json, 'imap',
		        (SELECT COALESCE(MAX(sort_order), 0) + 1 FROM account WHERE usr_id = $13))
		RETURNING id`,
		in.Label, in.Email, in.Username, in.SealedPassword,
		in.IMAPHost, in.IMAPPort, in.IMAPEncryption,
		in.SMTPHost, in.SMTPPort, in.SMTPEncryption, in.SMTPUsername, in.SealedSMTPPassword,
		userID).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("insert account for user %d: %w", userID, err)
	}
	return id, nil
}

// UpdateAccount writes the form onto one account this person owns. A password left
// empty keeps the sealed one already there. It answers false when the id names no
// account of this person.
func (s *Store) UpdateAccount(ctx context.Context, userID, id int32, in AccountWrite) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE account
		SET name = $3,
		    email = $4,
		    username = $5,
		    imap_host = $6,
		    imap_port = $7,
		    imap_encryption = $8,
		    password = CASE WHEN $9 = '' THEN password ELSE $9 END,
		    smtp_host = $10,
		    smtp_port = $11,
		    smtp_encryption = $12,
		    smtp_username = NULLIF($13, ''),
		    smtp_password = CASE WHEN $14 = '' THEN smtp_password ELSE $14 END,
		    updated_at = now()
		WHERE id = $1 AND usr_id = $2`,
		id, userID, in.Label, in.Email, in.Username, in.IMAPHost, in.IMAPPort, in.IMAPEncryption,
		in.SealedPassword, in.SMTPHost, in.SMTPPort, in.SMTPEncryption, in.SMTPUsername, in.SealedSMTPPassword)
	if err != nil {
		return false, fmt.Errorf("update account %d: %w", id, err)
	}
	return tag.RowsAffected() > 0, nil
}

// DeleteAccount removes one account and everything hung off it, which the frozen
// schema cascades. The last account is refused: a person with none has no mailbox
// to show and no address to send from.
//
// A removed primary account promotes the oldest remaining one, so the routes that
// read "the primary account" keep answering a row. The whole thing runs in one
// transaction, because a promotion that did not land would leave the person with
// accounts and no primary one.
func (s *Store) DeleteAccount(ctx context.Context, userID, id int32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin account removal: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var total int
	if err := tx.QueryRow(ctx, `SELECT count(*) FROM account WHERE usr_id = $1`, userID).Scan(&total); err != nil {
		return fmt.Errorf("count accounts of user %d: %w", userID, err)
	}

	// The flag is read before the row goes: is_primary decides whether the rest of
	// the person's accounts need one promoted, and RETURNING on a DELETE answers a
	// tag that carries no column.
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

// AccountSecrets reads the two sealed passwords of one account this person owns.
// Nil means the column is empty. It is what the Test connection button dials with,
// and the opening happens in internal/auth, where the key is.
func (s *Store) AccountSecrets(ctx context.Context, userID, id int32) (imapSealed, smtpSealed *string, err error) {
	err = s.pool.QueryRow(ctx, `SELECT password, smtp_password FROM account WHERE id = $1 AND usr_id = $2`,
		id, userID).Scan(&imapSealed, &smtpSealed)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil, ErrNoSuchAccount
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read account %d: %w", id, err)
	}
	return imapSealed, smtpSealed, nil
}
