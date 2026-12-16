//go:build integration

package store

import (
	"context"
	"encoding/json"
	"testing"
)

// These prove the two statements behind the sidebar's ACCOUNTS section (#246)
// against the frozen schema: the expanded set lives in `user.settings` under the
// key the reference uses, is written as a list whatever shape it arrived in, and
// means "nothing expanded" when the key is gone.

// sidebarUser makes one person for a test, with the settings bag it was given.
func sidebarUser(t *testing.T, s *Store, settings string) int32 {
	t.Helper()
	ctx := context.Background()
	var userID int32
	err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at, settings)
		VALUES ($1, '["ROLE_USER"]'::json, 'argon2id-placeholder', 'Sidebar', 'Owner', now(), now(), $2::jsonb)
		RETURNING id`, fixtureEmail("store-sidebar"), settings).Scan(&userID)
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)
	return userID
}

// storedSettings reads the person's settings bag back as JSON.
func storedSettings(t *testing.T, s *Store, userID int32) map[string]any {
	t.Helper()
	var raw []byte
	if err := s.pool.QueryRow(context.Background(),
		`SELECT settings FROM "user" WHERE id = $1`, userID).Scan(&raw); err != nil {
		t.Fatalf("read settings: %v", err)
	}
	var bag map[string]any
	if err := json.Unmarshal(raw, &bag); err != nil {
		t.Fatalf("settings is not an object: %v (%s)", err, raw)
	}
	return bag
}

// A person who has expanded nothing reads as nothing, whether the key is absent,
// null, an empty list or a bag written by hand.
func TestExpandedSidebarAccountsReadsEveryShapeOfNothing(t *testing.T) {
	for _, settings := range []string{`{}`, `{"sidebar.expanded_account": null}`, `{"sidebar.expanded_account": []}`} {
		t.Run(settings, func(t *testing.T) {
			s := openTestStore(t)
			userID := sidebarUser(t, s, settings)

			ids, err := s.ExpandedSidebarAccounts(context.Background(), userID)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if len(ids) != 0 {
				t.Fatalf("%v, want nothing expanded", ids)
			}
		})
	}
}

// The reference writes a bare int for one expanded account and a list for several.
// Both are read, and the same account twice is one row.
func TestExpandedSidebarAccountsReadsAnIntAndAList(t *testing.T) {
	cases := []struct {
		settings string
		want     []int32
	}{
		{settings: `{"sidebar.expanded_account": 42}`, want: []int32{42}},
		{settings: `{"sidebar.expanded_account": [4, 42]}`, want: []int32{4, 42}},
		{settings: `{"sidebar.expanded_account": [42, 42]}`, want: []int32{42}},
		{settings: `{"sidebar.expanded_account": [42, "x", null]}`, want: []int32{42}},
		{settings: `{"sidebar.expanded_account": "nonsense"}`, want: nil},
	}
	for _, test := range cases {
		t.Run(test.settings, func(t *testing.T) {
			s := openTestStore(t)
			userID := sidebarUser(t, s, test.settings)

			ids, err := s.ExpandedSidebarAccounts(context.Background(), userID)
			if err != nil {
				t.Fatalf("read: %v", err)
			}
			if len(ids) != len(test.want) {
				t.Fatalf("%v, want %v", ids, test.want)
			}
			for index, id := range test.want {
				if ids[index] != id {
					t.Fatalf("%v, want %v", ids, test.want)
				}
			}
		})
	}
}

// Opening one account leaves the others open, closing one leaves the others open,
// and the shape written back is always a list. The key goes away when the last
// account closes, which is the reference's null.
func TestSetSidebarAccountExpandedOpensAndClosesOneAtATime(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID := sidebarUser(t, s, `{}`)

	if err := s.SetSidebarAccountExpanded(ctx, userID, 4, true); err != nil {
		t.Fatalf("open 4: %v", err)
	}
	if err := s.SetSidebarAccountExpanded(ctx, userID, 42, true); err != nil {
		t.Fatalf("open 42: %v", err)
	}
	ids, err := s.ExpandedSidebarAccounts(ctx, userID)
	if err != nil {
		t.Fatalf("read: %v", err)
	}
	if len(ids) != 2 {
		t.Fatalf("%v, want both accounts open", ids)
	}

	// Opening an account that is already open is not two rows, and does not close
	// the other one: the chevron is pressed twice on a stale page.
	if err := s.SetSidebarAccountExpanded(ctx, userID, 42, true); err != nil {
		t.Fatalf("open 42 again: %v", err)
	}
	if ids, err = s.ExpandedSidebarAccounts(ctx, userID); err != nil || len(ids) != 2 {
		t.Fatalf("%v (%v), want both accounts open once", ids, err)
	}

	if err := s.SetSidebarAccountExpanded(ctx, userID, 4, false); err != nil {
		t.Fatalf("close 4: %v", err)
	}
	if ids, err = s.ExpandedSidebarAccounts(ctx, userID); err != nil || len(ids) != 1 || ids[0] != 42 {
		t.Fatalf("%v (%v), want only 42 open", ids, err)
	}

	if err := s.SetSidebarAccountExpanded(ctx, userID, 42, false); err != nil {
		t.Fatalf("close 42: %v", err)
	}
	if ids, err = s.ExpandedSidebarAccounts(ctx, userID); err != nil || len(ids) != 0 {
		t.Fatalf("%v (%v), want nothing open", ids, err)
	}
	if _, present := storedSettings(t, s, userID)[SidebarAccountKey]; present {
		t.Fatalf("the key is still stored after the last account closed: %s", storedSettings(t, s, userID))
	}
}

// The value is written where the reference keeps it, and nothing else in the bag
// moves: the same column holds the person's other preferences.
func TestSetSidebarAccountExpandedKeepsTheRestOfTheBag(t *testing.T) {
	ctx := context.Background()
	s := openTestStore(t)
	userID := sidebarUser(t, s, `{"totp.last_step": 7, "sidebar.expanded_account": 4}`)

	if err := s.SetSidebarAccountExpanded(ctx, userID, 42, true); err != nil {
		t.Fatalf("open 42: %v", err)
	}

	bag := storedSettings(t, s, userID)
	if bag["totp.last_step"].(float64) != 7 {
		t.Fatalf("another preference was lost: %v", bag)
	}
	list, ok := bag[SidebarAccountKey].([]any)
	if !ok || len(list) != 2 {
		t.Fatalf("%s is %v, want both accounts as a list", SidebarAccountKey, bag[SidebarAccountKey])
	}
}
