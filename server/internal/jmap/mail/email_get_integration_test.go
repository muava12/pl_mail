//go:build integration

package mail

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/blob"
	"github.com/muava12/pl_mail/server/internal/mailparse"
)

// The body, the cc, the dates and the threading headers Email/get publishes,
// against one real row (issue #186).
//
// The assertion is the whole Email object as it reaches the client, because the
// bug was a property nobody filled: a client could list messages but could not
// render one.

// onePartMessage is the seeded message: a text part, an HTML part and one
// attachment, which is every kind of part this storage has.
func onePartMessage(pdf []byte) mailparse.Parsed {
	sent := time.Date(2026, 12, 10, 9, 3, 4, 0, time.UTC)

	return mailparse.Parsed{
		MessageID:      "reply@plmail.test",
		Subject:        "Quarterly invoice",
		FromAddress:    "billing@example.com",
		FromName:       "Billing",
		To:             []string{"Ana <ana@example.com>"},
		Cc:             []string{"Accounts <accounts@example.com>"},
		InReplyTo:      []string{"<parent@plmail.test>"},
		References:     []string{"<root@plmail.test>", "<parent@plmail.test>"},
		Date:           sent,
		Text:           "Hi Ana, the invoice is attached.",
		HTML:           "<p>Hi Ana, the invoice is attached.</p>",
		BodyHTMLSafe:   "<p>Hi Ana, the invoice is attached.</p>",
		Preview:        "Hi Ana, the invoice is attached.",
		Size:           4096,
		HasAttachments: true,
		Parts: []mailparse.Part{{
			ContentType: "application/pdf",
			Filename:    "invoice.pdf",
			Disposition: "attachment",
			Size:        len(pdf),
			Bytes:       pdf,
		}},
	}
}

func TestEmailGetPublishesTheStoredBody(t *testing.T) {
	ctx := context.Background()
	h, s, accountID, mailboxID := mailboxFixture(t)
	h.Blobs = &blob.Store{Dir: t.TempDir()}

	pdf := []byte("%PDF-1.4 an invoice")
	messageID, err := s.SaveMessage(ctx, mailboxID, accountID, 1, onePartMessage(pdf))
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	var partID int32
	if err := s.DB().QueryRow(ctx,
		`SELECT id FROM message_part WHERE message_id = $1`, messageID).Scan(&partID); err != nil {
		t.Fatalf("read part id: %v", err)
	}

	// One get that asks for everything the issue lists. The fetch flags are what
	// bring the bytes, and bodyProperties is unset, so every BodyPart property
	// comes back.
	answer := call(t, h, "Email/get", map[string]any{
		"accountId":           itoa(accountID),
		"ids":                 []any{itoa(messageID)},
		"fetchTextBodyValues": true,
		"fetchHTMLBodyValues": true,
		"properties": []any{
			"id", "threadId", "mailboxIds", "keywords", "size", "subject", "from", "to", "cc",
			"replyTo", "inReplyTo", "references", "sentAt", "receivedAt", "preview",
			"hasAttachment", "bodyStructure", "bodyValues",
		},
	})

	list, ok := answer["list"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("list = %v, want one Email", answer["list"])
	}

	// The attachment's part id is in the answer, so it is read from the row.
	leaf := `{"blobId":null,"charset":%s,"cid":%s,"disposition":%s,"headers":null,` +
		`"language":null,"location":null,"name":%s,"partId":%s,"size":%d,"type":%s}`

	text := "Hi Ana, the invoice is attached."
	html := "<p>Hi Ana, the invoice is attached.</p>"
	structure := `{"blobId":null,"charset":null,"cid":null,"disposition":null,"headers":null,` +
		`"language":null,"location":null,"name":null,"partId":null,"size":%d,"subParts":[` +
		fmt.Sprintf(leaf, `"utf-8"`, `null`, `null`, `null`, `"text"`, len(text), `"text/plain"`) + `,` +
		fmt.Sprintf(leaf, `"utf-8"`, `null`, `null`, `null`, `"html"`, len(html), `"text/html"`) + `,` +
		fmt.Sprintf(leaf, `null`, `null`, `"attachment"`, `"invoice.pdf"`, `"`+itoa(partID)+`"`, len(pdf), `"application/pdf"`) +
		`],"type":"multipart/mixed"}`

	// The two body strings as the response carries them, HTML escapes and all.
	textValue := marshal(t, text)
	htmlValue := marshal(t, html)

	want := fmt.Sprintf(`{"bodyStructure":`+structure+`,`+
		`"bodyValues":{"html":{"isEncodingProblem":false,"isTruncated":false,"value":`+htmlValue+`},`+
		`"text":{"isEncodingProblem":false,"isTruncated":false,"value":`+textValue+`}},`+
		`"cc":[{"email":"accounts@example.com","name":"Accounts"}],`+
		`"from":[{"email":"billing@example.com","name":"Billing"}],"hasAttachment":true,`+
		`"id":"%d","inReplyTo":["parent@plmail.test"],"keywords":{},`+
		`"mailboxIds":{},"preview":"Hi Ana, the invoice is attached.",`+
		`"receivedAt":"2026-12-10T09:03:04Z",`+
		`"references":["root@plmail.test","parent@plmail.test"],"replyTo":null,`+
		`"sentAt":"2026-12-10T09:03:04Z","size":4096,"subject":"Quarterly invoice",`+
		`"threadId":null,`+
		`"to":[{"email":"ana@example.com","name":"Ana"}]}`,
		len(text)+len(html)+len(pdf), messageID)

	got := marshal(t, list[0])
	if got != want {
		t.Errorf("Email object\n got: %s\nwant: %s", got, want)
	}
}

// A get with no properties is the answer a client that sends only ids reads. It
// publishes no bodyStructure and an empty bodyValues, and reads no body: the
// bytes are for the client that asks for them.
func TestEmailGetWithNoPropertiesReadsNoBody(t *testing.T) {
	ctx := context.Background()
	h, s, accountID, mailboxID := mailboxFixture(t)

	messageID, err := s.SaveMessage(ctx, mailboxID, accountID, 1, onePartMessage([]byte("%PDF-1.4")))
	if err != nil {
		t.Fatalf("save message: %v", err)
	}

	answer := call(t, h, "Email/get", map[string]any{
		"accountId": itoa(accountID),
		"ids":       []any{itoa(messageID)},
	})

	list, ok := answer["list"].([]any)
	if !ok || len(list) != 1 {
		t.Fatalf("list = %v, want one Email", answer["list"])
	}

	email, ok := list[0].(map[string]any)
	if !ok {
		t.Fatalf("Email = %v, want an object", list[0])
	}

	if _, present := email["bodyStructure"]; present {
		t.Errorf("bodyStructure = %v, want it absent: nobody asked for it", email["bodyStructure"])
	}
	if values, ok := email["bodyValues"].(map[string]any); !ok || len(values) != 0 {
		t.Errorf("bodyValues = %v, want an empty object", email["bodyValues"])
	}
}
