package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// A mail rule is a filter: one condition tree and the actions a match gets.
//
// The table is the reference's (schema.sql:2110-2131), and its two jsonb columns
// hold the shape the reference stores: `conditions` is a JMAP filter AST
// ({"from": "acme"} or {"operator": "AND", "conditions": [...]}), `actions` is a
// list of {"type": ...} objects. Keeping the shape means a rule the PHP app wrote
// still means the same thing here, and nothing has to be migrated.
//
// What a condition and an action may say is decided by a higher layer
// (internal/rules), which refuses anything this port cannot carry out. The store
// only reads and writes the row.

// ErrNoRule means the id names no rule of this user, or the request named
// another person's rule. The two are one answer on purpose.
var ErrNoRule = errors.New("no such rule for this user")

// MailRule is one row of mail_rule.
type MailRule struct {
	ID     int32
	UserID int32
	// AccountID is 0 when the rule applies to every account of the user, which
	// is what a NULL account_id means.
	AccountID      int32
	Name           string
	Conditions     json.RawMessage
	Actions        json.RawMessage
	IsEnabled      bool
	SortOrder      int32
	StopProcessing bool
}

// RuleWidth is the width of the name column (varchar(255)); the handler refuses a
// longer name before the database has to.
const RuleWidth = 255

// Rules lists every rule of one user: the settings screen draws disabled ones
// too, so this is the read it uses.
func (s *Store) Rules(ctx context.Context, userID int32) ([]MailRule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, usr_id, COALESCE(account_id, 0), name, conditions, actions,
		       is_enabled, sort_order, stop_processing
		FROM mail_rule WHERE usr_id = $1
		ORDER BY sort_order, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list rules: %w", err)
	}
	defer rows.Close()

	out := []MailRule{}
	for rows.Next() {
		var r MailRule
		if err := rows.Scan(&r.ID, &r.UserID, &r.AccountID, &r.Name, &r.Conditions, &r.Actions,
			&r.IsEnabled, &r.SortOrder, &r.StopProcessing); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// RulesForAccount is what the import evaluates: the user's enabled rules, minus
// the ones narrowed to another account, in the order they were given.
//
// The user is read from the account rather than passed in, because every caller
// of this is holding the account a message arrived in.
func (s *Store) RulesForAccount(ctx context.Context, accountID int32) ([]MailRule, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id, r.usr_id, COALESCE(r.account_id, 0), r.name, r.conditions, r.actions,
		       r.is_enabled, r.sort_order, r.stop_processing
		FROM mail_rule r
		JOIN account a ON a.usr_id = r.usr_id
		WHERE a.id = $1 AND r.is_enabled
		  AND (r.account_id IS NULL OR r.account_id = a.id)
		ORDER BY r.sort_order, r.id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("rules for account %d: %w", accountID, err)
	}
	defer rows.Close()

	out := []MailRule{}
	for rows.Next() {
		var r MailRule
		if err := rows.Scan(&r.ID, &r.UserID, &r.AccountID, &r.Name, &r.Conditions, &r.Actions,
			&r.IsEnabled, &r.SortOrder, &r.StopProcessing); err != nil {
			return nil, err
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// CreateRule stores one rule and answers it with the id the database minted.
// The caller has already checked that accountID, when set, is an account of this
// user: a rule that names somebody else's account would never match anything and
// would be a row nobody can act on.
func (s *Store) CreateRule(ctx context.Context, userID int32, r MailRule) (MailRule, error) {
	err := s.pool.QueryRow(ctx, `
		INSERT INTO mail_rule (name, conditions, actions, is_enabled, sort_order,
		                       stop_processing, created_at, updated_at, usr_id, account_id)
		VALUES ($1, $2, $3, $4, $5, $6, now(), now(), $7, $8)
		RETURNING id`,
		r.Name, []byte(r.Conditions), []byte(r.Actions), r.IsEnabled, r.SortOrder,
		r.StopProcessing, userID, nullableID(r.AccountID)).Scan(&r.ID)
	if err != nil {
		return MailRule{}, fmt.Errorf("create rule: %w", err)
	}
	r.UserID = userID
	return r, nil
}

// UpdateRule rewrites the columns the settings screen owns. Every write is scoped
// to usr_id, so a rule id from another person's row matches nothing.
func (s *Store) UpdateRule(ctx context.Context, userID int32, r MailRule) error {
	tag, err := s.pool.Exec(ctx, `
		UPDATE mail_rule SET name = $3, conditions = $4, actions = $5, is_enabled = $6,
		                     sort_order = $7, stop_processing = $8, account_id = $9,
		                     updated_at = now()
		WHERE id = $1 AND usr_id = $2`,
		r.ID, userID, r.Name, []byte(r.Conditions), []byte(r.Actions), r.IsEnabled,
		r.SortOrder, r.StopProcessing, nullableID(r.AccountID))
	if err != nil {
		return fmt.Errorf("update rule %d: %w", r.ID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoRule
	}
	return nil
}

// DeleteRule removes one rule of this user.
func (s *Store) DeleteRule(ctx context.Context, userID, ruleID int32) error {
	tag, err := s.pool.Exec(ctx, `DELETE FROM mail_rule WHERE id = $1 AND usr_id = $2`, ruleID, userID)
	if err != nil {
		return fmt.Errorf("delete rule %d: %w", ruleID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoRule
	}
	return nil
}

// AccountOfUser answers the account a rule may be narrowed to, refusing one that
// belongs to somebody else. A zero answer means the user has no account at all.
func (s *Store) AccountOfUser(ctx context.Context, userID, accountID int32) (int32, error) {
	var id int32
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM account WHERE id = $1 AND usr_id = $2`, accountID, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, ErrNoAccountSetting
	}
	if err != nil {
		return 0, fmt.Errorf("read account %d: %w", accountID, err)
	}
	return id, nil
}

// PrimaryAccount answers the account a settings screen writes to: the person's
// primary account, else the first one they own. A zero answer with no error means
// they own none yet, which is the state setup leaves them in.
func (s *Store) PrimaryAccount(ctx context.Context, userID int32) (int32, error) {
	var id int32
	err := s.pool.QueryRow(ctx, `
		SELECT id FROM account WHERE usr_id = $1
		ORDER BY is_primary DESC, sort_order, id LIMIT 1`, userID).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, fmt.Errorf("read primary account of user %d: %w", userID, err)
	}
	return id, nil
}

// ErrNoAccountSetting means the account a write names belongs to no such user.
var ErrNoAccountSetting = errors.New("no such account for this user")

// LabelRef is one label of a user, as the filter settings pick one: the id a rule
// stores and the name a person picks it by.
type LabelRef struct {
	ID    int32
	Name  string
	Color string
}

// Labels lists one user's labels. Labels are user-scoped in the reference, so a
// rule that applies one needs no per-account resolution.
func (s *Store) Labels(ctx context.Context, userID int32) ([]LabelRef, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, COALESCE(color, '')
		FROM label WHERE usr_id = $1 ORDER BY sort_order NULLS LAST, name`, userID)
	if err != nil {
		return nil, fmt.Errorf("list labels: %w", err)
	}
	defer rows.Close()

	out := []LabelRef{}
	for rows.Next() {
		var l LabelRef
		if err := rows.Scan(&l.ID, &l.Name, &l.Color); err != nil {
			return nil, err
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// AddMessageLabel puts a label on a message, and on its thread, the way the
// reference does after a rule ran (RuleActionExecutor re-syncs the thread's
// labels once at the end).
//
// The label has to belong to the account's own user, or a rule would be a way to
// read another person's label names. message_label's primary key is
// (message_id, label_id), so a second identical run adds no row: applying the
// same rule twice converges instead of growing the table.
func (s *Store) AddMessageLabel(ctx context.Context, accountID, messageID, labelID int32) error {
	var threadID *int32
	var owned bool
	err := s.pool.QueryRow(ctx, `
		SELECT m.thread_id,
		       EXISTS (SELECT 1 FROM label l
		               JOIN account a ON a.usr_id = l.usr_id
		               WHERE l.id = $3 AND a.id = $1)
		FROM message m WHERE m.id = $2 AND m.account_id = $1`,
		accountID, messageID, labelID).Scan(&threadID, &owned)
	if err != nil {
		return fmt.Errorf("check label %d for message %d: %w", labelID, messageID, err)
	}
	if !owned {
		return ErrNoLabel
	}

	if _, err := s.pool.Exec(ctx, `
		INSERT INTO message_label (message_id, label_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, messageID, labelID); err != nil {
		return fmt.Errorf("label message %d: %w", messageID, err)
	}
	// A message with no thread yet is not an error: the importer threads every
	// message before rules run, and a message outside a thread carries no thread
	// label to keep in step.
	if threadID == nil {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO thread_label (message_thread_id, label_id) VALUES ($1, $2)
		ON CONFLICT DO NOTHING`, *threadID, labelID); err != nil {
		return fmt.Errorf("label thread %d: %w", *threadID, err)
	}
	_, err = s.pool.Exec(ctx, `UPDATE message SET labels_touched_at = now() WHERE id = $1`, messageID)
	if err != nil {
		return fmt.Errorf("mark labels touched on %d: %w", messageID, err)
	}
	return nil
}

// ErrNoLabel means the label is not one this account's user owns.
var ErrNoLabel = errors.New("no such label for this account")

// MailboxOfLabel answers the folder a label stands for on one account.
//
// The reference files a message by label, not by mailbox
// (MailRuleEngine.php, RuleActionExecutor::MOVE_TO_FOLDER): its Label and its
// folder are two views of one row, and label_binding carries the mailbox id. This
// port files by mailbox, so a rule the reference wrote is read through this
// binding rather than refused. A label with no binding stands for no folder here,
// which is ErrNoMailbox: the rule matches, the file action cannot happen.
func (s *Store) MailboxOfLabel(ctx context.Context, accountID, labelID int32) (int32, error) {
	var mailboxID int32
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(mailbox_id, 0) FROM label_binding
		WHERE label_id = $2 AND account_id = $1`, accountID, labelID).Scan(&mailboxID)
	if errors.Is(err, pgx.ErrNoRows) || (err == nil && mailboxID == 0) {
		return 0, ErrNoMailbox
	}
	if err != nil {
		return 0, fmt.Errorf("resolve label %d on account %d: %w", labelID, accountID, err)
	}
	return mailboxID, nil
}

// nullableID is a NULL for the zero id, and the id itself otherwise. account_id on
// mail_rule is NULL when a rule covers every account.
func nullableID(id int32) any {
	if id == 0 {
		return nil
	}
	return id
}
