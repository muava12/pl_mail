//go:build integration

package sync

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/rules"
	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
	"github.com/muava12/pl_mail/server/internal/vacation"
)

// scriptedSource is a Source that answers exactly the raw messages a test wrote,
// so a rule can be proved against a sender, a subject and a header of its own
// choosing. FakeSource cannot: its mail is generated.
type scriptedSource struct {
	raws       map[uint32]string
	validity   uint32
	fetchCount int
}

func newScriptedSource(raws ...string) *scriptedSource {
	byUID := make(map[uint32]string, len(raws))
	for i, raw := range raws {
		byUID[uint32(i+1)] = raw
	}
	return &scriptedSource{raws: byUID, validity: 7}
}

func (s *scriptedSource) HighestUID(context.Context) (uint32, error) {
	var top uint32
	for uid := range s.raws {
		if uid > top {
			top = uid
		}
	}
	return top, nil
}

func (s *scriptedSource) Count(context.Context) (int, error) { return len(s.raws), nil }

func (s *scriptedSource) UIDValidity(context.Context) (uint32, error) { return s.validity, nil }

func (s *scriptedSource) UIDs(_ context.Context, low, high uint32, limit int) ([]uint32, error) {
	out := make([]uint32, 0, limit)
	for uid := high; uid >= low && uid > 0; uid-- {
		if _, ok := s.raws[uid]; !ok {
			continue
		}
		out = append(out, uid)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (s *scriptedSource) Fetch(_ context.Context, uid uint32) (Fetched, error) {
	raw, ok := s.raws[uid]
	if !ok {
		return Fetched{}, fmt.Errorf("no message with uid %d", uid)
	}
	s.fetchCount++
	return Fetched{UID: uid, Raw: []byte(raw)}, nil
}

// message builds one raw message a rule or the responder can be asked about. It is
// dated now: a responder that reads the message's own date ignores anything
// written before it was switched on (#101), so a test that wants an answer writes
// a message that arrived after that moment, which is what this is.
func message(uid int, from, subject string, extraHeaders ...string) string {
	return messageDated(uid, time.Now().Format(time.RFC1123Z), from, subject, extraHeaders...)
}

// messageDated builds the same message with a Date of the test's choosing.
func messageDated(uid int, date, from, subject string, extraHeaders ...string) string {
	var b strings.Builder
	fmt.Fprintf(&b, "From: %s\r\n", from)
	b.WriteString("To: me@plmail.test\r\n")
	fmt.Fprintf(&b, "Subject: %s\r\n", subject)
	fmt.Fprintf(&b, "Message-Id: <scripted-%d@example.test>\r\n", uid)
	fmt.Fprintf(&b, "Date: %s\r\n", date)
	for _, header := range extraHeaders {
		b.WriteString(header + "\r\n")
	}
	fmt.Fprintf(&b, "\r\nbody of scripted message %d\r\n", uid)
	return b.String()
}

// ruleFixture is one user with one account: the INBOX to import into, a Sent
// folder for the responder's replies, and an Archive the rules file into.
type ruleFixture struct {
	userID    int32
	accountID int32
	inboxID   int32
	sentID    int32
	archiveID int32
	address   string
}

func newRuleFixture(t *testing.T, s *store.Store) ruleFixture {
	t.Helper()
	ctx := context.Background()
	address := fmt.Sprintf("owner-%d@plmail.test", time.Now().UnixNano())

	var f ruleFixture
	f.address = address
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Rule', 'Test', now(), now()) RETURNING id`,
		address).Scan(&f.userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = s.DB().Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, f.userID)
	})
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol, smtp_host, smtp_port)
		VALUES ($1, $1, 'password', now(), now(), $2, true, '{}', 'imap', 'smtp.example.test', 587)
		RETURNING id`, address, f.userID).Scan(&f.accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}

	mk := func(name, path, specialUse string) int32 {
		var id int32
		if err := s.DB().QueryRow(ctx, `
			INSERT INTO mailbox (name, full_path, special_use, uid_validity, is_sync_enabled,
			                     is_idle_enabled, created_at, updated_at, account_id)
			VALUES ($1, $2, $3, 4242, true, true, now(), now(), $4) RETURNING id`,
			name, path, specialUse, f.accountID).Scan(&id); err != nil {
			t.Fatalf("insert mailbox %q: %v", name, err)
		}
		return id
	}
	f.inboxID = mk("INBOX", "INBOX", "\\Inbox")
	f.sentID = mk("Sent", "Sent", "\\Sent")
	f.archiveID = mk("Archive", "Archive", "")
	return f
}

// locations is how many folders one message is filed in. Two locations for one
// message is the double move this port must never make.
func locations(t *testing.T, s *store.Store, messageID int32) []int32 {
	t.Helper()
	rows, err := s.DB().Query(context.Background(),
		`SELECT mailbox_id FROM message_location WHERE message_id = $1 ORDER BY mailbox_id`, messageID)
	if err != nil {
		t.Fatalf("read locations: %v", err)
	}
	defer rows.Close()
	var out []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan location: %v", err)
		}
		out = append(out, id)
	}
	return out
}

// messageIDsIn lists the messages filed in one folder.
func messageIDsIn(t *testing.T, s *store.Store, mailboxID int32) []int32 {
	t.Helper()
	rows, err := s.DB().Query(context.Background(),
		`SELECT message_id FROM message_location WHERE mailbox_id = $1 ORDER BY message_id`, mailboxID)
	if err != nil {
		t.Fatalf("read folder: %v", err)
	}
	defer rows.Close()
	var out []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan folder: %v", err)
		}
		out = append(out, id)
	}
	return out
}

func openStore(t *testing.T) *store.Store {
	t.Helper()
	ctx := context.Background()
	s, err := store.Open(ctx, testdb.DSN(t))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(s.Close)
	return s
}

// A rule that matches during the import files the imported mail, and a second
// identical run files it no second time.
func TestRuleMovesMailDuringImport(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)

	if _, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID:  f.accountID,
		Name:       "Invoices to Archive",
		Conditions: []byte(`{"subject":"fake message"}`),
		Actions:    []byte(fmt.Sprintf(`[{"type":"moveToFolder","mailboxId":%d}]`, f.archiveID)),
		IsEnabled:  true,
	}); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	src := NewFakeSource(3)
	im := &Importer{Store: s, Source: src, PageSize: 2}
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	filed := messageIDsIn(t, s, f.archiveID)
	if len(filed) != 3 {
		t.Fatalf("archive holds %d messages, want 3", len(filed))
	}
	if inbox := messageIDsIn(t, s, f.inboxID); len(inbox) != 0 {
		t.Fatalf("inbox still holds %d messages, want 0", len(inbox))
	}
	for _, id := range filed {
		if got := locations(t, s, id); len(got) != 1 || got[0] != f.archiveID {
			t.Fatalf("message %d is filed in %v, want [%d]", id, got, f.archiveID)
		}
	}

	// The second run has nothing to do: the ledger is finished, so it fetches no
	// message and files none a second time.
	fetchedBefore := src.DistinctFetched()
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("second import: %v", err)
	}
	if src.DistinctFetched() != fetchedBefore {
		t.Fatalf("second run fetched %d new messages, want 0", src.DistinctFetched()-fetchedBefore)
	}
	if got := len(messageIDsIn(t, s, f.archiveID)); got != 3 {
		t.Fatalf("archive holds %d messages after the second run, want 3", got)
	}
	for _, id := range filed {
		if got := locations(t, s, id); len(got) != 1 {
			t.Fatalf("message %d is filed in %v after the second run, want one folder", id, got)
		}
	}
}

// Applying the same rule twice to the same message converges: one folder, one
// label row. This is what makes a replayed page safe.
func TestRuleApplyTwiceDoesNotFileTwice(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)

	var labelID int32
	if err := s.DB().QueryRow(ctx, `
		INSERT INTO label (name, created_at, updated_at, usr_id)
		VALUES ('Receipts', now(), now(), $1) RETURNING id`, f.userID).Scan(&labelID); err != nil {
		t.Fatalf("insert label: %v", err)
	}
	if _, err := s.CreateRule(ctx, f.userID, store.MailRule{
		AccountID: f.accountID,
		Name:      "Receipts",
		// Both a filing and a label, so one pass touches two tables.
		Conditions: []byte(`{"from":"sender1@example.test"}`),
		Actions: []byte(fmt.Sprintf(
			`[{"type":"moveToFolder","mailboxId":%d},{"type":"applyLabel","labelId":%d},{"type":"markRead"}]`,
			f.archiveID, labelID)),
		IsEnabled: true,
	}); err != nil {
		t.Fatalf("create rule: %v", err)
	}

	im := &Importer{Store: s, Source: NewFakeSource(1), PageSize: 1}
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}
	filed := messageIDsIn(t, s, f.archiveID)
	if len(filed) != 1 {
		t.Fatalf("archive holds %d messages, want 1", len(filed))
	}
	messageID := filed[0]

	var seen bool
	if err := s.DB().QueryRow(ctx,
		`SELECT seen_at IS NOT NULL FROM message WHERE id = $1`, messageID).Scan(&seen); err != nil {
		t.Fatalf("read seen: %v", err)
	}
	if !seen {
		t.Fatal("markRead did not mark the message read")
	}

	// The same rule, again, on the same message.
	engine, err := rules.NewEngine(ctx, s, f.accountID)
	if err != nil {
		t.Fatalf("engine: %v", err)
	}
	for range 2 {
		if _, err := engine.Apply(ctx, messageID, rules.Message{
			From: "sender1@example.test", Subject: "fake message 1",
		}); err != nil {
			t.Fatalf("apply: %v", err)
		}
	}

	if got := locations(t, s, messageID); len(got) != 1 || got[0] != f.archiveID {
		t.Fatalf("message is filed in %v, want [%d]", got, f.archiveID)
	}
	var labelRows int
	if err := s.DB().QueryRow(ctx,
		`SELECT count(*) FROM message_label WHERE message_id = $1 AND label_id = $2`,
		messageID, labelID).Scan(&labelRows); err != nil {
		t.Fatalf("count labels: %v", err)
	}
	if labelRows != 1 {
		t.Fatalf("message carries %d rows of the label, want 1", labelRows)
	}
}

// replies lists the autoreplies this account has queued.
func replies(t *testing.T, s *store.Store, accountID int32) []int32 {
	t.Helper()
	rows, err := s.DB().Query(context.Background(), `
		SELECT id FROM message
		WHERE account_id = $1 AND headers->>'auto-submitted' = 'auto-replied'
		ORDER BY id`, accountID)
	if err != nil {
		t.Fatalf("read replies: %v", err)
	}
	defer rows.Close()
	var out []int32
	for rows.Next() {
		var id int32
		if err := rows.Scan(&id); err != nil {
			t.Fatalf("scan reply: %v", err)
		}
		out = append(out, id)
	}
	return out
}

func enableVacation(t *testing.T, s *store.Store, f ruleFixture, days int) {
	t.Helper()
	if err := s.SaveVacationSettings(context.Background(), f.userID, f.accountID, store.VacationSettings{
		Enabled:    true,
		Subject:    "Away until Monday",
		Body:       "I am away and read my mail again on Monday.",
		PeriodDays: days,
	}); err != nil {
		t.Fatalf("enable vacation: %v", err)
	}
}

// The responder answers one sender once, however many messages that sender wrote,
// and stays silent towards a bulk sender. Both are decided by the same import.
func TestVacationAnswersOncePerSenderAndNeverBulk(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)
	enableVacation(t, s, f, 4)

	src := newScriptedSource(
		message(1, "Bob <bob@example.test>", "Question about the invoice"),
		message(2, "Bob <bob@example.test>", "Second question"),
		message(3, "Bob <bob@example.test>", "Third question"),
		message(4, "News <news@example.test>", "Weekly digest", "Precedence: bulk"),
	)
	im := &Importer{Store: s, Source: src, PageSize: 2}
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	queued := replies(t, s, f.accountID)
	if len(queued) != 1 {
		t.Fatalf("%d autoreplies were queued, want 1 (one per sender, none for bulk mail)", len(queued))
	}

	var subject, body, to string
	if err := s.DB().QueryRow(ctx, `
		SELECT COALESCE(subject, ''), COALESCE(body_text, ''), COALESCE(to_addresses::text, '')
		FROM message WHERE id = $1`, queued[0]).Scan(&subject, &body, &to); err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if subject != "Away until Monday" {
		t.Fatalf("reply subject = %q, want the template's", subject)
	}
	if !strings.Contains(body, "I am away") {
		t.Fatalf("reply body = %q, want the stored template", body)
	}
	if !strings.Contains(to, "bob@example.test") {
		t.Fatalf("reply went to %q, want bob@example.test", to)
	}

	// The reply carries a send request, which is what the queue drains.
	var pending bool
	if err := s.DB().QueryRow(ctx,
		`SELECT submission_send_at IS NOT NULL FROM message WHERE id = $1`, queued[0]).Scan(&pending); err != nil {
		t.Fatalf("read submission: %v", err)
	}
	if !pending {
		t.Fatal("the reply carries no send request, so nothing would send it")
	}
}

// A bulk message is answered by nothing at all, on every path: the decision names
// the reason, and no row is written.
func TestVacationRefusesMachineMail(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)
	enableVacation(t, s, f, 4)

	responder := &vacation.Responder{Store: s}
	cases := []struct {
		name   string
		in     vacation.Incoming
		reason string
	}{
		{"bulk precedence", vacation.Incoming{From: "news@example.test", Subject: "Digest",
			Headers: map[string]string{"precedence": "bulk"}}, vacation.ReasonBulk},
		{"mailing list", vacation.Incoming{From: "list@example.test", Subject: "Post",
			Headers: map[string]string{"list-id": "<dev.example.test>"}}, vacation.ReasonList},
		{"auto submitted", vacation.Incoming{From: "robot@example.test", Subject: "Ticket",
			Headers: map[string]string{"auto-submitted": "auto-generated"}}, vacation.ReasonAutoSubmit},
		{"no reply sender", vacation.Incoming{From: "no-reply@example.test", Subject: "Receipt"},
			vacation.ReasonNoReplyAddr},
		{"null return path", vacation.Incoming{From: "bounce@example.test", Subject: "Undelivered",
			Headers: map[string]string{"return-path": "<>"}}, vacation.ReasonNullSender},
		{"own address", vacation.Incoming{From: f.address, Subject: "Note to self"},
			vacation.ReasonOwnAddress},
	}
	for _, tc := range cases {
		decision, err := responder.Consider(ctx, f.accountID, tc.in)
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if decision.Replied {
			t.Fatalf("%s: answered, want silence", tc.name)
		}
		if decision.Reason != tc.reason {
			t.Fatalf("%s: reason = %q, want %q", tc.name, decision.Reason, tc.reason)
		}
	}
	if queued := replies(t, s, f.accountID); len(queued) != 0 {
		t.Fatalf("%d autoreplies were queued for machine mail, want 0", len(queued))
	}
}

// The period is real: once it has passed, the same sender hears again.
func TestVacationAnswersAgainAfterThePeriod(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)
	enableVacation(t, s, f, 2)

	now := time.Now()
	responder := &vacation.Responder{Store: s, Now: func() time.Time { return now }}
	first, err := responder.Consider(ctx, f.accountID, vacation.Incoming{
		From: "bob@example.test", Subject: "First", Date: now,
	})
	if err != nil {
		t.Fatalf("first consider: %v", err)
	}
	if !first.Replied {
		t.Fatalf("first message was not answered: %s", first.Reason)
	}

	second, err := responder.Consider(ctx, f.accountID, vacation.Incoming{
		From: "bob@example.test", Subject: "Second", Date: now,
	})
	if err != nil {
		t.Fatalf("second consider: %v", err)
	}
	if second.Replied || second.Reason != vacation.ReasonAnswered {
		t.Fatalf("second message in the period = %+v, want silence", second)
	}

	// Move the queue's clock past the period, and leave the reply where it is.
	later := now.AddDate(0, 0, 3)
	responder.Now = func() time.Time { return later }
	third, err := responder.Consider(ctx, f.accountID, vacation.Incoming{
		From: "bob@example.test", Subject: "Third", Date: later,
	})
	if err != nil {
		t.Fatalf("third consider: %v", err)
	}
	if !third.Replied {
		t.Fatalf("message after the period was not answered: %s", third.Reason)
	}
	if queued := replies(t, s, f.accountID); len(queued) != 2 {
		t.Fatalf("%d autoreplies were queued, want 2 (one before the period, one after)", len(queued))
	}
}

// Mail dated before the responder was switched on is not answered, however late
// the import reads it. Re-importing a mailbox from months ago used to answer one
// message per sender for mail that arrived while the person was still here (#101).
func TestVacationIgnoresMailFromBeforeTheResponderStarted(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)
	enableVacation(t, s, f, 4)

	threeMonthsAgo := time.Now().AddDate(0, -3, 0)
	src := newScriptedSource(
		messageDated(1, threeMonthsAgo.Format(time.RFC1123Z),
			"Carol <carol@example.test>", "Invoice from three months ago"),
		message(2, "Bob <bob@example.test>", "Question about today"),
	)
	im := &Importer{Store: s, Source: src, PageSize: 2}
	if err := im.Run(ctx, f.inboxID); err != nil {
		t.Fatalf("import: %v", err)
	}

	// The old message is stored: the responder stays silent about it, the import
	// does not drop it.
	var stored int
	if err := s.DB().QueryRow(ctx, `
		SELECT count(*) FROM message WHERE account_id = $1 AND from_address LIKE '%carol%'`,
		f.accountID).Scan(&stored); err != nil {
		t.Fatalf("count stored old mail: %v", err)
	}
	if stored != 1 {
		t.Fatalf("the old message is stored %d times, want 1", stored)
	}

	queued := replies(t, s, f.accountID)
	if len(queued) != 1 {
		t.Fatalf("%d autoreplies were queued, want 1 (only the sender of mail that arrived during the vacation)", len(queued))
	}
	var to string
	if err := s.DB().QueryRow(ctx,
		`SELECT COALESCE(to_addresses::text, '') FROM message WHERE id = $1`, queued[0]).Scan(&to); err != nil {
		t.Fatalf("read reply: %v", err)
	}
	if !strings.Contains(to, "bob@example.test") {
		t.Fatalf("the one reply went to %q, want bob@example.test", to)
	}

	// The refusal is a decision with a name, so an operator reading the log does
	// not have to guess why a sender heard nothing.
	responder := &vacation.Responder{Store: s}
	decision, err := responder.Consider(ctx, f.accountID, vacation.Incoming{
		From: "carol@example.test", Subject: "Another one", Date: threeMonthsAgo,
	})
	if err != nil {
		t.Fatalf("consider old mail: %v", err)
	}
	if decision.Replied || decision.Reason != vacation.ReasonBeforeStart {
		t.Fatalf("old mail = %+v, want %q", decision, vacation.ReasonBeforeStart)
	}

	// A message with no readable date cannot be placed in the window either, so it
	// is not answered on a guess.
	undated, err := responder.Consider(ctx, f.accountID, vacation.Incoming{
		From: "dave@example.test", Subject: "No date",
	})
	if err != nil {
		t.Fatalf("consider undated mail: %v", err)
	}
	if undated.Replied || undated.Reason != vacation.ReasonUndated {
		t.Fatalf("undated mail = %+v, want %q", undated, vacation.ReasonUndated)
	}
	if got := len(replies(t, s, f.accountID)); got != 1 {
		t.Fatalf("%d autoreplies after the two refusals, want 1", got)
	}
}

// Switching the responder off and on again opens a new window: what arrived while
// it was off is old mail, and the start the settings screen never sends stays the
// store's to decide.
func TestVacationStartSurvivesASecondSave(t *testing.T) {
	ctx := context.Background()
	s := openStore(t)
	f := newRuleFixture(t, s)
	enableVacation(t, s, f, 4)

	first, err := s.VacationSettingsOf(ctx, f.userID, f.accountID)
	if err != nil {
		t.Fatalf("read settings: %v", err)
	}
	if first.StartedAt.IsZero() {
		t.Fatal("switching the responder on recorded no start")
	}

	// The screen saves the same switch again, a moment later.
	time.Sleep(1100 * time.Millisecond)
	enableVacation(t, s, f, 4)
	again, err := s.VacationSettingsOf(ctx, f.userID, f.accountID)
	if err != nil {
		t.Fatalf("read settings again: %v", err)
	}
	if !again.StartedAt.Equal(first.StartedAt) {
		t.Fatalf("a second save moved the start from %s to %s", first.StartedAt, again.StartedAt)
	}

	// Off closes the window, and on again opens a later one.
	if err := s.SaveVacationSettings(ctx, f.userID, f.accountID, store.VacationSettings{
		Enabled: false, Subject: "Away", Body: "Back on Monday.", PeriodDays: 4,
	}); err != nil {
		t.Fatalf("switch off: %v", err)
	}
	off, err := s.VacationSettingsOf(ctx, f.userID, f.accountID)
	if err != nil {
		t.Fatalf("read settings after switching off: %v", err)
	}
	if !off.StartedAt.IsZero() {
		t.Fatalf("switching the responder off kept the start %s", off.StartedAt)
	}
	enableVacation(t, s, f, 4)
	back, err := s.VacationSettingsOf(ctx, f.userID, f.accountID)
	if err != nil {
		t.Fatalf("read settings after switching on: %v", err)
	}
	if !back.StartedAt.After(first.StartedAt) {
		t.Fatalf("switching on again gave the start %s, want one after %s", back.StartedAt, first.StartedAt)
	}
}
