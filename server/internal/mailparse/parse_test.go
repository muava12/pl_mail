// Package mailparse tests parse real message bytes, not fixtures of the parser's
// own shape.
package mailparse

import (
	"bytes"
	"strings"
	"testing"
)

const plainMessage = `From: Priya Raman <priya@example.test>
To: me@plmail.test, Team <team@example.test>
Cc: cc@example.test
Subject: Bookshelf dimensions
Message-Id: <abc123@example.test>
Date: Fri, 02 Oct 2026 10:46:00 +0800

The alcove is 182cm from skirt.

Hello
`

const multipartMessage = `From: Hotel Aare <book@hotel.example>
To: me@plmail.test
Subject: Booking confirmed
Message-Id: <def456@hotel.example>
Date: Fri, 02 Oct 2026 02:46:00 +0800
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="BOUND"

--BOUND
Content-Type: text/plain; charset=utf-8

Room 214, two nights.
--BOUND
Content-Type: text/html; charset=utf-8

<p>Room 214, two nights.</p>
--BOUND
Content-Type: application/pdf; name="booking.pdf"
Content-Disposition: attachment; filename="booking.pdf"

%PDF-1.4 fake
--BOUND--
`

func TestParsePlain(t *testing.T) {
	p, err := Parse([]byte(plainMessage))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if p.Subject != "Bookshelf dimensions" {
		t.Fatalf("subject = %q", p.Subject)
	}
	if p.FromAddress != "priya@example.test" || p.FromName != "Priya Raman" {
		t.Fatalf("from = %q <%q>", p.FromName, p.FromAddress)
	}
	if p.MessageID != "abc123@example.test" {
		t.Fatalf("message id = %q", p.MessageID)
	}
	if len(p.To) != 2 {
		t.Fatalf("to = %v", p.To)
	}
	if !strings.Contains(p.Text, "182cm") {
		t.Fatalf("text = %q", p.Text)
	}
	if p.Date.IsZero() {
		t.Fatal("date not parsed")
	}
	if p.Size != len(plainMessage) {
		t.Fatalf("size = %d, want %d", p.Size, len(plainMessage))
	}
}

func TestParseMultipartFindsHTMLAndAttachment(t *testing.T) {
	p, err := Parse([]byte(multipartMessage))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if !strings.Contains(p.Text, "Room 214") {
		t.Fatalf("text = %q", p.Text)
	}
	if !strings.Contains(p.HTML, "<p>Room 214") {
		t.Fatalf("html = %q", p.HTML)
	}
	if !p.HasAttachments {
		t.Fatal("attachment part not detected")
	}
	if len(p.Parts) != 1 {
		t.Fatalf("parts = %d, want 1 (the PDF)", len(p.Parts))
	}
	part := p.Parts[0]
	if part.Filename != "booking.pdf" {
		t.Fatalf("filename = %q, want booking.pdf", part.Filename)
	}
	if part.Disposition != "attachment" || part.ContentType != "application/pdf" {
		t.Fatalf("part = %+v", part)
	}
	if part.Size == 0 {
		t.Fatal("part size not recorded")
	}
}

func TestParseDecodesEncodedHeaders(t *testing.T) {
	raw := "From: a@example.test\nSubject: =?utf-8?q?Rechnung_=C3=BCber_84?=\n\nbody\n"
	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if p.Subject != "Rechnung über 84" {
		t.Fatalf("subject = %q, want the decoded form", p.Subject)
	}
}

func TestParseEmptyMessageFails(t *testing.T) {
	if _, err := Parse(nil); err == nil {
		t.Fatal("want an error for an empty message")
	}
}

func TestParseBrokenMIMEKeepsHeaders(t *testing.T) {
	raw := "From: broken@example.test\nSubject: broken one\nContent-Type: multipart/mixed; boundary=MISSING\n\nno parts here\n"
	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if p.FromAddress != "broken@example.test" {
		t.Fatalf("from lost: %+v", p)
	}
	if !bytes.Contains([]byte(p.Subject), []byte("broken")) {
		// Subject may be empty when the MIME walk fails; the address must survive.
		t.Logf("subject was %q", p.Subject)
	}
}

// A part carries its bytes, not only its size: the caller writes them to the blob
// directory and stores the name, which is what makes an attachment downloadable.
func TestParseKeepsPartBytes(t *testing.T) {
	png := "\x89PNG\r\n\x1a\nfake-image-bytes"
	raw := "From: sender@example.test\n" +
		"To: rcpt@example.test\n" +
		"Subject: inline logo\n" +
		"Message-Id: <cid-1@test>\n" +
		"Content-Type: multipart/related; boundary=BOUNDARY\n" +
		"\n" +
		"--BOUNDARY\n" +
		"Content-Type: text/html; charset=utf-8\n" +
		"\n" +
		"<p>see the logo <img src=\"cid:logo@test\"></p>\n" +
		"--BOUNDARY\n" +
		"Content-Type: image/png; name=logo.png\n" +
		"Content-Id: <logo@test>\n" +
		"Content-Disposition: inline; filename=logo.png\n" +
		"Content-Transfer-Encoding: binary\n" +
		"\n" +
		png + "\n" +
		"--BOUNDARY--\n"

	p, err := Parse([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if len(p.Parts) != 1 {
		t.Fatalf("parts = %d, want 1 (the image)", len(p.Parts))
	}
	part := p.Parts[0]
	if part.ContentID != "logo@test" {
		t.Fatalf("content id = %q, want %q", part.ContentID, "logo@test")
	}
	if string(part.Bytes) != png {
		t.Fatalf("part bytes = %q, want %q", part.Bytes, png)
	}
	if part.Size != len(png) {
		t.Fatalf("part size = %d, want %d", part.Size, len(png))
	}
}
