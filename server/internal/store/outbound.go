package store

import (
	"context"
	"fmt"
)

// What the person changed here and the provider has not been told (#141).
//
// The reference keeps this in two columns on the message row and this port uses
// the same two, because the schema is frozen and because they already mean
// exactly this: "a local write happened and the server has not confirmed it".
// flags_touched_at covers read and starred state, labels_touched_at covers
// where the message sits (a move, a trash, a restore). One marker per question,
// because the two settle separately: a read change is carried by a STORE and a
// move by a MOVE, and one failing must not hide the other.
//
// The marker is set by the person's own writes only — the rule engine and
// Email/set call MarkFlagsPending and MarkMovePending after their local write.
// The importer does not: it copies the server's flags into the row, so marking
// those pending would echo every imported message straight back.
//
// Only an account with an IMAP host is marked. A Gmail or Graph account shares
// these columns in the reference, but nothing in this port writes to those
// providers yet, so a marker there would be work no pass could ever drain and a
// pending count that never reaches zero.

// pendingMarkerQuery is the guard both Mark* methods carry: the account must be
// an IMAP account whose host is known. FULL is what the settings form stores.
const pendingMarkerQuery = `
	FROM account a
	WHERE a.id = m.account_id AND m.id = $2 AND m.account_id = $1
	  AND a.incoming_protocol = 'imap' AND a.imap_host IS NOT NULL AND a.imap_host <> ''`

// MarkFlagsPending records that this message's read or starred state changed
// here and has to be carried to the server by the next write-back pass.
func (s *Store) MarkFlagsPending(ctx context.Context, accountID, messageID int32) error {
	_, err := s.pool.Exec(ctx, `UPDATE message m SET flags_touched_at = now()`+pendingMarkerQuery,
		accountID, messageID)
	if err != nil {
		return fmt.Errorf("mark flags pending on message %d: %w", messageID, err)
	}
	return nil
}

// MarkMovePending records that this message changed folder here and has to be
// moved on the server by the next write-back pass.
func (s *Store) MarkMovePending(ctx context.Context, accountID, messageID int32) error {
	_, err := s.pool.Exec(ctx, `UPDATE message m SET labels_touched_at = now()`+pendingMarkerQuery,
		accountID, messageID)
	if err != nil {
		return fmt.Errorf("mark move pending on message %d: %w", messageID, err)
	}
	return nil
}

// The write-back path an account has, as the sweep names them. They are also what
// cmd/plmail's dial switches on, so the list lives here rather than as string
// literals on both sides of the call.
const (
	ProviderImap  = "imap"
	ProviderGmail = "gmail"
	ProviderGraph = "graph"
	ProviderJmap  = "jmap"
)

// WritebackProvider answers which write-back path an account has, and "" for one
// that has none (#225).
//
// The protocol column alone cannot answer it. The reference models a Gmail and a
// Microsoft account as OAuth2 accounts, so incoming_protocol keeps saying 'imap'
// for a Gmail account that has no IMAP host at all — reading the protocol column
// alone would aim its changes at a socket it does not have. The pair of columns
// that really records the provider is auth_type and oauth_provider, and that is
// what this reads first.
//
// An empty answer is not a failure: POP3 can neither flag nor move a message, so
// an account that speaks it has nothing to carry and the sweep must skip it
// rather than retry a pass that cannot settle a marker.
func (s *Store) WritebackProvider(ctx context.Context, accountID int32) (string, error) {
	var authType, oauthProvider, protocol string
	err := s.pool.QueryRow(ctx, `
		SELECT COALESCE(auth_type, ''), COALESCE(oauth_provider, ''), COALESCE(incoming_protocol, '')
		FROM account WHERE id = $1`, accountID).Scan(&authType, &oauthProvider, &protocol)
	if err != nil {
		return "", fmt.Errorf("read the write-back provider of account %d: %w", accountID, err)
	}
	switch {
	case authType == "oauth2" && oauthProvider == "google":
		return ProviderGmail, nil
	case authType == "oauth2" && oauthProvider == "microsoft":
		return ProviderGraph, nil
	case protocol == "jmap":
		return ProviderJmap, nil
	case protocol == "imap":
		return ProviderImap, nil
	}
	return "", nil
}

// AccountsWithPendingWriteback lists the accounts a sweep has work for (#225).
//
// It reads the two markers rather than a protocol list, so the sweep visits the
// accounts that really owe something and not every account in the install: a
// mailbox nobody has touched costs no dial. A vanished message is left out for the
// same reason the pending queries leave it out — a pass cannot clear a marker on a
// message it does not see, so counting it here would keep the account in the sweep
// forever.
func (s *Store) AccountsWithPendingWriteback(ctx context.Context) ([]int32, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT DISTINCT account_id FROM message
		WHERE (flags_touched_at IS NOT NULL OR labels_touched_at IS NOT NULL)
		  AND vanished_at IS NULL
		ORDER BY account_id`)
	if err != nil {
		return nil, fmt.Errorf("list accounts with pending write-back: %w", err)
	}
	defer rows.Close()

	var out []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// PendingWriteback counts the local changes of one account the provider has not
// confirmed. It is what the screen shows, so it must count the same two markers
// the two pending queries read.
func (s *Store) PendingWriteback(ctx context.Context, accountID int32) (int, error) {
	var n int
	if err := s.pool.QueryRow(ctx, `
		SELECT count(*) FROM message
		WHERE account_id = $1 AND (flags_touched_at IS NOT NULL OR labels_touched_at IS NOT NULL)`,
		accountID).Scan(&n); err != nil {
		return 0, fmt.Errorf("count pending write-back: %w", err)
	}
	return n, nil
}

// FlagChange is one message whose read or starred state is pending: the folder
// and UID the server knows it by, and the state local truth says it must end up
// in.
type FlagChange struct {
	MessageID int32
	MailboxID int32
	UID       uint32
	Seen      bool
	Starred   bool
}

// PendingFlagChanges lists one account's unconfirmed read and starred changes.
func (s *Store) PendingFlagChanges(ctx context.Context, accountID int32) ([]FlagChange, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, l.mailbox_id, l.imap_uid,
		       m.seen_at IS NOT NULL, m.starred_at IS NOT NULL
		FROM message m
		JOIN message_location l ON l.message_id = m.id AND l.imap_uid IS NOT NULL
		WHERE m.account_id = $1 AND m.flags_touched_at IS NOT NULL AND m.vanished_at IS NULL
		ORDER BY m.id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list pending flag changes: %w", err)
	}
	defer rows.Close()

	var out []FlagChange
	for rows.Next() {
		var c FlagChange
		if err := rows.Scan(&c.MessageID, &c.MailboxID, &c.UID, &c.Seen, &c.Starred); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// MoveChange is one message the person filed somewhere else here: where the
// server still holds it, where it has to go, and its UID in the folder it is
// leaving.
type MoveChange struct {
	MessageID int32
	// FromMailboxID and UID are the copy the server holds: message.mailbox_id
	// and message.imap_uid name the folder the row arrived in and the UID the
	// copy has there, which is the only address a STORE or a MOVE can use. The
	// write-back rewrites both to the destination after a successful move, so
	// this stays true for the move after that one.
	FromMailboxID int32
	UID           uint32
	ToMailboxID   int32
}

// PendingMoveChanges lists one account's unconfirmed moves.
//
// The destination is the location row without a UID: MoveMessage writes exactly
// that row, and a UID is only known once the server has answered, so a row with
// imap_uid NULL is the one waiting to be told. A message whose destination is
// the folder it is already in is not pending: MoveMessage keeps one location
// there and there is nothing to carry.
func (s *Store) PendingMoveChanges(ctx context.Context, accountID int32) ([]MoveChange, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT m.id, m.mailbox_id, m.imap_uid, l.mailbox_id
		FROM message m
		JOIN message_location l ON l.message_id = m.id AND l.imap_uid IS NULL
		WHERE m.account_id = $1 AND m.labels_touched_at IS NOT NULL
		  AND m.imap_uid IS NOT NULL AND m.vanished_at IS NULL
		  AND l.mailbox_id <> m.mailbox_id
		ORDER BY m.id, l.id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list pending moves: %w", err)
	}
	defer rows.Close()

	var out []MoveChange
	seen := map[int32]bool{}
	for rows.Next() {
		var c MoveChange
		if err := rows.Scan(&c.MessageID, &c.FromMailboxID, &c.UID, &c.ToMailboxID); err != nil {
			return nil, err
		}
		// One row per message, the first destination row by id: a second row for
		// the same folder cannot happen through MoveMessage, and if one exists
		// the move is still the same move.
		if seen[c.MessageID] {
			continue
		}
		seen[c.MessageID] = true
		out = append(out, c)
	}
	return out, rows.Err()
}

// ProviderFolders answers the path each folder of the account is known by on
// the server, for the folders that exist there.
//
// A folder the person created here exists on no IMAP server — mailbox_write.go
// writes those with is_sync_enabled false on purpose — so a path is the answer
// to "can this change be carried at all". A folder that is not in the map is a
// local one, and the write-back settles the change instead of retrying it
// forever.
func (s *Store) ProviderFolders(ctx context.Context, accountID int32) (map[int32]string, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, full_path FROM mailbox
		WHERE account_id = $1 AND is_sync_enabled AND full_path <> ''
		ORDER BY id`, accountID)
	if err != nil {
		return nil, fmt.Errorf("list provider folders: %w", err)
	}
	defer rows.Close()

	paths := map[int32]string{}
	for rows.Next() {
		var id int32
		var path string
		if err := rows.Scan(&id, &path); err != nil {
			return nil, err
		}
		paths[id] = path
	}
	return paths, rows.Err()
}

// ConfirmFlags settles the read and starred changes the server accepted. The
// caller uses it for a message the provider holds in no folder this install
// knows as well: there is no UID to talk about there, so the same write is what
// clears the marker.
func (s *Store) ConfirmFlags(ctx context.Context, accountID int32, messageIDs []int32) error {
	if len(messageIDs) == 0 {
		return nil
	}
	if _, err := s.pool.Exec(ctx, `
		UPDATE message SET flags_touched_at = NULL
		WHERE account_id = $1 AND id = ANY($2)`, accountID, messageIDs); err != nil {
		return fmt.Errorf("confirm flags: %w", err)
	}
	return nil
}

// SettleMove settles a move the provider will never see: the destination is a
// folder this install created, so the message stays here and nothing retries.
func (s *Store) SettleMove(ctx context.Context, accountID, messageID int32) error {
	if _, err := s.pool.Exec(ctx, `
		UPDATE message SET labels_touched_at = NULL
		WHERE account_id = $1 AND id = $2`, accountID, messageID); err != nil {
		return fmt.Errorf("settle move on message %d: %w", messageID, err)
	}
	return nil
}

// ConfirmMove writes down what the server answered: the copy is in the
// destination folder under newUID, and the row now names that copy as the one
// the server holds.
//
// message.mailbox_id moves with it, which is what makes a second move possible:
// the source of a move is this pair, so leaving it pointing at the folder the
// copy just left would aim the next MOVE at a UID that is no longer there. The
// unique index on (mailbox_id, imap_uid) cannot be violated by the change — the
// UID newUID belongs to this message and this folder, because the server just
// assigned it to the copy.
func (s *Store) ConfirmMove(ctx context.Context, accountID, messageID, fromMailboxID, toMailboxID int32, newUID uint32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin confirm move: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	// The destination row takes the UID the server assigned, and the folder the
	// copy left loses its claim to it: the row that still names that UID would
	// otherwise send the next move to a message that is gone.
	if _, err := tx.Exec(ctx, `
		UPDATE message_location SET imap_uid = $3
		WHERE message_id = $1 AND mailbox_id = $2 AND imap_uid IS NULL`,
		messageID, toMailboxID, newUID); err != nil {
		return fmt.Errorf("name the destination copy: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE message_location SET imap_uid = NULL
		WHERE message_id = $1 AND mailbox_id = $2 AND imap_uid = $3`,
		messageID, fromMailboxID, newUID); err != nil {
		return fmt.Errorf("drop the source uid: %w", err)
	}
	if _, err := tx.Exec(ctx, `
		UPDATE message SET mailbox_id = $3, imap_uid = $4, labels_touched_at = NULL, updated_at = now()
		WHERE account_id = $1 AND id = $2`, accountID, messageID, toMailboxID, newUID); err != nil {
		return fmt.Errorf("confirm move on message %d: %w", messageID, err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit confirm move: %w", err)
	}
	return s.RefreshAccountCounts(ctx, accountID)
}
