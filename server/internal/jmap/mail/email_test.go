package mail

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/store"
)

// The tests answer with the JSON a client reads, not with this package's
// internals: a mapping is right when the marshalled Email object matches the
// one the reference would send.

func strptr(s string) *string { return &s }

func i32ptr(i int32) *int32 { return &i }

func timeptr(t time.Time) *time.Time { return &t }

// marshal renders one Email object the way the JMAP envelope will.
func marshal(t *testing.T, value any) string {
	t.Helper()

	encoded, err := json.Marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	return string(encoded)
}

func TestEmailObjectFullProperties(t *testing.T) {
	received := time.Date(2026, 12, 10, 14, 3, 4, 0, time.FixedZone("WITA", 8*60*60))

	row := store.MessageRow{
		ID:             42,
		ThreadID:       i32ptr(7),
		Subject:        strptr("Quarterly invoice"),
		FromAddress:    strptr("billing@example.com"),
		FromName:       strptr("Billing"),
		ToAddresses:    []byte(`[{"name":"Ana","address":"ana@example.com"},{"address":"bob@example.com"},{"name":"nobody"}]`),
		CcAddresses:    []byte(`[{"name":"Accounts","address":"accounts@example.com"}]`),
		InReplyTo:      []byte(`["<parent@example.com>"]`),
		References:     []byte(`["<root@example.com>","<parent@example.com>"]`),
		Size:           i32ptr(4096),
		ReceivedAt:     timeptr(received),
		SentAt:         timeptr(received.Add(-time.Hour)),
		Preview:        strptr("Hi Ana, the invoice is attached."),
		HasAttachments: true,
		SeenAt:         timeptr(received),
		Flags:          []byte(`["\\Seen","\\Draft"]`),
	}

	got := marshal(t, emailObject(row, []string{"11", "12"}, emailRead{}, emailRequest{}))

	want := `{"bodyValues":{},"cc":[{"email":"accounts@example.com","name":"Accounts"}],` +
		`"cryptoType":null,"from":[{"email":"billing@example.com","name":"Billing"}],` +
		`"hasAttachment":true,"id":"42","inReplyTo":["parent@example.com"],` +
		`"keywords":{"$draft":true,"$seen":true},` +
		`"mailboxIds":{"11":true,"12":true},"preview":"Hi Ana, the invoice is attached.",` +
		`"receivedAt":"2026-12-10T06:03:04Z","references":["root@example.com","parent@example.com"],` +
		`"replyTo":null,"sentAt":"2026-12-10T05:03:04Z","signatureState":null,"signer":null,` +
		`"size":4096,"subject":"Quarterly invoice","threadId":"7",` +
		`"to":[{"email":"ana@example.com","name":"Ana"},{"email":"bob@example.com","name":null}]}`

	if got != want {
		t.Errorf("full object\n got: %s\nwant: %s", got, want)
	}
}

// A row with nothing filled must still answer every property, with null where
// the reference sends null and an empty map for set membership.
func TestEmailObjectSparseRow(t *testing.T) {
	created := time.Date(2025, 1, 2, 3, 4, 5, 0, time.UTC)

	row := store.MessageRow{
		ID:        1,
		CreatedAt: created,
		StarredAt: timeptr(created),
		Flags:     []byte(`[]`),
	}

	got := marshal(t, emailObject(row, nil, emailRead{}, emailRequest{}))

	want := `{"bodyValues":{},"cc":null,"cryptoType":null,"from":null,"hasAttachment":false,"id":"1",` +
		`"inReplyTo":null,"keywords":{"$flagged":true},"mailboxIds":{},"preview":"",` +
		`"receivedAt":"2025-01-02T03:04:05Z","references":null,"replyTo":null,"sentAt":null,` +
		`"signatureState":null,"signer":null,"size":0,"subject":null,"threadId":null,"to":null}`

	if got != want {
		t.Errorf("sparse object\n got: %s\nwant: %s", got, want)
	}
}

// receivedAt is receivedAt, else sentAt, else createdAt (EmailMapper.php:109).
func TestReceivedAtFallsBackToSentThenCreated(t *testing.T) {
	sent := time.Date(2026, 3, 4, 5, 6, 7, 0, time.UTC)
	created := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	withSent := store.MessageRow{ID: 2, SentAt: timeptr(sent), CreatedAt: created}
	if got, want := receivedAt(withSent), "2026-03-04T05:06:07Z"; got != want {
		t.Errorf("sent fallback = %v, want %v", got, want)
	}

	withCreated := store.MessageRow{ID: 3, CreatedAt: created}
	if got, want := receivedAt(withCreated), "2026-01-01T00:00:00Z"; got != want {
		t.Errorf("created fallback = %v, want %v", got, want)
	}
}

// The cap is 256 characters, and a character is a rune: cutting bytes would
// split a multi-byte character.
func TestPreviewIsCutToTheRFCLength(t *testing.T) {
	long := strings.Repeat("é", previewLength+44)
	if got := preview(strptr(long)); len([]rune(got)) != previewLength {
		t.Errorf("preview length = %d runes, want %d", len([]rune(got)), previewLength)
	}

	short := "Hi Ana"
	if got := preview(strptr(short)); got != short {
		t.Errorf("short preview = %q, want %q", got, short)
	}

	if got := preview(nil); got != "" {
		t.Errorf("null preview = %q, want empty", got)
	}
}

// A client that names properties gets those, plus "id" whatever it asked for.
func TestEmailObjectKeepsOnlyTheRequestedProperties(t *testing.T) {
	row := store.MessageRow{ID: 9, Subject: strptr("Hello"), CreatedAt: time.Now()}

	got := marshal(t, emailObject(row, nil, emailRead{}, emailRequest{properties: []string{"subject", "senderPicture", "hasAttachment"}}))

	want := `{"hasAttachment":false,"id":"9","subject":"Hello"}`
	if got != want {
		t.Errorf("filtered object\n got: %s\nwant: %s", got, want)
	}
}

// The body bytes are read only for the properties that carry them: a list that
// asks for subjects must not turn into a body read, and a get with no properties
// publishes no bodyStructure and an empty bodyValues.
func TestOnlyTheBodyPropertiesAskForTheBytes(t *testing.T) {
	cases := []struct {
		name    string
		request emailRequest
		want    bool
	}{
		{name: "no properties at all", request: emailRequest{}},
		{name: "a list row", request: emailRequest{properties: []string{"id", "subject", "receivedAt", "preview"}}},
		{name: "bodyValues named without a fetch flag", request: emailRequest{properties: []string{"bodyValues"}}},
		{name: "a fetch flag, but bodyValues not named", request: emailRequest{fetchText: true, properties: []string{"id"}}},
		{name: "bodyValues with a fetch flag", request: emailRequest{fetchText: true, properties: []string{"bodyValues"}}, want: true},
		{name: "bodyStructure", request: emailRequest{properties: []string{"bodyStructure"}}, want: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := tc.request.wantsBodyStructure() || tc.request.wantsBodyValues()
			if got != tc.want {
				t.Errorf("reads the body = %v, want %v", got, tc.want)
			}
		})
	}
}

// bodyValues carries the two synthetic parts, and only the ones a fetch flag
// asked for (EmailMapper.php:496-524).
func TestBodyValuesFollowTheFetchFlags(t *testing.T) {
	read := emailRead{hasBody: true, body: store.MessageBody{Text: "Hi Ana", HTML: "Hi Ana, in bold"}}

	text := marshal(t, bodyValues(read, emailRequest{fetchText: true}))
	wantText := `{"text":{"isEncodingProblem":false,"isTruncated":false,"value":"Hi Ana"}}`
	if text != wantText {
		t.Errorf("text only\n got: %s\nwant: %s", text, wantText)
	}

	html := marshal(t, bodyValues(read, emailRequest{fetchHTML: true}))
	wantHTML := `{"html":{"isEncodingProblem":false,"isTruncated":false,"value":"Hi Ana, in bold"}}`
	if html != wantHTML {
		t.Errorf("html only\n got: %s\nwant: %s", html, wantHTML)
	}

	if got := marshal(t, bodyValues(read, emailRequest{})); got != `{}` {
		t.Errorf("no fetch flags = %s, want an empty object", got)
	}

	// A body column that is empty is not a part the client can read.
	empty := marshal(t, bodyValues(emailRead{hasBody: true}, emailRequest{fetchText: true, fetchHTML: true}))
	if empty != `{}` {
		t.Errorf("no body = %s, want an empty object", empty)
	}
}

// bodyStructure describes what is stored: the flattened body as at most two
// synthetic parts, then one part per message_part row.
func TestBodyStructureDescribesTheStoredParts(t *testing.T) {
	read := emailRead{
		hasBody: true,
		body:    store.MessageBody{Text: "Hi Ana", HTML: "<p>Hi Ana</p>"},
		parts: []store.MessagePart{{
			ID:          31,
			ContentType: "image/png",
			Filename:    strptr("logo.png"),
			ContentID:   strptr("<logo@example.com>"),
			Disposition: "inline",
			Size:        i32ptr(120),
			Inline:      true,
		}},
	}

	leaf := `{"blobId":null,"charset":%s,"cid":%s,"disposition":%s,"headers":null,` +
		`"language":null,"location":null,"name":%s,"partId":%s,"size":%d,"type":%s}`
	want := `{"blobId":null,"charset":null,"cid":null,"disposition":null,"headers":null,` +
		`"language":null,"location":null,"name":null,"partId":null,"size":139,` +
		`"subParts":[` +
		fmt.Sprintf(leaf, `"utf-8"`, `null`, `null`, `null`, `"text"`, 6, `"text/plain"`) + `,` +
		fmt.Sprintf(leaf, `"utf-8"`, `null`, `null`, `null`, `"html"`, 13, `"text/html"`) + `,` +
		fmt.Sprintf(leaf, `null`, `"logo@example.com"`, `"inline"`, `"logo.png"`, `"31"`, 120, `"image/png"`) +
		`],"type":"multipart/mixed"}`

	if got := marshal(t, bodyStructure(read, nil)); got != want {
		t.Errorf("bodyStructure\n got: %s\nwant: %s", got, want)
	}
}

// A part is cut to the properties bodyProperties names, with partId always
// there (EmailMapper.php:452-490).
func TestBodyStructureFollowsBodyProperties(t *testing.T) {
	read := emailRead{hasBody: true, body: store.MessageBody{Text: "Hi Ana"}}

	got := marshal(t, bodyStructure(read, []string{"partId", "type", "size"}))
	want := `{"partId":"text","size":6,"type":"text/plain"}`
	if got != want {
		t.Errorf("filtered part\n got: %s\nwant: %s", got, want)
	}
}

// A message with no stored part has no tree to publish, and one with a single
// part publishes that part rather than a container around it.
func TestBodyStructureForAnEmptyAndASinglePartMessage(t *testing.T) {
	if got := bodyStructure(emailRead{hasBody: true}, nil); got != nil {
		t.Errorf("no parts = %v, want null", got)
	}

	one := emailRead{hasBody: true, body: store.MessageBody{Text: "Hi Ana"}}
	got := marshal(t, bodyStructure(one, nil))
	if !strings.Contains(got, `"partId":"text"`) || strings.Contains(got, "subParts") {
		t.Errorf("single part = %s, want the part itself", got)
	}
}

// inReplyTo and references are bare Message-IDs, and null when the list is
// empty or unreadable.
func TestMessageIDList(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want string
	}{
		{name: "brackets stripped", raw: `["<a@example.com>","b@example.com"]`, want: `["a@example.com","b@example.com"]`},
		{name: "an empty list", raw: `[]`, want: `null`},
		{name: "no column at all", raw: ``, want: `null`},
		{name: "an empty entry", raw: `["<>"]`, want: `null`},
		{name: "not a list", raw: `{"a":1}`, want: `null`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := marshal(t, messageIDList([]byte(tc.raw))); got != tc.want {
				t.Errorf("messageIDList = %s, want %s", got, tc.want)
			}
		})
	}
}

// keywords ignores a flags column that is not a string list rather than failing
// the whole answer.
func TestKeywordsFromTimestampsAndFlags(t *testing.T) {
	seen := time.Date(2026, 5, 5, 5, 5, 5, 0, time.UTC)

	cases := []struct {
		name  string
		row   store.MessageRow
		want  string
		empty bool
	}{
		{name: "no timestamps and no flags", row: store.MessageRow{Flags: []byte(`[]`)}, empty: true},
		{name: "seen only", row: store.MessageRow{SeenAt: timeptr(seen), Flags: []byte(`[]`)}, want: `{"$seen":true}`},
		{name: "answered from flags", row: store.MessageRow{Flags: []byte(`["\\Answered"]`)}, want: `{"$answered":true}`},
		{name: "a flags column that is not a list", row: store.MessageRow{Flags: []byte(`{"a":1}`)}, empty: true},
		{name: "no flags column at all", row: store.MessageRow{}, empty: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := marshal(t, keywords(tc.row))
			if tc.empty && got != `{}` {
				t.Errorf("keywords = %s, want {}", got)
			}
			if tc.want != "" && got != tc.want {
				t.Errorf("keywords = %s, want %s", got, tc.want)
			}
		})
	}
}

// handler is the Handler the envelope tests use. Every case below fails before
// the store is touched, so the pool may be nil.
func handler() *Handler {
	return &Handler{AccountList: []jmapserver.Account{{ID: jmap.ID("1"), Name: "Ana"}}}
}

func TestHandleRejectsAMissingOrForeignAccount(t *testing.T) {
	cases := []struct {
		name    string
		args    string
		code    string
		message string
	}{
		{
			name:    "no accountId",
			args:    `{}`,
			code:    CodeInvalidArguments,
			message: `A string "accountId" is required.`,
		},
		{
			name:    "a null accountId",
			args:    `{"accountId":null}`,
			code:    CodeInvalidArguments,
			message: `A string "accountId" is required.`,
		},
		{
			name:    "a numeric accountId, which PHP's is_string rejects",
			args:    `{"accountId":1}`,
			code:    CodeInvalidArguments,
			message: `A string "accountId" is required.`,
		},
		{
			name:    "an account this handler does not serve",
			args:    `{"accountId":"99"}`,
			code:    CodeAccountNotFound,
			message: `No account "99" for this user.`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := handler().Handle("Email/query", json.RawMessage(tc.args))

			assertMethodError(t, err, tc.code, tc.message)
		})
	}
}

func TestEmailGetRejectsItsEnvelope(t *testing.T) {
	cases := []struct {
		name    string
		args    string
		code    string
		message string
	}{
		{
			name:    "a missing ids",
			args:    `{"accountId":"1"}`,
			code:    CodeRequestTooLarge,
			message: `"ids" is required for Email/get; use Email/query to select them.`,
		},
		{
			name:    "a null ids",
			args:    `{"accountId":"1","ids":null}`,
			code:    CodeRequestTooLarge,
			message: `"ids" is required for Email/get; use Email/query to select them.`,
		},
		{
			name:    "ids that are not an array",
			args:    `{"accountId":"1","ids":7}`,
			code:    CodeInvalidArguments,
			message: `"ids" must be an array.`,
		},
		{
			name:    "properties that are not an array",
			args:    `{"accountId":"1","ids":[],"properties":"subject"}`,
			code:    CodeInvalidArguments,
			message: `"properties" must be an array or null.`,
		},
		{
			name:    "bodyProperties that are not an array",
			args:    `{"accountId":"1","ids":[],"bodyProperties":"text"}`,
			code:    CodeInvalidArguments,
			message: `"bodyProperties" must be an array or null.`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := handler().Handle("Email/get", json.RawMessage(tc.args))

			assertMethodError(t, err, tc.code, tc.message)
		})
	}
}

func TestEmailGetCapsTheIDs(t *testing.T) {
	ids := make([]string, maxObjectsPerGet+1)
	for i := range ids {
		ids[i] = `"1"`
	}
	args := `{"accountId":"1","ids":[` + strings.Join(ids, ",") + `]}`

	_, err := handler().Handle("Email/get", json.RawMessage(args))

	assertMethodError(t, err, CodeRequestTooLarge, "At most 500 ids per Email/get.")
}

// The query envelope is checked before anything is read, so a bad filter type
// answers with the envelope's own text.
func TestEmailQueryReportsTheEnvelopeError(t *testing.T) {
	cases := []struct {
		name    string
		args    string
		code    string
		message string
	}{
		{
			name:    "a filter that is not an object",
			args:    `{"accountId":"1","filter":"inMailbox"}`,
			code:    "invalidArguments",
			message: `"filter" must be an object or null.`,
		},
		{
			name:    "a negative position",
			args:    `{"accountId":"1","position":-1}`,
			code:    "invalidArguments",
			message: `"position" must be a non-negative integer.`,
		},
		{
			name:    "an anchor",
			args:    `{"accountId":"1","anchor":"abc"}`,
			code:    "unsupportedFilter",
			message: `Anchor-based paging is not supported; use "position".`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := handler().Handle("Email/query", json.RawMessage(tc.args))

			assertMethodError(t, err, tc.code, tc.message)
		})
	}
}

// An unregistered method is refused before any account is resolved, so it needs
// no accountId (JmapProcessor.php:47-53). Every standard method the port knows
// about is registered now, so the name here is one no server will ever answer.
func TestHandleAnswersAnUnknownMethod(t *testing.T) {
	for _, args := range []string{`{"accountId":"1"}`, `{}`} {
		_, err := handler().Handle("Email/nonsense", json.RawMessage(args))

		assertMethodError(t, err, CodeUnknownMethod, "")
	}
}

func TestCapabilitiesAndAccounts(t *testing.T) {
	h := handler()

	capabilities := h.Capabilities()
	if len(capabilities) != 1 || capabilities[0] != CapabilityURI {
		t.Errorf("capabilities = %v, want [%s]", capabilities, CapabilityURI)
	}

	if accounts := h.Accounts(); len(accounts) != 1 || accounts[0].ID != "1" {
		t.Errorf("accounts = %v, want one account 1", accounts)
	}
}

func assertMethodError(t *testing.T, err error, code, message string) {
	t.Helper()

	if err == nil {
		t.Fatalf("Handle answered no error, want %s", code)
	}

	methodErr, ok := err.(*MethodError)
	if !ok {
		t.Fatalf("error %v is not a *MethodError", err)
	}

	if methodErr.Type != code {
		t.Errorf("type = %q, want %q", methodErr.Type, code)
	}
	if message != "" && methodErr.Description != message {
		t.Errorf("description = %q, want %q", methodErr.Description, message)
	}
}
