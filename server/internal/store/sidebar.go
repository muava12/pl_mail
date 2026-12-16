package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"
)

// The sidebar's account list keeps which accounts are expanded in the person's own
// row, under the key the reference already uses (User::SETTING_SIDEBAR_ACCOUNT in
// the PHP tree is 'sidebar.expanded_account'). Nothing in the frozen schema moves
// for this: `user.settings` is a jsonb column that already holds the reference's
// per-person preferences, and a database written by either app reads the same in
// both.
//
// The stored value is one int or a list of ints. The reference accepts both — it
// writes a bare int for a person who has expanded one account and a list for more
// — so both are read here, and what is written back is always a list.
const SidebarAccountKey = "sidebar.expanded_account"

// ExpandedSidebarAccounts reads the accounts this person has expanded, in the
// order they were stored. A value that is not an int or a list of ints reads as
// none: a bag written by an older version, or by hand, is not a fault of the page
// that draws the sidebar.
func (s *Store) ExpandedSidebarAccounts(ctx context.Context, userID int32) ([]int32, error) {
	var raw []byte
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(settings -> $2, 'null'::jsonb) FROM "user" WHERE id = $1`,
		userID, SidebarAccountKey).Scan(&raw)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read expanded accounts of user %d: %w", userID, err)
	}
	return expandedFromJSON(raw), nil
}

// expandedFromJSON reads the stored value: a number, an array of numbers, or
// something else that means nothing is expanded. Duplicates are dropped, because
// the reference writes a set and a list with the same account twice would draw
// one account's folders under two rows.
func expandedFromJSON(raw []byte) []int32 {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil
	}
	ids := make([]int32, 0, 2)
	seen := make(map[int32]bool, 2)
	add := func(id int32) {
		if id <= 0 || seen[id] {
			return
		}
		seen[id] = true
		ids = append(ids, id)
	}
	switch typed := value.(type) {
	case float64:
		add(int32(typed))
	case []any:
		for _, entry := range typed {
			if number, ok := entry.(float64); ok {
				add(int32(number))
			}
		}
	}
	return ids
}

// SetSidebarAccountExpanded opens or closes one account's folder list and leaves
// every other account as it was, which is the reference's
// User::setAccountExpanded. The read and the write are one statement, so two
// browser tabs toggling two accounts cannot lose each other's change.
//
// An empty set removes the key rather than storing an empty list: the reference
// stores null for it, and a person who has expanded nothing then reads as having
// no preference instead of as having read a list.
func (s *Store) SetSidebarAccountExpanded(ctx context.Context, userID, accountID int32, expanded bool) error {
	_, err := s.pool.Exec(ctx, `
		WITH current AS (
			SELECT CASE
				WHEN jsonb_typeof(settings -> $2) = 'array' THEN ARRAY(
					SELECT (entry #>> '{}')::int FROM jsonb_array_elements(settings -> $2) AS entry
					WHERE (entry #>> '{}') ~ '^[0-9]+$')
				WHEN jsonb_typeof(settings -> $2) = 'number' THEN ARRAY[(settings ->> $2)::int]
				ELSE ARRAY[]::int[]
			END AS ids
			FROM "user" WHERE id = $1
		), next AS (
			SELECT CASE
				WHEN $4::bool THEN (SELECT ARRAY(SELECT DISTINCT unnest(ids || $3::int)))
				ELSE (SELECT ARRAY(SELECT unnest(ids) EXCEPT SELECT $3::int))
			END AS ids
			FROM current
		)
		UPDATE "user" SET settings = CASE
				WHEN cardinality(next.ids) = 0
					THEN COALESCE("user".settings, '{}'::jsonb) - $2
				ELSE jsonb_set(COALESCE("user".settings, '{}'::jsonb), ARRAY[$2], to_jsonb(next.ids), true)
			END
		FROM next WHERE "user".id = $1`, userID, SidebarAccountKey, accountID, expanded)
	if err != nil {
		return fmt.Errorf("store expanded account %d for user %d: %w", accountID, userID, err)
	}
	return nil
}
