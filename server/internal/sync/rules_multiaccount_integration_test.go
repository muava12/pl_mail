//go:build integration

package sync

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
)

// A rule belongs to the account it was written on (#218).
//
// mail_rule.account_id is the schema's own answer to "global or per account", and
// it says per account: NULL covers every account, an id covers that one. This
// proves the second half on two real mailboxes whose mail is filtered in the same
// run, because the failure it guards against is silent — a rule that reads
// another account's mail files it, and the person finds out by missing a message.

// secondAccountFor adds another mail account to the fixture's user, with its own
// INBOX and Trash, and answers the two row ids.
func secondAccountFor(t *testing.T, s *store.Store, f ruleFixture) (accountID, inboxID int32) {
	t.Helper()
	ctx := context.Background()
	address := fmt.Sprintf("second-%d@plmail.test", time.Now().UnixNano())

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id,
		                     is_primary, graph_delta_links, incoming_protocol, smtp_host, smtp_port)
		VALUES ($1, $1, 'password', now(), now(), $2, false, '{}', 'imap', 'smtp.example.test', 587)
		RETURNING id`, address, f.userID).Scan(&accountID); err != nil {
		t.Fatalf("insert second account: %v", err)
	}
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = s.DB().Exec(ctx, `DELETE FROM message WHERE account_id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM mailbox WHERE account_id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM account WHERE id = $1`, accountID)
	})

	mk := func(name, path, specialUse string) int32 {
		var id int32
		if err := s.DB().QueryRow(ctx, `
			INSERT INTO mailbox (name, full_path, special_use, uid_validity, is_sync_enabled,
			                     is_idle_enabled, created_at, updated_at, account_id)
			VALUES ($1, $2, $3, 99, true, true, now(), now(), $4) RETURNING id`,
			name, path, specialUse, accountID).Scan(&id); err != nil {
			t.Fatalf("insert mailbox %q of the second account: %v", name, err)
		}
		return id
	}
	inboxID = mk("INBOX", "INBOX", "\\Inbox")
	_ = mk("Trash", "Trash", "\\Trash")
	return accountID, inboxID
}

// inboxMessageIDs is the messages filed in one mailbox, oldest id first.
func inboxMessageIDs(t *testing.T, s *store.Store, mailboxID int32) []int32 {
	t.Helper()
	rows, err := s.DB().Query(context.Background(), `
		SELECT message_id FROM message_location WHERE mailbox_id = $1 ORDER BY message_id`, mailboxID)
	if err != nil {
		t.Fatalf("read messages of mailbox %d: %v", mailboxID, err)
	}
	defer rows.Close()

	out := []int32{}
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan message id: %v", err)
		}
		out = append(out, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("read messages of mailbox %d: %v", mailboxID, err)
	}
	return out
}

// TestARuleOfOneAccountLeavesTheOtherAccountAlone: the same sender reaches both
// mailboxes, the rule was written on the first, and only the first mailbox is
// sorted by it.
func TestARuleOfOneAccountLeavesTheOtherAccountAlone(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)
	_, secondInbox := secondAccountFor(t, s, f)

	if _, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID:  f.accountID,
		Name:       "File the newsletters of the first mailbox",
		Conditions: []byte(`{"from":"noise@example.test"}`),
		Actions:    []byte(`[{"type":"trash"}]`),
		IsEnabled:  true,
	}); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	// The same two messages arrive on both accounts. Each account's import reads
	// its own mailbox, which is what "its own worker" means.
	first := &Importer{Store: s, Source: newScriptedSource(
		message(1, "Noise <noise@example.test>", "Weekly promo"),
		message(2, "Bob <bob@example.test>", "Real question"),
	), PageSize: 2}
	if err := first.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import the first account: %v", err)
	}
	more := &Importer{Store: s, Source: newScriptedSource(
		message(1, "Noise <noise@example.test>", "Weekly promo"),
		message(2, "Bob <bob@example.test>", "Real question"),
	), PageSize: 2}
	if err := more.Run(ctx, secondInbox); err != nil {
		t.Fatalf("import the second account: %v", err)
	}

	// The first account's noise is in its trash, and its inbox keeps one message.
	trash := trashMailboxID(t, s, f.accountID)
	if got := len(inboxMessageIDs(t, s, trash)); got != 1 {
		t.Fatalf("the first account's trash holds %d messages, want the one that matched", got)
	}
	if got := len(inboxMessageIDs(t, s, f.inboxID)); got != 1 {
		t.Fatalf("the first account's inbox holds %d messages after the rule, want 1", got)
	}

	// The second account is untouched: both of its messages are still there, and
	// none of them is filed anywhere else.
	if got := len(inboxMessageIDs(t, s, secondInbox)); got != 2 {
		t.Fatalf("the second account's inbox holds %d messages, want both: a rule of account %d moved them",
			got, f.accountID)
	}
	for _, id := range inboxMessageIDs(t, s, secondInbox) {
		if locations := locations(t, s, id); len(locations) != 1 {
			t.Fatalf("message %d of the second account is filed in %v, want only its inbox", id, locations)
		}
	}
}

// TestRulesForAccountLeavesOutTheOtherAccountsRule is the same claim one layer
// down, where the import asks: the query the engine runs must not hand account B
// the rule written on account A, and must hand every account the one with no
// account at all.
func TestRulesForAccountLeavesOutTheOtherAccountsRule(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)
	second, _ := secondAccountFor(t, s, f)

	own, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID:  f.accountID,
		Name:       "Only the first mailbox",
		Conditions: []byte(`{"from":"one@example.test"}`),
		Actions:    []byte(`[{"type":"trash"}]`),
		IsEnabled:  true,
	})
	if err != nil {
		t.Fatalf("create the first account's rule: %v", err)
	}
	every, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID:  0,
		Name:       "Every mailbox",
		Conditions: []byte(`{"from":"two@example.test"}`),
		Actions:    []byte(`[{"type":"trash"}]`),
		IsEnabled:  true,
	})
	if err != nil {
		t.Fatalf("create the every-account rule: %v", err)
	}

	first, err := s.RulesForAccount(ctx, f.accountID)
	if err != nil {
		t.Fatalf("rules of the first account: %v", err)
	}
	if !hasRule(first, own.ID) || !hasRule(first, every.ID) {
		t.Fatalf("the first account reads rules %v, want both of its own and the every-account one", ruleIDs(first))
	}

	other, err := s.RulesForAccount(ctx, second)
	if err != nil {
		t.Fatalf("rules of the second account: %v", err)
	}
	if hasRule(other, own.ID) {
		t.Fatalf("the second account reads rule %d, which was written on account %d", own.ID, f.accountID)
	}
	if !hasRule(other, every.ID) {
		t.Fatalf("the second account lost the rule with no account: %v", ruleIDs(other))
	}
}

func hasRule(rows []store.MailRule, id int32) bool {
	for _, row := range rows {
		if row.ID == id {
			return true
		}
	}
	return false
}

func ruleIDs(rows []store.MailRule) []int32 {
	out := make([]int32, 0, len(rows))
	for _, row := range rows {
		out = append(out, row.ID)
	}
	return out
}
