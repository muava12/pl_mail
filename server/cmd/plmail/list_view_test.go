package main

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/store"
)

// fakeListMail answers the methods the list and thread routes call, in order,
// and records what each one was asked.
type fakeListMail struct {
	calls   []string
	answers map[string]any
	err     error
	args    map[string]map[string]any
}

func (f *fakeListMail) Handle(method string, args json.RawMessage) (any, error) {
	f.calls = append(f.calls, method)
	if f.args == nil {
		f.args = map[string]map[string]any{}
	}
	var decoded map[string]any
	_ = json.Unmarshal(args, &decoded)
	f.args[method] = decoded
	if f.err != nil {
		return nil, f.err
	}
	return f.answers[method], nil
}

// fakeFolders is the folder read the list route needs beside the methods.
type fakeFolders struct {
	byMessage map[int32][]string
	err       error
	asked     []int32
}

func (f *fakeFolders) MailboxIDsForMessages(_ context.Context, _ int32, ids []int32) (map[int32][]string, error) {
	f.asked = ids
	if f.err != nil {
		return nil, f.err
	}
	return f.byMessage, nil
}

// fakeBodies is the store half of the thread route: the stored body and the
// stored parts of the messages it names. It records the ids it was asked for, so
// a route that reads another account's rows or skips the read altogether shows
// up here.
type fakeBodies struct {
	bodies  map[int32]store.MessageBody
	parts   map[int32][]store.MessageAttachment
	err     error
	askedOn [][]int32
}

func (f *fakeBodies) MessageBodies(_ context.Context, _ int32, ids []int32) (map[int32]store.MessageBody, error) {
	f.askedOn = append(f.askedOn, ids)
	if f.err != nil {
		return nil, f.err
	}

	answer := make(map[int32]store.MessageBody, len(ids))
	for _, id := range ids {
		if body, ok := f.bodies[id]; ok {
			answer[id] = body
		}
	}
	return answer, nil
}

func (f *fakeBodies) MessageAttachments(_ context.Context, _ int32, ids []int32) (map[int32][]store.MessageAttachment, error) {
	if f.err != nil {
		return nil, f.err
	}

	answer := make(map[int32][]store.MessageAttachment, len(ids))
	for _, id := range ids {
		if parts, ok := f.parts[id]; ok {
			answer[id] = parts
		}
	}
	return answer, nil
}

// boxes is the Mailbox/get answer: one Inbox named as the IMAP import names it,
// with no special_use set, and a label mailbox a message can also sit in.
func boxes() map[string]any {
	return map[string]any{"list": []map[string]any{
		{"id": "3", "name": "Travel", "totalEmails": 1, "unreadEmails": 0},
		{"id": "1", "name": "INBOX", "totalEmails": 2, "unreadEmails": 1},
	}}
}

// TestInboxReadsMailboxThenQueryThenGet is the ticket's first line: the list is
// Mailbox/get, then Email/query, then Email/get.
func TestInboxReadsMailboxThenQueryThenGet(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{"9", "7", "5"}, "total": 3},
		"Email/get": map[string]any{"list": []map[string]any{
			// Email/get answers in id order, so the route has to restore the
			// query's order itself. Every mailboxIds here is empty, which is
			// what the real server answers for imported mail: the labels table
			// holds no binding. Membership therefore comes from the folder read.
			{
				"id": "5", "threadId": "1", "mailboxIds": map[string]bool{},
				"keywords": map[string]bool{"$seen": true}, "subject": "Elsewhere",
				"from":       []map[string]any{{"name": "x", "email": "x@example.test"}},
				"receivedAt": "2026-01-01T10:00:00Z",
			},
			{
				"id": "7", "threadId": "2", "mailboxIds": map[string]bool{},
				"keywords": map[string]bool{"$seen": true}, "subject": "Hotels",
				"from":       []map[string]any{{"name": "Hotel Aare", "email": "reservation@hotel-aare.test"}},
				"receivedAt": "2026-01-02T10:00:00Z", "preview": "a key in the box", "hasAttachment": true,
			},
			{
				"id": "9", "threadId": "3", "mailboxIds": map[string]bool{},
				"keywords": map[string]bool{}, "subject": "Bookshelf dimensions",
				"from":       []map[string]any{{"name": "Priya Raman", "email": "priya@studio-aare.test"}},
				"receivedAt": "2026-01-03T10:00:00Z", "preview": "182cm from skirting",
			},
		}},
	}}
	folders := &fakeFolders{byMessage: map[int32][]string{
		5: {"3"},
		7: {"1", "3"},
		9: {"1"},
	}}

	answer, err := runInbox(context.Background(), mail, folders, 1, inboxPageLimit)
	if err != nil {
		t.Fatalf("runInbox: %v", err)
	}

	want := []string{"Mailbox/get", "Email/query", "Email/get"}
	if len(mail.calls) != len(want) {
		t.Fatalf("calls = %v, want %v", mail.calls, want)
	}
	for index, name := range want {
		if mail.calls[index] != name {
			t.Fatalf("calls = %v, want %v", mail.calls, want)
		}
	}

	if answer.Mailbox.ID != "1" || answer.Mailbox.Name != "INBOX" {
		t.Fatalf("mailbox = %+v, want the box named INBOX", answer.Mailbox)
	}
	if answer.Total != 3 {
		t.Fatalf("total = %d, want the query's total 3", answer.Total)
	}
	if len(folders.asked) != 3 {
		t.Fatalf("folder read asked for %v, want the page's three ids", folders.asked)
	}

	// The row that sits only in Travel is not in the Inbox, and the rest keep
	// the query's order.
	if len(answer.Emails) != 2 {
		t.Fatalf("emails = %+v, want 2 rows in the Inbox", answer.Emails)
	}
	if answer.Emails[0].ID != "9" || answer.Emails[1].ID != "7" {
		t.Fatalf("ids = %s,%s, want 9,7 (the query's order)", answer.Emails[0].ID, answer.Emails[1].ID)
	}

	first := answer.Emails[0]
	if first.Sender != "Priya Raman" || first.SenderAddress != "priya@studio-aare.test" {
		t.Fatalf("sender = %q <%q>", first.Sender, first.SenderAddress)
	}
	if !first.Unread {
		t.Fatalf("a message with no $seen keyword must draw as unread")
	}
	if first.Subject != "Bookshelf dimensions" || first.Preview != "182cm from skirting" {
		t.Fatalf("row = %+v", first)
	}
	if len(first.Labels) != 0 {
		t.Fatalf("labels = %v, want none: the message sits in the Inbox only", first.Labels)
	}

	second := answer.Emails[1]
	if !second.HasAttachment {
		t.Fatalf("hasAttachment lost: %+v", second)
	}
	if second.Unread {
		t.Fatalf("a message with $seen must draw as read")
	}
	if len(second.Labels) != 1 || second.Labels[0] != "Travel" {
		t.Fatalf("labels = %v, want [Travel] from the other mailbox", second.Labels)
	}
}

// TestInboxFallsBackToTheMethodsMailboxIDs covers a server whose labels do
// carry a binding: the method's own answer still counts.
func TestInboxFallsBackToTheMethodsMailboxIDs(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{"9"}, "total": 1},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "9", "mailboxIds": map[string]bool{"1": true}, "keywords": map[string]bool{}, "subject": "s"},
		}},
	}}
	folders := &fakeFolders{byMessage: map[int32][]string{}}

	answer, err := runInbox(context.Background(), mail, folders, 1, inboxPageLimit)
	if err != nil {
		t.Fatalf("runInbox: %v", err)
	}
	if len(answer.Emails) != 1 {
		t.Fatalf("emails = %+v, want the row Email/get placed in the Inbox", answer.Emails)
	}
}

// TestInboxAsksForNoTextFilter records the reason the window is wide: the store
// compiles only "text", so membership is decided after the read.
func TestInboxAsksForNoTextFilter(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{"9"}, "total": 1},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "9", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{}, "subject": "s"},
		}},
	}}
	folders := &fakeFolders{byMessage: map[int32][]string{9: {"1"}}}

	if _, err := runInbox(context.Background(), mail, folders, 1, inboxPageLimit); err != nil {
		t.Fatalf("runInbox: %v", err)
	}

	if _, found := mail.args["Email/query"]["filter"]; found {
		t.Fatalf("Email/query carried a filter: %v", mail.args["Email/query"])
	}
	if got := mail.args["Email/get"]["properties"]; got == nil {
		t.Fatalf("Email/get asked for no properties: %v", mail.args["Email/get"])
	}
}

// TestInboxEmptyAnswersNoRows is the empty state's proof: an account with no
// messages answers with no rows, and nothing reads an Email/get.
func TestInboxEmptyAnswersNoRows(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{}, "total": 0},
	}}
	folders := &fakeFolders{}

	answer, err := runInbox(context.Background(), mail, folders, 1, inboxPageLimit)
	if err != nil {
		t.Fatalf("runInbox: %v", err)
	}
	if answer.Emails == nil || len(answer.Emails) != 0 {
		t.Fatalf("emails = %v, want an empty list", answer.Emails)
	}
	for _, name := range mail.calls {
		if name == "Email/get" {
			t.Fatalf("Email/get was called for an empty query: %v", mail.calls)
		}
	}
}

// TestInboxWithoutAnInboxMailbox answers nothing rather than inventing rows.
func TestInboxWithoutAnInboxMailbox(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": map[string]any{"list": []map[string]any{{"id": "3", "name": "Travel"}}},
	}}

	answer, err := runInbox(context.Background(), mail, &fakeFolders{}, 1, inboxPageLimit)
	if err != nil {
		t.Fatalf("runInbox: %v", err)
	}
	if len(answer.Emails) != 0 {
		t.Fatalf("emails = %+v, want none", answer.Emails)
	}
	if len(mail.calls) != 1 {
		t.Fatalf("calls = %v, want Mailbox/get only", mail.calls)
	}
}

// TestInboxSurfacesAFolderReadError keeps a broken read a refusal, not an empty
// inbox that looks like a mailbox with no mail.
func TestInboxSurfacesAFolderReadError(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{"9"}, "total": 1},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "9", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{}, "subject": "s"},
		}},
	}}
	folders := &fakeFolders{err: errors.New("connection reset")}

	if _, err := runInbox(context.Background(), mail, folders, 1, inboxPageLimit); err == nil {
		t.Fatalf("want the read's error, got none")
	}
}

// TestThreadRunsThreadThenGet reads the thread view's headers from the same two
// methods.
func TestThreadRunsThreadThenGet(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Thread/get": map[string]any{"list": []map[string]any{{"id": "2", "emailIds": []string{"7", "9"}}}},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "9", "subject": "Re: Bookshelf", "from": []map[string]any{{"name": "Priya", "email": "priya@studio-aare.test"}}, "to": []map[string]any{{"email": "me@plmail.test"}}, "receivedAt": "2026-01-03T11:00:00Z", "keywords": map[string]bool{"$seen": true}},
			{"id": "7", "subject": "Bookshelf", "from": []map[string]any{{"name": "Priya", "email": "priya@studio-aare.test"}}, "to": []map[string]any{{"email": "me@plmail.test"}}, "receivedAt": "2026-01-03T10:00:00Z", "keywords": map[string]bool{}},
		}},
	}}

	answer, found, err := runThread(context.Background(), mail, &fakeBodies{}, 1, "2")
	if err != nil || !found {
		t.Fatalf("runThread: found=%v err=%v", found, err)
	}
	if len(mail.calls) != 2 || mail.calls[0] != "Thread/get" || mail.calls[1] != "Email/get" {
		t.Fatalf("calls = %v, want Thread/get then Email/get", mail.calls)
	}
	if len(answer.Messages) != 2 || answer.Messages[0].ID != "7" {
		t.Fatalf("messages = %+v, want thread order 7 then 9", answer.Messages)
	}
	if answer.Subject != "Bookshelf" {
		t.Fatalf("subject = %q, want the thread's first subject", answer.Subject)
	}
	if !answer.Messages[0].Unread {
		t.Fatalf("the message without $seen must draw as unread")
	}
}

// TestThreadUnknownIsNotFound keeps a missing thread a 404 rather than an empty
// page that looks like a thread with no messages.
func TestThreadUnknownIsNotFound(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Thread/get": map[string]any{"list": []map[string]any{}, "notFound": []string{"404"}},
	}}

	if _, found, err := runThread(context.Background(), mail, &fakeBodies{}, 1, "404"); err != nil || found {
		t.Fatalf("found=%v err=%v, want not found", found, err)
	}
}

// TestFolderListReadsTheNamedMailbox is the folder tree's list (#88): ?mailbox=
// names one folder of the account, and the rows are the messages filed in it,
// with the other folders as their pills.
func TestFolderListReadsTheNamedMailbox(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{"9", "7", "5"}, "total": 3},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "5", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{}, "subject": "Elsewhere"},
			{"id": "7", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{}, "subject": "Hotels"},
			{"id": "9", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{}, "subject": "Bookshelf"},
		}},
	}}
	folders := &fakeFolders{byMessage: map[int32][]string{5: {"1"}, 7: {"3"}, 9: {"1"}}}

	answer, err := runMailbox(context.Background(), mail, folders, 1, "3", inboxPageLimit)
	if err != nil {
		t.Fatalf("runMailbox: %v", err)
	}

	if answer.Mailbox.ID != "3" || answer.Mailbox.Name != "Travel" {
		t.Fatalf("mailbox = %+v, want the folder named Travel", answer.Mailbox)
	}
	if answer.Mailbox.Total != 1 || answer.Mailbox.Unread != 0 {
		t.Fatalf("counters = %d/%d, want the stored 1/0", answer.Mailbox.Total, answer.Mailbox.Unread)
	}
	if len(answer.Emails) != 1 || answer.Emails[0].ID != "7" {
		t.Fatalf("emails = %+v, want the one message filed in Travel", answer.Emails)
	}
	// The pills name the folders a message also sits in, never the folder the
	// reader is standing in.
	if len(answer.Emails[0].Labels) != 0 {
		t.Fatalf("labels = %v, want none: the message sits in Travel only", answer.Emails[0].Labels)
	}
}

// TestFolderListRefusesAnUnknownFolder keeps one account's folders out of another
// account's view: an id that names no folder of this account answers no rows.
func TestFolderListRefusesAnUnknownFolder(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{"Mailbox/get": boxes()}}

	answer, err := runMailbox(context.Background(), mail, &fakeFolders{}, 1, "42", inboxPageLimit)
	if err != nil {
		t.Fatalf("runMailbox: %v", err)
	}
	if len(answer.Emails) != 0 || answer.Mailbox.ID != "" {
		t.Fatalf("answer = %+v, want no rows and no mailbox", answer)
	}
	if len(mail.calls) != 1 || mail.calls[0] != "Mailbox/get" {
		t.Fatalf("calls = %v, want Mailbox/get alone", mail.calls)
	}
}

// TestStarredListKeepsEveryFlaggedMessage is the sidebar's Starred row (#165).
// No folder holds that pile, so the rows are chosen by the $flagged keyword and a
// message filed anywhere is in it: id 5 sits in Travel, id 7 in the Inbox, and id
// 9 carries no flag at all.
func TestStarredListKeepsEveryFlaggedMessage(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{"9", "7", "5"}, "total": 3},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "5", "threadId": "1", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{"$flagged": true}, "subject": "Travel"},
			{"id": "7", "threadId": "2", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{"$seen": true, "$flagged": true}, "subject": "Hotels"},
			{"id": "9", "threadId": "3", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{}, "subject": "Bookshelf"},
		}},
	}}
	folders := &fakeFolders{byMessage: map[int32][]string{5: {"3"}, 7: {"1"}, 9: {"1"}}}

	answer, err := runList(context.Background(), mail, folders, 1, "", true, inboxPageLimit)
	if err != nil {
		t.Fatalf("runList starred: %v", err)
	}

	// The query answers newest first (9, 7, 5), so the two flagged rows arrive in
	// that order once the unflagged one is dropped.
	if len(answer.Emails) != 2 || answer.Emails[0].ID != "7" || answer.Emails[1].ID != "5" {
		t.Fatalf("emails = %+v, want the two flagged rows in query order", answer.Emails)
	}
	// The answer names the screen. Everything the reference's starred list says
	// about it comes from the rows kept, because no folder row counts them.
	if answer.Mailbox.ID != "" || answer.Mailbox.Name != starredHeading {
		t.Fatalf("mailbox = %+v, want the Starred name and no folder id", answer.Mailbox)
	}
	if answer.Total != 2 || answer.Mailbox.Total != 2 || answer.Mailbox.Unread != 1 {
		t.Fatalf("counters = total %d, %d/%d, want 2 and 2/1", answer.Total, answer.Mailbox.Total, answer.Mailbox.Unread)
	}
}

// TestListRouteReadsTheStarredFlag is the route's half: the screen asks
// /api/mail/list?starred=1, and the handler has to read that query.
func TestListRouteReadsTheStarredFlag(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Mailbox/get": boxes(),
		"Email/query": map[string]any{"ids": []string{"7", "9"}, "total": 2},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "7", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{"$flagged": true}, "subject": "Hotels"},
			{"id": "9", "mailboxIds": map[string]bool{}, "keywords": map[string]bool{}, "subject": "Bookshelf"},
		}},
	}}
	folders := &fakeFolders{byMessage: map[int32][]string{7: {"1"}, 9: {"1"}}}

	record := httptest.NewRecorder()
	handleMailList(mail, folders, 1)(record, httptest.NewRequest(http.MethodGet, "/api/mail/list?starred=1", nil))
	if record.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200: %s", record.Code, record.Body.String())
	}

	var answer listAnswer
	if err := json.Unmarshal(record.Body.Bytes(), &answer); err != nil {
		t.Fatalf("decode the answer: %v", err)
	}
	if len(answer.Emails) != 1 || answer.Emails[0].ID != "7" || answer.Mailbox.Name != starredHeading {
		t.Fatalf("answer = %+v, want the one flagged row under the Starred name", answer)
	}
}

// TestThreadCarriesTheBodyTheReaderNeeds is the bug that made a message open on
// an empty page: the route answered the headers and no body. What it must answer
// now is the message's own text, the reply history apart from it so the view can
// fold it, and the parts a reader can download.
func TestThreadCarriesTheBodyTheReaderNeeds(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Thread/get": map[string]any{"list": []map[string]any{{"id": "2", "emailIds": []string{"7", "9"}}}},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "7", "subject": "Leiter zurueckbringen", "from": []map[string]any{{"name": "Bo", "email": "bo@hafenkran.test"}},
				"to": []map[string]any{{"email": "me@plmail.test"}}, "receivedAt": "2026-01-03T10:00:00Z", "keywords": map[string]bool{}},
			{"id": "9", "subject": "Re: Leiter zurueckbringen", "from": []map[string]any{{"name": "Bo", "email": "bo@hafenkran.test"}},
				"to": []map[string]any{{"email": "me@plmail.test"}}, "receivedAt": "2026-01-03T11:00:00Z", "keywords": map[string]bool{"$seen": true}},
		}},
	}}
	bodies := &fakeBodies{
		bodies: map[int32]store.MessageBody{
			7: {HTML: `<p>Die Leiter steht am Freitag im Hof.</p><img src="/mail/attachment/31">` +
				`<div>Am 20.02.2026 schrieb Bo Hafenkran:</div><blockquote><p>Fruehere Zusage.</p></blockquote>`},
			// A message with no HTML body reads as its plain text, escaped.
			9: {Text: "Danke <b>sehr</b>\nBis Freitag"},
		},
		parts: map[int32][]store.MessageAttachment{
			7: {{ID: 31, ContentType: "image/png", Name: "hof.png", Size: 68, Inline: true},
				{ID: 32, ContentType: "application/pdf", Name: "Leihschein.pdf", Size: 48}},
		},
	}

	answer, found, err := runThread(context.Background(), mail, bodies, 1, "2")
	if err != nil || !found {
		t.Fatalf("runThread: found=%v err=%v", found, err)
	}
	if len(bodies.askedOn) != 1 || len(bodies.askedOn[0]) != 2 {
		t.Fatalf("the body read was asked for %v, want both ids once", bodies.askedOn)
	}

	first := answer.Messages[0]
	if !strings.Contains(first.BodyHTML, "Die Leiter steht am Freitag im Hof.") {
		t.Fatalf("the message's own text is missing: %q", first.BodyHTML)
	}
	if strings.Contains(first.BodyHTML, "Fruehere Zusage") {
		t.Fatalf("the reply history stayed in the body: %q", first.BodyHTML)
	}
	if !strings.Contains(first.QuoteHTML, "Fruehere Zusage") {
		t.Fatalf("the reply history is not folded away: %q", first.QuoteHTML)
	}
	if !strings.Contains(first.BodyHTML, `src="/mail/attachment/31"`) {
		t.Fatalf("the inline image lost its rewritten cid: %q", first.BodyHTML)
	}
	if len(first.Attachments) != 1 || first.Attachments[0].Name != "Leihschein.pdf" ||
		first.Attachments[0].URL != "/mail/attachment/32" {
		t.Fatalf("attachments = %+v, want the one file with its route", first.Attachments)
	}

	second := answer.Messages[1]
	if !strings.Contains(second.BodyHTML, "Danke &lt;b&gt;sehr&lt;/b&gt;") {
		t.Fatalf("the plain-text body was not escaped: %q", second.BodyHTML)
	}
	if strings.Contains(second.BodyHTML, "<b>sehr</b>") {
		t.Fatalf("sender HTML reached the page: %q", second.BodyHTML)
	}
}

// A body read that fails is a refusal, not a message that opens with nothing in
// it: an empty page is the bug this route exists to stop.
func TestThreadSurfacesABodyReadError(t *testing.T) {
	mail := &fakeListMail{answers: map[string]any{
		"Thread/get": map[string]any{"list": []map[string]any{{"id": "2", "emailIds": []string{"7"}}}},
		"Email/get": map[string]any{"list": []map[string]any{
			{"id": "7", "subject": "s", "from": []map[string]any{{"email": "bo@hafenkran.test"}}, "receivedAt": "2026-01-03T10:00:00Z", "keywords": map[string]bool{}},
		}},
	}}

	if _, _, err := runThread(context.Background(), mail, &fakeBodies{err: errors.New("connection reset")}, 1, "2"); err == nil {
		t.Fatalf("want the read's error, got none")
	}
}
