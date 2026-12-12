package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// The vacation responder keeps its settings in the account's own settings bag.
//
// The frozen schema has no vacation table: account.settings is jsonb for exactly
// this kind of per-account choice (the reference's Account::$settings, which the
// MailRule docblock cites as the precedent for jsonb), so the responder's values
// ride there under the key "vacation" rather than in a table this port would have
// to create. Nothing else in the port writes that key, and
// SaveVacationSettings sets only it, so a second settings owner cannot drop this
// one.
//
// What the responder has already answered is not stored here. The reply itself is
// a message row, and its own Auto-Submitted header (RFC 3834: "auto-replied", the
// header an autoresponse must carry anyway) is the record that the answer was
// sent. The dedupe is therefore a read of rows the send path had to write, and not
// a second piece of state that can disagree with the mail.

// VacationSettingsKey is the account.settings key the responder owns.
const VacationSettingsKey = "vacation"

// Vacation period bounds, in days. One day is the shortest window that can mean
// "once a day"; ninety is longer than anyone is away, and the column is free text
// in a bag, so the bound is the validator's.
const (
	MinVacationPeriodDays     = 1
	MaxVacationPeriodDays     = 90
	DefaultVacationPeriodDays = 4
)

// VacationSubjectWidth and VacationBodyWidth bound a template a person typed. The
// body lands in message.body_text, which is text, so the bound exists to keep one
// paste from becoming a megabyte sent to every correspondent.
const (
	VacationSubjectWidth = 255
	VacationBodyWidth    = 4000
)

// VacationSettings is what one account's responder is set to.
type VacationSettings struct {
	Enabled bool   `json:"enabled"`
	Subject string `json:"subject"`
	Body    string `json:"body"`
	// PeriodDays is how long the responder stays quiet towards one sender after
	// answering them once.
	PeriodDays int `json:"periodDays"`
	// StartedAt is when the responder was switched on. Mail dated before it is
	// mail that arrived while the person was still here, so the responder leaves
	// it alone (#101): without this, re-importing an old mailbox answers one
	// message per sender for mail that arrived months ago. The store owns the
	// value; a screen that saves the settings again does not move it.
	StartedAt time.Time `json:"startedAt"`
}

// Normalise fills the defaults a stored or posted value leaves out.
func (v VacationSettings) Normalise() VacationSettings {
	if v.PeriodDays == 0 {
		v.PeriodDays = DefaultVacationPeriodDays
	}
	return v
}

// VacationSettingsOf reads one account's responder settings, for a caller that
// holds a session: the account must belong to the person asking.
func (s *Store) VacationSettingsOf(ctx context.Context, userID, accountID int32) (VacationSettings, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(settings->$3, '{}'::jsonb)
		FROM account WHERE id = $1 AND usr_id = $2`,
		accountID, userID, VacationSettingsKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return VacationSettings{}, ErrNoAccountSetting
	}
	if err != nil {
		return VacationSettings{}, fmt.Errorf("read vacation settings of account %d: %w", accountID, err)
	}
	return parseVacationSettings(raw), nil
}

// VacationSettingsForAccount reads the same settings without a session. The
// importer already holds the account a message arrived in and has no person to
// ask, so it uses this one.
func (s *Store) VacationSettingsForAccount(ctx context.Context, accountID int32) (VacationSettings, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(settings->$2, '{}'::jsonb) FROM account WHERE id = $1`,
		accountID, VacationSettingsKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return VacationSettings{}, ErrNoAccountSetting
	}
	if err != nil {
		return VacationSettings{}, fmt.Errorf("read vacation settings of account %d: %w", accountID, err)
	}
	return parseVacationSettings(raw), nil
}

// parseVacationSettings reads the bag's value. A value another writer corrupted is
// the default and not an error: the screen must open so the person can set it
// again, and an import must not stop over a settings row.
func parseVacationSettings(raw []byte) VacationSettings {
	out := VacationSettings{}
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &out); err != nil {
			return VacationSettings{}.Normalise()
		}
	}
	return out.Normalise()
}

// SaveVacationSettings writes one account's responder settings, leaving every
// other key of the bag alone.
//
// StartedAt is the store's, not the caller's: the settings body a screen posts
// carries no start, and a second save while the responder stays on must not move
// the window forward, or a sender answered yesterday would hear from it again.
func (s *Store) SaveVacationSettings(ctx context.Context, userID, accountID int32, v VacationSettings) error {
	previous, err := s.VacationSettingsOf(ctx, userID, accountID)
	if err != nil {
		return err
	}
	v = v.Normalise()
	v.StartedAt = startedAt(previous, v, time.Now())
	body, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal vacation settings: %w", err)
	}
	tag, err := s.pool.Exec(ctx, `
		UPDATE account
		SET settings = jsonb_set(COALESCE(settings, '{}'::jsonb), ARRAY[$3], $4::jsonb, true),
		    updated_at = now()
		WHERE id = $1 AND usr_id = $2`,
		accountID, userID, VacationSettingsKey, body)
	if err != nil {
		return fmt.Errorf("save vacation settings of account %d: %w", accountID, err)
	}
	if tag.RowsAffected() == 0 {
		return ErrNoAccountSetting
	}
	return nil
}

// AccountAddress answers the address an account sends from, which is also the
// address the responder must never answer.
func (s *Store) AccountAddress(ctx context.Context, accountID int32) (string, error) {
	var address string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(NULLIF(email, ''), username) FROM account WHERE id = $1`,
		accountID).Scan(&address)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", ErrNoAccountSetting
	}
	if err != nil {
		return "", fmt.Errorf("read account %d address: %w", accountID, err)
	}
	return address, nil
}

// AutoRepliedToSince reports whether this account already answered one sender
// since a moment, read from the autoreplies themselves.
//
// The marker is Auto-Submitted: a reply the responder queued stores it in
// message.headers (QueueVacationReply below writes it), and a message that carries
// the header is an autoresponse by definition. A reply to somebody else is not this
// sender, so the recipient column is matched too, in either shape the port stores
// it (bare strings from an import, {"address":…} objects from the composer).
func (s *Store) AutoRepliedToSince(ctx context.Context, accountID int32, sender string, since time.Time) (bool, error) {
	var answered bool
	err := s.pool.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1 FROM message m
			WHERE m.account_id = $1
			  AND m.created_at >= $2
			  AND lower(COALESCE(m.headers->>'auto-submitted', '')) IN ('auto-replied', 'auto-generated')
			  AND EXISTS (
				SELECT 1 FROM json_array_elements(COALESCE(m.to_addresses, '[]'::json)) e
				WHERE lower(COALESCE(e->>'address', e #>> '{}')) = lower($3)
			  ))`, accountID, since, sender).Scan(&answered)
	if err != nil {
		return false, fmt.Errorf("read autoreplies of account %d: %w", accountID, err)
	}
	return answered, nil
}

// QueuedReply is the row a vacation reply was written as.
type QueuedReply struct {
	MessageID int32
	// MailboxID is 0 when the account has no Sent folder yet, in which case the
	// reply is a row without a folder: it still goes out, it is just not listed.
	MailboxID int32
}

// QueueVacationReply writes one autoreply as a message row and records the send
// request on it, which is the whole of "send" in this port: the send queue
// (internal/sendqueue) is the only thing that speaks SMTP, and it finds the row
// through submission_send_at.
//
// The subject and the body are the screen's: the caller decides the words, and
// this only writes them. Auto-Submitted is stored because it is both what the wire
// message must carry (RFC 3834) and what tells the next message from this sender
// that it has been answered.
func (s *Store) QueueVacationReply(ctx context.Context, accountID int32, to, subject, body string) (QueuedReply, error) {
	if to == "" {
		return QueuedReply{}, errors.New("a vacation reply needs a recipient")
	}
	recipients, err := json.Marshal([]DraftAddress{{Address: to}})
	if err != nil {
		return QueuedReply{}, fmt.Errorf("marshal vacation reply to: %w", err)
	}

	// The Sent folder is found by role first, the way the reference names it, and
	// by its conventional name second, because an IMAP server that hands out no
	// special-use flag is normal. No Sent folder at all is not a failure: the reply
	// is still queued, it is only not listed anywhere.
	var sentID *int32
	err = s.pool.QueryRow(ctx, `
		SELECT id FROM mailbox
		WHERE account_id = $1
		  AND (special_use IN ('\Sent', '\sent') OR lower(name) IN ('sent', 'sent items', 'sent mail'))
		ORDER BY CASE WHEN special_use IS NOT NULL THEN 0 ELSE 1 END, id
		LIMIT 1`, accountID).Scan(&sentID)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return QueuedReply{}, fmt.Errorf("find sent mailbox of account %d: %w", accountID, err)
	}

	var out QueuedReply
	err = s.pool.QueryRow(ctx, `
		INSERT INTO message (mailbox_id, account_id, imap_uid, subject, from_address, to_addresses,
		                     body_text, preview, preview_key, size, rfc822_size, has_attachments,
		                     flags, cancelled, headers, submission_send_at, created_at, updated_at)
		VALUES ($1, $2, $3, $4,
		        (SELECT COALESCE(NULLIF(email, ''), username) FROM account WHERE id = $2),
		        $5, $6, $7, $8, $9, $9, false,
		        '[]'::json, false, '{"auto-submitted":"auto-replied"}'::json, now(), now(), now())
		RETURNING id`,
		sentID, accountID, nextIMAPUID(ctx, s, sentID), subject, recipients, body,
		previewOf(body), mailparse.PreviewRulesKey, len(body)).Scan(&out.MessageID)
	if err != nil {
		return QueuedReply{}, fmt.Errorf("queue vacation reply: %w", err)
	}
	if sentID != nil {
		out.MailboxID = *sentID
		if err := s.RefreshMailboxCounts(ctx, out.MailboxID); err != nil {
			return out, err
		}
	}
	return out, nil
}

// startedAt decides the window the responder answers in. Switching it on opens
// one, leaving it on keeps the one already open, and switching it off closes it,
// so turning it on again tomorrow does not answer what arrived in between.
//
// The moment is cut to the second because a message's own Date carries seconds and
// nothing finer: truncated, a message written in the same second the responder was
// switched on counts as new instead of being lost to a rounding rule nobody can
// see.
func startedAt(previous, next VacationSettings, now time.Time) time.Time {
	if !next.Enabled {
		return time.Time{}
	}
	if previous.Enabled && !previous.StartedAt.IsZero() {
		return previous.StartedAt
	}
	return now.Truncate(time.Second)
}

// nextIMAPUID is the number a local row needs in a mailbox that has a server.
// (mailbox_id, imap_uid) is unique, so a row written here takes the next number
// the way a draft does (draft.go:89-92); with no folder there is no number, and the
// column stays NULL.
func nextIMAPUID(ctx context.Context, s *Store, mailboxID *int32) any {
	if mailboxID == nil {
		return nil
	}
	var next int32
	if err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(MAX(imap_uid), 0) + 1 FROM message WHERE mailbox_id = $1`,
		*mailboxID).Scan(&next); err != nil {
		return nil
	}
	return next
}
