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
//
// Every column the reference's row draws is here (#206), because a row is not only
// a name and a host: the status dot reads the service flags, the badge reads the
// sign-in type, the order is sort_order, and the colour and the interval are menus
// on the row.
type AccountSettings struct {
	ID          int32
	Label       string
	Nickname    string
	Email       string
	IsPrimary   bool
	SortOrder   int
	AuthType    string
	OAuthName   string
	Protocol    string
	ColorIndex  int
	CustomColor string
	Interval    int
	Flags       AccountFlags
	IMAP        AccountServer
	SMTP        AccountServer
}

// AccountFlags is what an account is switched on for (#575, #628). The list's
// status dot is on while any of them is.
type AccountFlags struct {
	Receive  bool
	Send     bool
	Calendar bool
	Contacts bool
	Tasks    bool
}

// AnyOn is whether the account does anything at all: the dot is green when it
// does, and grey when every service is off.
func (f AccountFlags) AnyOn() bool {
	return f.Receive || f.Send || f.Calendar || f.Contacts || f.Tasks
}

// accountColumns is the row as every method here reads it. A NULL host answers "",
// and that empty string is what makes the inbox ask for one instead of drawing an
// empty list.
const accountColumns = `
	SELECT id, COALESCE(name, ''), COALESCE(nickname, ''), COALESCE(email, username), is_primary,
	       COALESCE(sort_order, 0), auth_type, COALESCE(oauth_provider, ''),
	       incoming_protocol, color_index, COALESCE(custom_color, ''),
	       sync_interval_minutes,
	       mail_enabled, send_enabled, calendar_enabled, contacts_enabled, tasks_enabled,
	       COALESCE(imap_host, ''), COALESCE(imap_port, 0), COALESCE(imap_encryption, ''),
	       COALESCE(username, ''), (password IS NOT NULL AND password <> ''),
	       COALESCE(smtp_host, ''), COALESCE(smtp_port, 0), COALESCE(smtp_encryption, ''),
	       COALESCE(smtp_username, username, ''),
	       (smtp_password IS NOT NULL AND smtp_password <> '')
	FROM account`

// scanAccount reads one row of accountColumns.
func scanAccount(row pgx.Row) (AccountSettings, error) {
	var out AccountSettings
	err := row.Scan(&out.ID, &out.Label, &out.Nickname, &out.Email, &out.IsPrimary,
		&out.SortOrder, &out.AuthType, &out.OAuthName, &out.Protocol,
		&out.ColorIndex, &out.CustomColor, &out.Interval,
		&out.Flags.Receive, &out.Flags.Send, &out.Flags.Calendar, &out.Flags.Contacts, &out.Flags.Tasks,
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
	// Protocol is which of IMAP, POP3 and JMAP the incoming half speaks, Flags is
	// what the account is switched on for, and Settings is the bag the columns do
	// not hold: where labels live, and which account collects a Gmail address.
	Protocol string
	Flags    AccountFlags
	Settings string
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
		                     incoming_protocol, sort_order, settings,
		                     mail_enabled, send_enabled, calendar_enabled, contacts_enabled, tasks_enabled)
		VALUES ($1, $2, $3, 'password', NULLIF($4, ''),
		        $5, $6, $7,
		        $8, $9, $10, NULLIF($11, ''), NULLIF($12, ''),
		        now(), now(), $13,
		        NOT EXISTS (SELECT 1 FROM account WHERE usr_id = $13),
		        '{}'::json, COALESCE(NULLIF($14, ''), 'imap'),
		        (SELECT COALESCE(MAX(sort_order), 0) + 1 FROM account WHERE usr_id = $13),
		        COALESCE(NULLIF($15, '')::jsonb, '{}'::jsonb),
		        $16, $17, $18, $19, $20)
		RETURNING id`,
		in.Label, in.Email, in.Username, in.SealedPassword,
		in.IMAPHost, in.IMAPPort, in.IMAPEncryption,
		in.SMTPHost, in.SMTPPort, in.SMTPEncryption, in.SMTPUsername, in.SealedSMTPPassword,
		userID, in.Protocol, in.Settings,
		in.Flags.Receive, in.Flags.Send, in.Flags.Calendar, in.Flags.Contacts, in.Flags.Tasks).Scan(&id)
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
		    incoming_protocol = COALESCE(NULLIF($15, ''), incoming_protocol),
		    settings = settings || COALESCE(NULLIF($16, '')::jsonb, '{}'::jsonb),
		    mail_enabled = $17,
		    send_enabled = $18,
		    calendar_enabled = $19,
		    contacts_enabled = $20,
		    tasks_enabled = $21,
		    updated_at = now()
		WHERE id = $1 AND usr_id = $2`,
		id, userID, in.Label, in.Email, in.Username, in.IMAPHost, in.IMAPPort, in.IMAPEncryption,
		in.SealedPassword, in.SMTPHost, in.SMTPPort, in.SMTPEncryption, in.SMTPUsername, in.SealedSMTPPassword,
		in.Protocol, in.Settings,
		in.Flags.Receive, in.Flags.Send, in.Flags.Calendar, in.Flags.Contacts, in.Flags.Tasks)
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

// ReorderAccounts writes the list's order onto sort_order (#206). The ids are the
// person's accounts in the order the list was dragged into; one that is not theirs
// is skipped rather than moved. The whole thing runs in one transaction, because a
// half-written order is a list that jumps when it is reloaded.
func (s *Store) ReorderAccounts(ctx context.Context, userID int32, ids []int32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin account reorder: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	for position, id := range ids {
		if _, err := tx.Exec(ctx, `
			UPDATE account SET sort_order = $3, updated_at = now()
			WHERE id = $1 AND usr_id = $2`, id, userID, position); err != nil {
			return fmt.Errorf("move account %d to %d: %w", id, position, err)
		}
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit account reorder: %w", err)
	}
	return nil
}

// SetPrimaryAccount makes one account the one new mail is sent from (#206). The
// flag is chosen, not derived from the position, and exactly one row holds it: the
// update clears the others in the same transaction.
func (s *Store) SetPrimaryAccount(ctx context.Context, userID, id int32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin primary account change: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	tag, err := tx.Exec(ctx, `UPDATE account SET is_primary = false WHERE usr_id = $1 AND id <> $2`, userID, id)
	if err != nil {
		return fmt.Errorf("clear the primary flag of user %d: %w", userID, err)
	}
	_ = tag
	tag, err = tx.Exec(ctx, `
		UPDATE account SET is_primary = true, updated_at = now()
		WHERE id = $1 AND usr_id = $2`, id, userID)
	if err != nil {
		return fmt.Errorf("set account %d primary: %w", id, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoSuchAccount
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit primary account change: %w", err)
	}
	return nil
}

// AccountPreferences is the row menus' form (#206): the colour a row wears, how
// often the poll checks it, and which services it is switched on for. A nil field
// is a menu that was not used, so one menu never resets another.
type AccountPreferences struct {
	ColorIndex  *int
	CustomColor *string
	Interval    *int
	Flags       *AccountFlags
}

// SaveAccountPreferences writes the menus of one account this person owns. It
// answers false when the id names no account of this person.
func (s *Store) SaveAccountPreferences(ctx context.Context, userID, id int32, in AccountPreferences) (bool, error) {
	tag, err := s.pool.Exec(ctx, `
		UPDATE account
		SET color_index = COALESCE($3, color_index),
		    custom_color = CASE WHEN $4::text IS NULL THEN custom_color ELSE NULLIF($4, '') END,
		    sync_interval_minutes = COALESCE($5, sync_interval_minutes),
		    mail_enabled = COALESCE($6, mail_enabled),
		    send_enabled = COALESCE($7, send_enabled),
		    calendar_enabled = COALESCE($8, calendar_enabled),
		    contacts_enabled = COALESCE($9, contacts_enabled),
		    tasks_enabled = COALESCE($10, tasks_enabled),
		    updated_at = now()
		WHERE id = $1 AND usr_id = $2`,
		id, userID, in.ColorIndex, in.CustomColor, in.Interval,
		flagsField(in.Flags, func(f AccountFlags) bool { return f.Receive }),
		flagsField(in.Flags, func(f AccountFlags) bool { return f.Send }),
		flagsField(in.Flags, func(f AccountFlags) bool { return f.Calendar }),
		flagsField(in.Flags, func(f AccountFlags) bool { return f.Contacts }),
		flagsField(in.Flags, func(f AccountFlags) bool { return f.Tasks }))
	if err != nil {
		return false, fmt.Errorf("save the preferences of account %d: %w", id, err)
	}
	return tag.RowsAffected() > 0, nil
}

// flagsField is one service flag as a nullable column value: nil when the form did
// not carry the flags at all.
func flagsField(flags *AccountFlags, pick func(AccountFlags) bool) *bool {
	if flags == nil {
		return nil
	}
	value := pick(*flags)
	return &value
}

// AliasRow is one address the Aliases subpage lists (#206): another address that
// lands in this account, and the state the provider reports for it.
type AliasRow struct {
	ID        int32
	AccountID int32
	Address   string
	Name      string
	Status    string
}

// SettingsAliases lists every alias of every account this person owns, the
// account's own order first, so the subpage reads as a list of addresses rather
// than a list of accounts.
func (s *Store) SettingsAliases(ctx context.Context, userID int32) ([]AliasRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.id, a.account_id, a.address, COALESCE(a.display_name, ''), a.status
		FROM email_alias a
		JOIN account acc ON acc.id = a.account_id
		WHERE acc.usr_id = $1
		ORDER BY acc.is_primary DESC, acc.sort_order, acc.id, a.address`, userID)
	if err != nil {
		return nil, fmt.Errorf("list the aliases of user %d: %w", userID, err)
	}
	defer rows.Close()

	out := make([]AliasRow, 0, 4)
	for rows.Next() {
		var row AliasRow
		if err := rows.Scan(&row.ID, &row.AccountID, &row.Address, &row.Name, &row.Status); err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
