//go:build integration

package mail

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The search UI's two methods against real rows: Email/query picks the ids, and
// SearchSnippet/get marks the words those ids matched on. Without a database
// this package can only check the mapping, and the marking is SQL.

func searchTestDSN() string {
	if dsn := os.Getenv("DATABASE_URL"); dsn != "" {
		return dsn
	}
	return "postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
}

// searchFixture makes a user, an account and one mailbox, and removes both when
// the test ends.
func searchFixture(t *testing.T, s *store.Store) (accountID, mailboxID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("search-test-%d@plmail.test", time.Now().UnixNano())

	var userID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Search', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}
	// Cleanup goes mailbox, then account, then user: message.account_id and
	// account.usr_id have no ON DELETE CASCADE, so any other order leaves rows
	// behind on a shared playground.
	t.Cleanup(func() {
		ctx := context.Background()
		_, _ = s.DB().Exec(ctx, `DELETE FROM mailbox WHERE account_id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM account WHERE id = $1`, accountID)
		_, _ = s.DB().Exec(ctx, `DELETE FROM "user" WHERE id = $1`, userID)
	})

	if err := s.DB().QueryRow(ctx, `
		INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
		                     created_at, updated_at, account_id)
		VALUES ('INBOX', 'INBOX', 1, true, true, now(), now(), $1)
		RETURNING id`, accountID).Scan(&mailboxID); err != nil {
		t.Fatalf("insert mailbox: %v", err)
	}
	return accountID, mailboxID
}

func searchHandler(accountID int32, s *store.Store) *Handler {
	id := jmap.ID(fmt.Sprint(accountID))
	return &Handler{
		Store:          s,
		AccountList:    []jmapserver.Account{{ID: id, Name: "search@plmail.test"}},
		DefaultAccount: accountID,
	}
}

// call runs one method and decodes its answer, which is what a JMAP client sees.
func call(t *testing.T, h *Handler, method string, args map[string]any) map[string]any {
	t.Helper()
	raw, err := json.Marshal(args)
	if err != nil {
		t.Fatalf("marshal %s: %v", method, err)
	}
	result, err := h.Handle(method, raw)
	if err != nil {
		t.Fatalf("%s: %v", method, err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal answer of %s: %v", method, err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(encoded, &decoded); err != nil {
		t.Fatalf("decode answer of %s: %v", method, err)
	}
	return decoded
}

// balanced reports whether every \x02 in the string has its \x03 after it and
// no \x03 stands alone, which is what the client needs to draw a mark.
func balanced(value string) bool {
	open := 0
	for _, char := range value {
		switch char {
		case '\x02':
			if open != 0 {
				return false
			}
			open++
		case '\x03':
			if open != 1 {
				return false
			}
			open--
		}
	}
	return open == 0
}

func TestSearchSnippetAgainstPostgres(t *testing.T) {
	ctx := context.Background()
	s, err := store.Open(ctx, searchTestDSN())
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	// Close is registered before the fixture's cleanup so it runs after it:
	// t.Cleanup is last in, first out, and a deferred Close would shut the pool
	// before the rows were removed.
	t.Cleanup(func() { s.Close() })

	accountID, mailboxID := searchFixture(t, s)

	// One message matches in the subject, one only in its body, and one does
	// not match at all.
	subjectID, err := s.SaveMessage(ctx, mailboxID, accountID, 1, mailparse.Parsed{
		MessageID: "search-subject@plmail.test",
		Subject:   "Quarterly numbers",
		Text:      "the numbers are attached",
		Date:      time.Now(),
	})
	if err != nil {
		t.Fatalf("save subject match: %v", err)
	}
	bodyID, err := s.SaveMessage(ctx, mailboxID, accountID, 2, mailparse.Parsed{
		MessageID: "search-body@plmail.test",
		Subject:   "Planning lunch",
		Text:      "we should review the quarterly plan first",
		Date:      time.Now(),
	})
	if err != nil {
		t.Fatalf("save body match: %v", err)
	}
	if _, err := s.SaveMessage(ctx, mailboxID, accountID, 3, mailparse.Parsed{
		MessageID: "search-miss@plmail.test",
		Subject:   "Roof repair",
		Text:      "the roofer comes on monday",
		Date:      time.Now(),
	}); err != nil {
		t.Fatalf("save miss: %v", err)
	}

	// An HTML-only message: body_text is empty and the search matched the text
	// of the HTML part, which is the branch the preview has to headline.
	htmlID, err := s.SaveMessage(ctx, mailboxID, accountID, 4, mailparse.Parsed{
		MessageID: "search-html@plmail.test",
		Subject:   "Invoice inside",
		HTML:      "<p>the quarterly invoice is inside</p>",
		Date:      time.Now(),
	})
	if err != nil {
		t.Fatalf("save html match: %v", err)
	}
	if _, err := s.DB().Exec(ctx,
		`UPDATE message SET body_html_text = $2 WHERE id = $1`,
		htmlID, "the quarterly invoice is inside"); err != nil {
		t.Fatalf("set body_html_text: %v", err)
	}

	h := searchHandler(accountID, s)
	account := fmt.Sprint(accountID)

	query := call(t, h, "Email/query", map[string]any{
		"accountId":      account,
		"filter":         map[string]any{"text": "quarterly"},
		"limit":          25,
		"calculateTotal": true,
	})

	rawIDs, _ := query["ids"].([]any)
	ids := make([]string, 0, len(rawIDs))
	for _, raw := range rawIDs {
		ids = append(ids, fmt.Sprint(raw))
	}
	if len(ids) != 3 {
		t.Fatalf("Email/query ids = %v, want the three matches (subject %d, body %d, html %d)",
			ids, subjectID, bodyID, htmlID)
	}
	if !contains(ids, fmt.Sprint(bodyID)) || !contains(ids, fmt.Sprint(htmlID)) {
		t.Fatalf("ids = %v, want the body and html matches in it", ids)
	}

	snippets := call(t, h, "SearchSnippet/get", map[string]any{
		"accountId": account,
		"emailIds":  ids,
		"filter":    map[string]any{"text": "quarterly"},
	})

	list, _ := snippets["list"].([]any)
	if len(list) != len(ids) {
		t.Fatalf("SearchSnippet/get list has %d rows for %d ids", len(list), len(ids))
	}

	marked := 0
	for _, raw := range list {
		row, _ := raw.(map[string]any)
		subject, _ := row["subject"].(string)
		preview, _ := row["preview"].(string)

		if !balanced(subject) || !balanced(preview) {
			t.Fatalf("unbalanced sentinels in %v: subject %q preview %q", row["emailId"], subject, preview)
		}
		if strings.Contains(subject, "\x02") || strings.Contains(preview, "\x02") {
			marked++
		}
	}
	if marked != len(list) {
		t.Fatalf("%d of %d rows carry a mark; every match must mark the word it matched on", marked, len(list))
	}

	// The body-only match must be marked in the preview, not in the subject.
	for _, raw := range list {
		row, _ := raw.(map[string]any)
		if fmt.Sprint(row["emailId"]) != fmt.Sprint(bodyID) {
			continue
		}
		subject, _ := row["subject"].(string)
		preview, _ := row["preview"].(string)
		if strings.Contains(subject, "\x02") {
			t.Fatalf("subject of the body-only match carries a mark: %q", subject)
		}
		if !strings.Contains(preview, "\x02quarterly\x03") {
			t.Fatalf("preview of the body-only match is not marked: %q", preview)
		}
	}
}

func contains(haystack []string, needle string) bool {
	for _, value := range haystack {
		if value == needle {
			return true
		}
	}
	return false
}
