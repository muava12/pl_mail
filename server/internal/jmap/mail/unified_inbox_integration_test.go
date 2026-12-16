//go:build integration

package mail

import (
	"context"
	"fmt"
	"testing"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/store"
)

// A reader with two mail accounts (#218): their unread counters stay each
// account's own, and the sidebar's Inbox lists both.
//
// The rows are the frozen schema's: the counters live on the mailbox rows, and
// the group is a unified_inbox row with one assignment per account. Nothing here
// is a stub, so a broken rule shows up as a wrong number or an account in the
// wrong group.

// secondSearchAccount adds another account to the fixture's user and answers its
// id with its own INBOX row.
func secondSearchAccount(t *testing.T, s *store.Store, first int32) (accountID, mailboxID int32) {
	t.Helper()
	ctx := context.Background()

	var userID int32
	if err := s.DB().QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, first).Scan(&userID); err != nil {
		t.Fatalf("user of account %d: %v", first, err)
	}
	email := fmt.Sprintf("second-search-%d@plmail.test", time.Now().UnixNano())

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, false, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert second account: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = s.DB().Exec(ctx, `DELETE FROM message WHERE account_id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM mailbox WHERE account_id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM unified_inbox_account WHERE account_id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM account WHERE id = $1`, accountID)
	})

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', 1, true, true, now(), now(), $1)
		RETURNING id`, accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert the second account's INBOX: %v", err)
	}
	return accountID, mailboxID
}

// unreadMail lands n unread messages in one mailbox and recomputes its counters,
// which is what the importer does after a page.
func unreadMail(t *testing.T, s *store.Store, accountID, mailboxID int32, n int) {
	t.Helper()
	ctx := context.Background()

	for i := 0; i < n; i++ {
		var messageID int32
		if err := s.DB().QueryRow(ctx, `
			INSERT INTO message (mailbox_id, account_id, imap_uid, subject, from_address,
			                     to_addresses, received_at, body_text, flags, cancelled,
			                     has_attachments, created_at, updated_at)
			VALUES ($1, $2, $3, 'unread', 'sender@example.test', '[]'::json, now(),
			        'body', '[]'::json, false, false, now(), now())
			RETURNING id`,
			mailboxID, accountID, 1000+i).Scan(&messageID); err != nil {
			t.Fatalf("insert message on account %d: %v", accountID, err)
		}
		// The counters are counted from folder membership, not from
		// message.mailbox_id, so a stored message is a location row.
		if _, err := s.DB().Exec(ctx, `
			INSERT INTO message_location (message_id, mailbox_id, imap_uid) VALUES ($1, $2, $3)`,
			messageID, mailboxID, 1000+i); err != nil {
			t.Fatalf("file message %d on account %d: %v", messageID, accountID, err)
		}
	}
	if err := s.RefreshMailboxCounts(ctx, mailboxID); err != nil {
		t.Fatalf("refresh counts of mailbox %d: %v", mailboxID, err)
	}
}

// unreadOf is one mailbox's stored unread counter, read from Mailbox/get.
func unreadOf(t *testing.T, answer map[string]any, mailboxID int32) float64 {
	t.Helper()
	list, _ := answer["list"].([]any)
	for _, entry := range list {
		row, _ := entry.(map[string]any)
		if row["id"] == itoa(mailboxID) {
			count, _ := row["unreadEmails"].(float64)
			return count
		}
	}
	t.Fatalf("mailbox %d is not in the answer: %v", mailboxID, answer["list"])
	return 0
}

// TestTwoAccountsKeepTheirOwnUnreadCountersAndShareOneInbox: three unread
// messages in one account, one in the other, and the sidebar's Inbox naming both
// accounts while each counter says its own number.
func TestTwoAccountsKeepTheirOwnUnreadCountersAndShareOneInbox(t *testing.T) {
	h, s, first, firstInbox := mailboxFixture(t)
	t.Cleanup(func() {
		// The groups are the reader's, so they outlive the accounts: remove them
		// with the user they belong to, which the fixture deletes.
		ctx := context.Background()
		var userID int32
		_ = s.DB().QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, first).Scan(&userID)
		if userID == 0 {
			return
		}
		_, _ = s.DB().Exec(ctx, `DELETE FROM unified_inbox_account a USING unified_inbox i
			WHERE a.inbox_id = i.id AND i.usr_id = $1`, userID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM unified_inbox WHERE usr_id = $1`, userID)
	})
	second, secondInbox := secondSearchAccount(t, s, first)

	unreadMail(t, s, first, firstInbox, 3)
	unreadMail(t, s, second, secondInbox, 1)

	h.AccountList = []jmapserver.Account{
		{ID: jmap.ID(fmt.Sprint(first)), Name: "first@plmail.test"},
		{ID: jmap.ID(fmt.Sprint(second)), Name: "second@plmail.test"},
	}

	// Each account answers its own counters, and nothing of the other account's.
	firstBoxes := call(t, h, "Mailbox/get", map[string]any{"accountId": itoa(first)})
	if got := unreadOf(t, firstBoxes, firstInbox); got != 3 {
		t.Fatalf("first account unread = %v, want 3", got)
	}
	secondBoxes := call(t, h, "Mailbox/get", map[string]any{"accountId": itoa(second)})
	if got := unreadOf(t, secondBoxes, secondInbox); got != 1 {
		t.Fatalf("second account unread = %v, want 1", got)
	}
	if _, present := findMailbox(secondBoxes, firstInbox); present {
		t.Fatalf("the second account's Mailbox/get lists mailbox %d of the first account", firstInbox)
	}

	// The sidebar's groups come from the reader, not from the account the call
	// named: both calls answer the same list, and the first group holds both
	// accounts, because neither was put anywhere.
	groups := call(t, h, "UnifiedInbox/get", map[string]any{"accountId": itoa(first)})
	list, _ := groups["list"].([]any)
	if len(list) == 0 {
		t.Fatalf("no unified inbox answered: %v", groups)
	}
	own := firstGroup(t, groups)
	accounts, _ := own["accountIds"].([]any)
	if len(accounts) != 2 {
		t.Fatalf("the Inbox lists %v, want both accounts", own["accountIds"])
	}
	if accounts[0] != itoa(first) || accounts[1] != itoa(second) {
		t.Fatalf("the Inbox lists %v, want %s then %s, the primary first", accounts, itoa(first), itoa(second))
	}
	if own["icon"] != store.UnifiedInboxIconInbox {
		t.Errorf("icon = %v, want %q", own["icon"], store.UnifiedInboxIconInbox)
	}
	if own["isOther"] != false {
		t.Errorf("isOther = %v, want false", own["isOther"])
	}

	// The same groups answer for the second account: they belong to the reader.
	fromSecond := call(t, h, "UnifiedInbox/get", map[string]any{"accountId": itoa(second)})
	if got, _ := firstGroup(t, fromSecond)["id"]; got != own["id"] {
		t.Fatalf("the second account answered a different first group: %v against %v", got, own["id"])
	}

	// Moving the second account into Other takes it out of the Inbox and leaves
	// the first account there, which is what the settings screen writes.
	var otherID int32
	if err := s.DB().QueryRow(context.Background(),
		`SELECT id FROM unified_inbox WHERE usr_id = (SELECT usr_id FROM account WHERE id = $1) AND is_other`,
		first).Scan(&otherID); err != nil {
		t.Fatalf("other group: %v", err)
	}
	var userID int32
	if err := s.DB().QueryRow(context.Background(), `SELECT usr_id FROM account WHERE id = $1`, first).Scan(&userID); err != nil {
		t.Fatalf("user: %v", err)
	}
	if err := s.PutAccountInUnifiedInbox(context.Background(), userID, second, otherID); err != nil {
		t.Fatalf("move the second account to Other: %v", err)
	}

	after := call(t, h, "UnifiedInbox/get", map[string]any{"accountId": itoa(first)})
	if got, _ := firstGroup(t, after)["accountIds"].([]any); len(got) != 1 || got[0] != itoa(first) {
		t.Fatalf("the Inbox lists %v after the move, want the first account only", got)
	}
	otherGroup, ok := findGroup(t, after, itoa(otherID))
	if !ok {
		t.Fatalf("Other is gone from the answer: %v", after["list"])
	}
	if got, _ := otherGroup["accountIds"].([]any); len(got) != 1 || got[0] != itoa(second) {
		t.Fatalf("Other lists %v, want the second account", got)
	}
}

// firstGroup is the first group that is not Other, the one the sidebar's Inbox is.
func firstGroup(t *testing.T, answer map[string]any) map[string]any {
	t.Helper()
	list, _ := answer["list"].([]any)
	for _, entry := range list {
		row, _ := entry.(map[string]any)
		if row["isOther"] == false {
			return row
		}
	}
	t.Fatalf("no group of the reader's own in %v", answer["list"])
	return nil
}

// findGroup answers one group by id.
func findGroup(t *testing.T, answer map[string]any, id string) (map[string]any, bool) {
	t.Helper()
	list, _ := answer["list"].([]any)
	for _, entry := range list {
		row, _ := entry.(map[string]any)
		if row["id"] == id {
			return row, true
		}
	}
	return nil, false
}

// findMailbox answers one mailbox row by id, for the "nothing of the other
// account's" assertion.
func findMailbox(answer map[string]any, id int32) (map[string]any, bool) {
	list, _ := answer["list"].([]any)
	for _, entry := range list {
		row, _ := entry.(map[string]any)
		if row["id"] == itoa(id) {
			return row, true
		}
	}
	return nil, false
}
