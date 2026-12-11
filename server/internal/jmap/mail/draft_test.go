package mail

import (
	"encoding/json"
	"testing"

	"github.com/muava12/pl_mail/server/internal/store"
)

// The payload a composer sends is checked here, without a database: what a
// create stores and what an update leaves alone are the two things this slice
// answers, and both are decided before any row is touched.

func TestDraftFromCreateReadsTheComposerPayload(t *testing.T) {
	raw := json.RawMessage(`{
		"mailboxIds": {"7": true},
		"keywords": {"$draft": true},
		"subject": "Quarterly numbers",
		"to": [{"name": "Priya Raman", "email": "priya@example.test"}],
		"cc": [{"email": "ops@example.test"}],
		"bodyValues": {"body": {"value": "Here are the numbers."}},
		"textBody": [{"partId": "body", "type": "text/plain"}]
	}`)

	props, fields, err := draftFromCreate(raw)
	if err != nil {
		t.Fatalf("draftFromCreate: %v", err)
	}
	if len(props.MailboxIDs) != 1 || !props.MailboxIDs["7"] {
		t.Errorf("mailboxIds = %v, want the one the client named", props.MailboxIDs)
	}

	got := fields.apply(store.Draft{})
	if got.Subject != "Quarterly numbers" {
		t.Errorf("subject = %q", got.Subject)
	}
	if got.Body != "Here are the numbers." {
		t.Errorf("body = %q", got.Body)
	}
	if len(got.To) != 1 || got.To[0].Address != "priya@example.test" || got.To[0].Name != "Priya Raman" {
		t.Errorf("to = %+v", got.To)
	}
	if len(got.Cc) != 1 || got.Cc[0].Address != "ops@example.test" {
		t.Errorf("cc = %+v", got.Cc)
	}
}

// A create that does not say $draft would become an ordinary message in the
// inbox, filed as one that arrived. It is refused instead.
func TestDraftFromCreateRefusesAKeywordlessCreate(t *testing.T) {
	raw := json.RawMessage(`{"subject": "hello", "keywords": {"$seen": true}}`)

	_, _, err := draftFromCreate(raw)
	assertMethodError(t, err, "invalidProperties", "Only a draft can be created: set the $draft keyword.")
}

// One body part and no textBody still has a body: refusing it would lose the
// text a person typed.
func TestDraftFromCreateReadsTheOneBodyPart(t *testing.T) {
	raw := json.RawMessage(`{"keywords": {"$draft": true}, "bodyValues": {"text": {"value": "hello"}}}`)

	_, fields, err := draftFromCreate(raw)
	if err != nil {
		t.Fatalf("draftFromCreate: %v", err)
	}
	if fields.body != "hello" {
		t.Errorf("body = %q, want the only part", fields.body)
	}
}

// "address" is the name the stored column uses for an EmailAddress. A client
// written against either spelling must work.
func TestDraftFromCreateReadsAddressAsWellAsEmail(t *testing.T) {
	raw := json.RawMessage(`{"keywords": {"$draft": true}, "to": [{"address": "a@example.test"}]}`)

	_, fields, err := draftFromCreate(raw)
	if err != nil {
		t.Fatalf("draftFromCreate: %v", err)
	}
	if len(fields.to) != 1 || fields.to[0].Address != "a@example.test" {
		t.Errorf("to = %+v", fields.to)
	}
}

func TestDraftFromCreateRefusesARecipientWithoutAnAddress(t *testing.T) {
	raw := json.RawMessage(`{"keywords": {"$draft": true}, "to": [{"name": "Nobody"}]}`)

	_, _, err := draftFromCreate(raw)
	assertMethodError(t, err, "invalidProperties", "Every recipient needs an email address.")
}

// An update is a patch: a property it does not carry keeps the value the row
// already holds, so fixing the subject does not wipe the body.
func TestDraftFieldsFromPatchKeepsWhatItDoesNotSend(t *testing.T) {
	raw := json.RawMessage(`{"subject": "A better subject"}`)

	fields, err := draftFieldsFromPatch(raw)
	if err != nil {
		t.Fatalf("draftFieldsFromPatch: %v", err)
	}
	if fields.setBody || fields.setTo {
		t.Errorf("patch = %+v, want only the subject set", fields)
	}

	current := store.Draft{
		Subject: "Draft subject",
		To:      []store.DraftAddress{{Address: "priya@example.test"}},
		Body:    "the body that must survive",
	}
	got := fields.apply(current)
	if got.Subject != "A better subject" {
		t.Errorf("subject = %q", got.Subject)
	}
	if got.Body != current.Body {
		t.Errorf("body = %q, want it unchanged", got.Body)
	}
	if len(got.To) != 1 || got.To[0].Address != "priya@example.test" {
		t.Errorf("to = %+v, want it unchanged", got.To)
	}
}

// A patch that carries nothing a person typed is the keyword and mailbox update
// the port already answered.
func TestDraftFieldsFromPatchOfKeywordsOnly(t *testing.T) {
	fields, err := draftFieldsFromPatch(json.RawMessage(`{"keywords": {"$seen": true}}`))
	if err != nil {
		t.Fatalf("draftFieldsFromPatch: %v", err)
	}
	if fields.touched() {
		t.Errorf("fields = %+v, want none", fields)
	}
}

// A submission id names the message it was recorded on, and reading it back
// cannot invent one.
func TestSubmissionIDRoundTrip(t *testing.T) {
	id := submissionID(42)
	if id != "s42" {
		t.Errorf("submissionID(42) = %q", id)
	}

	messageID, ok := parseSubmissionID(id)
	if !ok || messageID != 42 {
		t.Errorf("parseSubmissionID(%q) = %d, %v", id, messageID, ok)
	}
	if _, ok := parseSubmissionID("42"); ok {
		t.Error("parseSubmissionID(\"42\") accepted a bare id")
	}
}

// setArgs is what the browser route hands Email/set. A create carries $draft and
// its body as one body part; an update carries the same properties against an
// id, so the two cannot drift apart.
func TestSetArgsBuildsTheJmapPayload(t *testing.T) {
	subject := "Hi"
	body := "hello"

	var create map[string]map[string]json.RawMessage
	if err := json.Unmarshal(setArgs(draftInput{Subject: &subject, Body: &body}, ""), &create); err != nil {
		t.Fatalf("unmarshal create: %v", err)
	}
	var props struct {
		Keywords   map[string]bool `json:"keywords"`
		Subject    string          `json:"subject"`
		BodyValues map[string]struct {
			Value string `json:"value"`
		} `json:"bodyValues"`
		TextBody []struct {
			PartID string `json:"partId"`
		} `json:"textBody"`
	}
	if err := json.Unmarshal(create["create"]["draft"], &props); err != nil {
		t.Fatalf("unmarshal draft: %v", err)
	}
	if !props.Keywords["$draft"] {
		t.Error("create does not set $draft")
	}
	if props.Subject != "Hi" {
		t.Errorf("subject = %q", props.Subject)
	}
	if props.BodyValues["body"].Value != "hello" {
		t.Errorf("bodyValues = %+v", props.BodyValues)
	}
	if len(props.TextBody) != 1 || props.TextBody[0].PartID != "body" {
		t.Errorf("textBody = %+v, want the body part", props.TextBody)
	}

	var update map[string]map[string]json.RawMessage
	if err := json.Unmarshal(setArgs(draftInput{Subject: &subject}, "9"), &update); err != nil {
		t.Fatalf("unmarshal update: %v", err)
	}
	if _, ok := update["update"]["9"]; !ok {
		t.Errorf("update = %v, want the message id", update)
	}
}
