package store

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// The reader's sidebar groups (#265, #218): which accounts one "Inbox" row lists.
//
// The frozen tables are the reference's (schema.sql:3077-3097): `unified_inbox`
// is the group, `unified_inbox_account` says which accounts were put in one. The
// port reads and writes the same rows, so a sidebar arranged in the PHP app is
// the sidebar the Go app draws, and the other way round.
//
// The rules below are the reference's, and they are the reason this is one
// method rather than a query at each call site:
//
//   - A reader always has one group of their own and exactly one Other. The two
//     starting rows are made on the first read, which is why nothing has to
//     remember to make them when a user is created.
//   - An account that was never put anywhere is in the reader's FIRST group that
//     is not Other. A new account turns up there, and so does every account of
//     somebody who never opened the settings.
//   - An account in a group of the reader's own is not in Other, whatever an
//     older assignment row says.

// UnifiedInbox is one sidebar group as the JMAP object and the sidebar read it.
type UnifiedInbox struct {
	ID   int32
	Name *string // nil is the client's own word for it: "Inbox"
	Icon string
	// IsOther is the catch-all: the accounts the reader took out of their groups.
	IsOther bool
	// AccountIDs are the accounts whose Inbox this group lists, in the reader's
	// settings order.
	AccountIDs []int32
}

// The icons the two starting rows wear, from the reference's closed set
// (App\Domain\Enum\Mail\UnifiedInboxIcon): the first group is an inbox, and
// Other is a stack of them.
const (
	UnifiedInboxIconInbox   = "inbox"
	UnifiedInboxIconStacked = "boxes-stacked"
)

// ErrNoUnifiedInbox means the id names no group of this reader.
var ErrNoUnifiedInbox = errors.New("no such unified inbox for this user")

// UnifiedInboxes lists the reader's groups in sidebar order, making the starting
// rows when the reader has none. It answers the groups and their accounts
// together, because a group without its accounts is a row the sidebar cannot
// draw.
func (s *Store) UnifiedInboxes(ctx context.Context, userID int32) ([]UnifiedInbox, error) {
	if err := s.ensureStartingInboxes(ctx, userID); err != nil {
		return nil, err
	}

	rows, err := s.pool.Query(ctx, `
		SELECT id, name, icon, is_other
		FROM unified_inbox
		WHERE usr_id = $1
		ORDER BY "position", id`, userID)
	if err != nil {
		return nil, fmt.Errorf("list unified inboxes of user %d: %w", userID, err)
	}
	defer rows.Close()

	var groups []UnifiedInbox
	for rows.Next() {
		var group UnifiedInbox
		if err := rows.Scan(&group.ID, &group.Name, &group.Icon, &group.IsOther); err != nil {
			return nil, err
		}
		groups = append(groups, group)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	accounts, err := s.accountIDsInSettingsOrder(ctx, userID)
	if err != nil {
		return nil, err
	}
	assigned, err := s.unifiedInboxAssignments(ctx, userID)
	if err != nil {
		return nil, err
	}

	first := int32(0)
	var other int32
	for _, group := range groups {
		if first == 0 && !group.IsOther {
			first = group.ID
		}
		if group.IsOther {
			other = group.ID
		}
	}

	member := make(map[int32][]int32, len(groups))
	for _, accountID := range accounts {
		groups := assigned[accountID]
		// Other is the rest: an account in one of the reader's own groups is not
		// in it, whatever a row written earlier says.
		if len(groups) > 1 {
			kept := make([]int32, 0, len(groups))
			for _, id := range groups {
				if id != other {
					kept = append(kept, id)
				}
			}
			if len(kept) > 0 {
				groups = kept
			}
		}
		if len(groups) == 0 {
			// Never put anywhere: the reader's first group holds it, which is
			// what makes both accounts of a two-account reader show up in one
			// Inbox without anybody arranging anything.
			groups = []int32{first}
		}
		for _, id := range groups {
			member[id] = append(member[id], accountID)
		}
	}

	for index := range groups {
		groups[index].AccountIDs = member[groups[index].ID]
	}
	return groups, nil
}

// UnifiedInboxByID answers one of the reader's groups, or ErrNoUnifiedInbox for
// an id that is somebody else's and one that was never there.
func (s *Store) UnifiedInboxByID(ctx context.Context, userID, id int32) (UnifiedInbox, error) {
	groups, err := s.UnifiedInboxes(ctx, userID)
	if err != nil {
		return UnifiedInbox{}, err
	}
	for _, group := range groups {
		if group.ID == id {
			return group, nil
		}
	}
	return UnifiedInbox{}, fmt.Errorf("unified inbox %d of user %d: %w", id, userID, ErrNoUnifiedInbox)
}

// ensureStartingInboxes makes the one group of the reader's own and the one Other
// that every reader has, and answers nothing. It runs inside one transaction so
// two requests that arrive together cannot make two of each.
func (s *Store) ensureStartingInboxes(ctx context.Context, userID int32) error {
	tx, err := s.pool.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin starting unified inboxes: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()

	var own, other bool
	if err := tx.QueryRow(ctx, `
		SELECT count(*) FILTER (WHERE NOT is_other) > 0, count(*) FILTER (WHERE is_other) > 0
		FROM unified_inbox WHERE usr_id = $1`, userID).Scan(&own, &other); err != nil {
		return fmt.Errorf("read unified inboxes of user %d: %w", userID, err)
	}

	if !own {
		// The first group sits above everything: the reference's -1 makes room
		// for a group the reader later drags to the top.
		if _, err := tx.Exec(ctx, `
			INSERT INTO unified_inbox (name, icon, "position", is_other, created_at, updated_at, usr_id)
			VALUES (NULL, $1, -1, false, now(), now(), $2)`,
			UnifiedInboxIconInbox, userID); err != nil {
			return fmt.Errorf("make the first unified inbox of user %d: %w", userID, err)
		}
	}
	if !other {
		if _, err := tx.Exec(ctx, `
			INSERT INTO unified_inbox (name, icon, "position", is_other, created_at, updated_at, usr_id)
			VALUES (NULL, $1, (SELECT count(*) + 1 FROM unified_inbox WHERE usr_id = $2), true, now(), now(), $2)`,
			UnifiedInboxIconStacked, userID); err != nil {
			return fmt.Errorf("make the Other unified inbox of user %d: %w", userID, err)
		}
	}
	return tx.Commit(ctx)
}

// accountIDsInSettingsOrder is the reader's accounts, primary first: the order the
// sidebar lists the accounts of a group in.
func (s *Store) accountIDsInSettingsOrder(ctx context.Context, userID int32) ([]int32, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id FROM account WHERE usr_id = $1 ORDER BY is_primary DESC, sort_order, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("accounts of user %d: %w", userID, err)
	}
	defer rows.Close()

	out := []int32{}
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// unifiedInboxAssignments reads the rows the settings screen writes: account id
// to the groups it was put in.
func (s *Store) unifiedInboxAssignments(ctx context.Context, userID int32) (map[int32][]int32, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT a.account_id, a.inbox_id
		FROM unified_inbox_account a
		JOIN unified_inbox i ON i.id = a.inbox_id
		JOIN account acc ON acc.id = a.account_id
		WHERE i.usr_id = $1 AND acc.usr_id = $1
		ORDER BY a.inbox_id`, userID)
	if err != nil {
		return nil, fmt.Errorf("unified inbox assignments of user %d: %w", userID, err)
	}
	defer rows.Close()

	out := map[int32][]int32{}
	for rows.Next() {
		var accountID, inboxID int32
		if err := rows.Scan(&accountID, &inboxID); err != nil {
			return nil, err
		}
		out[accountID] = append(out[accountID], inboxID)
	}
	return out, rows.Err()
}

// PutAccountInUnifiedInbox moves one account into one group, replacing any group
// of the reader's own it was in. Other is not replaced by this: putting an account
// in a group is exactly how it leaves Other.
func (s *Store) PutAccountInUnifiedInbox(ctx context.Context, userID, accountID, inboxID int32) error {
	if _, err := s.UnifiedInboxByID(ctx, userID, inboxID); err != nil {
		return err
	}
	if err := s.ownsAccount(ctx, userID, accountID); err != nil {
		return err
	}

	_, err := s.pool.Exec(ctx, `
		DELETE FROM unified_inbox_account a
		USING unified_inbox i
		WHERE a.inbox_id = i.id AND i.usr_id = $1 AND a.account_id = $2`, userID, accountID)
	if err != nil {
		return fmt.Errorf("clear unified inbox of account %d: %w", accountID, err)
	}
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO unified_inbox_account (inbox_id, account_id) VALUES ($1, $2)`,
		inboxID, accountID); err != nil {
		return fmt.Errorf("put account %d in unified inbox %d: %w", accountID, inboxID, err)
	}
	return nil
}

// ownsAccount refuses an id that is not this person's account.
func (s *Store) ownsAccount(ctx context.Context, userID, accountID int32) error {
	var owned bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM account WHERE id = $1 AND usr_id = $2)`,
		accountID, userID).Scan(&owned)
	if errors.Is(err, pgx.ErrNoRows) {
		owned = false
	} else if err != nil {
		return fmt.Errorf("account %d of user %d: %w", accountID, userID, err)
	}
	if !owned {
		return fmt.Errorf("account %d of user %d: %w", accountID, userID, ErrNoSuchAccount)
	}
	return nil
}
