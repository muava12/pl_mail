package sendqueue

import (
	"encoding/base64"
	"io"
	"mime"
	"mime/multipart"
	"strings"
	"testing"

	"github.com/muava12/pl_mail/server/internal/mailparse"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The message handed to the transport is assembled here, without a database or an
// SMTP conversation: the headers a reply-all carries, the signature appended once,
// and one base64 part per attached file.

type files map[string][]byte

func (f files) Read(rel string) ([]byte, error) {
	data, ok := f[rel]
	if !ok {
		return nil, io.ErrUnexpectedEOF
	}
	return data, nil
}

func submission() store.PendingSubmission {
	return store.PendingSubmission{
		MessageID: 7,
		AccountID: 3,
		From:      "ada@example.test",
		To:        []string{"priya@example.test", "ops@example.test"},
		Cc:        []string{"team@example.test"},
		Subject:   "Quarterly numbers",
		Body:      "Here they are.\n\nOn Wed, Mar 4, 2026 at 3:07 pm, Priya wrote:\n> the old numbers",
	}
}

// splitMessage divides the assembled bytes into its header block and its body, the
// way a receiving server does before it parses either.
func splitMessage(t *testing.T, raw []byte) (string, string) {
	t.Helper()
	text := string(raw)
	index := strings.Index(text, "\r\n\r\n")
	if index < 0 {
		t.Fatalf("assembled message has no header block:\n%s", text)
	}
	return text[:index], text[index+4:]
}

// A reply-all carries the Cc it was written with, and the body the person typed.
func TestMessageCarriesCcAndTheBody(t *testing.T) {
	raw, err := BuildMessage(submission(), nil)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	header, body := splitMessage(t, raw)

	for _, want := range []string{
		"Cc: team@example.test",
		"To: priya@example.test, ops@example.test",
		"Subject: Quarterly numbers",
		"Content-Type: text/plain; charset=utf-8",
	} {
		if !strings.Contains(header, want) {
			t.Errorf("header is missing %q:\n%s", want, header)
		}
	}
	if !strings.Contains(body, "> the old numbers") {
		t.Errorf("body lost the quote:\n%s", body)
	}
}

// The signature is appended once, however often the message is assembled: a send
// that fails and is retried builds the same message again.
func TestMessageAppendsTheSignatureOnce(t *testing.T) {
	p := submission()
	p.Signature = "Ada Lovelace\nada@example.test"

	first, err := BuildMessage(p, nil)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	if got := strings.Count(string(first), "Ada Lovelace"); got != 1 {
		t.Fatalf("signature appears %d times:\n%s", got, first)
	}

	// A retry hands the queue the same stored body: the signature is added again
	// by the same call, and the count must not move.
	second, err := BuildMessage(p, nil)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	if got := strings.Count(string(second), "Ada Lovelace"); got != 1 {
		t.Fatalf("after a retry the signature appears %d times:\n%s", got, second)
	}
}

// A body that already ends with the sign-off is not signed twice, which is what a
// person who typed their own signature block would otherwise get.
func TestMessageDoesNotSignABodyThatIsAlreadySigned(t *testing.T) {
	p := submission()
	p.Signature = "Ada"
	p.Body = "Hello.\n\n-- \nAda\n"

	raw, err := BuildMessage(p, nil)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	if got := strings.Count(string(raw), "Ada"); got != 1 {
		t.Fatalf("signature appears %d times:\n%s", got, raw)
	}
}

// Each attached file is its own part, with the name the sender gave it and the
// bytes it was uploaded with.
func TestMessageCarriesEachAttachmentAsItsOwnPart(t *testing.T) {
	p := submission()
	p.Attachments = []store.PendingAttachment{
		{Path: "a", Filename: "numbers.csv", ContentType: "text/csv"},
		{Path: "b", Filename: "logo.png", ContentType: "image/png"},
	}
	blobs := files{
		"a": []byte("quarter,total\nQ1,10\n"),
		"b": []byte{0x89, 0x50, 0x4e, 0x47},
	}

	raw, err := BuildMessage(p, blobs)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	header, body := splitMessage(t, raw)

	mediaType, parameters, err := mime.ParseMediaType(valueOf(t, header, "Content-Type"))
	if err != nil || mediaType != "multipart/mixed" {
		t.Fatalf("Content-Type = %q (%v), want multipart/mixed", mediaType, err)
	}
	boundary, ok := parameters["boundary"]
	if !ok || boundary == "" {
		t.Fatalf("no boundary in %q", header)
	}

	reader := multipart.NewReader(strings.NewReader(body), boundary)
	parts := readParts(t, reader)
	if len(parts) != 3 {
		t.Fatalf("%d parts, want the text and two files", len(parts))
	}
	if !strings.Contains(parts[0].body, "Here they are.") {
		t.Errorf("first part is not the body: %q", parts[0].body)
	}
	if parts[1].filename != "numbers.csv" || parts[2].filename != "logo.png" {
		t.Errorf("filenames = %q and %q", parts[1].filename, parts[2].filename)
	}
	if decoded := decodeBase64(t, parts[1].body); decoded != string(blobs["a"]) {
		t.Errorf("csv bytes = %q", decoded)
	}
	if decoded := decodeBase64(t, parts[2].body); decoded != string(blobs["b"]) {
		t.Errorf("png bytes = %q", decoded)
	}
	if parts[1].disposition != "attachment" {
		t.Errorf("disposition = %q, want attachment", parts[1].disposition)
	}
}

// A file whose bytes are gone stops the send. A message without the file its
// sender attached is worse than a send that reports why it did not happen.
func TestMessageRefusesAMissingAttachment(t *testing.T) {
	p := submission()
	p.Attachments = []store.PendingAttachment{{Path: "gone", Filename: "numbers.csv", ContentType: "text/csv"}}

	if _, err := BuildMessage(p, files{}); err == nil {
		t.Fatal("assembly accepted an attachment with no bytes")
	}
	if _, err := BuildMessage(p, nil); err == nil {
		t.Fatal("assembly accepted an attachment with no blob reader")
	}
}

// A newline in the subject is a header injection, not a line break: the queue
// flattens it rather than starting a second header.
func TestSubjectCannotStartAnotherHeader(t *testing.T) {
	p := submission()
	p.Subject = "numbers\r\nBcc: everybody@example.test"

	raw, err := BuildMessage(p, nil)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	header, _ := splitMessage(t, raw)
	for _, line := range strings.Split(header, "\r\n") {
		if strings.HasPrefix(line, "Bcc:") {
			t.Fatalf("the subject added a header:\n%s", header)
		}
	}
	if !strings.Contains(header, "Subject: numbers Bcc: everybody@example.test") {
		t.Errorf("subject was not flattened:\n%s", header)
	}
}

// part is what the test reads back out of the assembled multipart body.
type part struct {
	header      string
	filename    string
	disposition string
	body        string
}

func readParts(t *testing.T, reader *multipart.Reader) []part {
	t.Helper()
	out := []part{}
	for {
		next, err := reader.NextPart()
		if err == io.EOF {
			return out
		}
		if err != nil {
			t.Fatalf("read part: %v", err)
		}
		data, err := io.ReadAll(next)
		if err != nil {
			t.Fatalf("read part body: %v", err)
		}
		disposition, parameters, _ := mime.ParseMediaType(next.Header.Get("Content-Disposition"))
		out = append(out, part{
			header:      next.Header.Get("Content-Type"),
			filename:    parameters["filename"],
			disposition: disposition,
			body:        string(data),
		})
	}
}

func decodeBase64(t *testing.T, body string) string {
	t.Helper()
	decoded, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(body, "\r\n", ""))
	if err != nil {
		t.Fatalf("base64: %v", err)
	}
	return string(decoded)
}

func valueOf(t *testing.T, header, name string) string {
	t.Helper()
	for _, line := range strings.Split(header, "\r\n") {
		if strings.HasPrefix(line, name+": ") {
			return strings.TrimPrefix(line, name+": ")
		}
	}
	t.Fatalf("no %s header in:\n%s", name, header)
	return ""
}

// parseAssembled reads the assembled bytes back the way a receiving client does.
// The assertions below read the same headers that client threads by, so a header
// the assembly does not really write cannot pass them.
func parseAssembled(t *testing.T, p store.PendingSubmission) mailparse.Parsed {
	t.Helper()
	raw, err := BuildMessage(p, nil)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	parsed, err := mailparse.Parse(raw)
	if err != nil {
		t.Fatalf("parse assembled message: %v", err)
	}
	return parsed
}

// A reply names the message it answers, in In-Reply-To and at the end of
// References. Without both, Gmail, Outlook and Apple Mail show the reply as a new
// conversation (#91).
func TestReplyCarriesInReplyToAndReferences(t *testing.T) {
	p := submission()
	p.InReplyTo = []string{"parent@example.test"}

	header, _ := splitMessage(t, mustBuild(t, p))
	if got, want := valueOf(t, header, "In-Reply-To"), "<parent@example.test>"; got != want {
		t.Errorf("In-Reply-To = %q, want %q", got, want)
	}
	if got, want := valueOf(t, header, "References"), "<parent@example.test>"; got != want {
		t.Errorf("References = %q, want %q", got, want)
	}
}

// A reply to a message that already has a chain keeps that chain in order and puts
// the message answered last, which is what RFC 5322 3.6.4 asks a client to walk.
func TestReplyKeepsTheChainAndAppendsTheParent(t *testing.T) {
	p := submission()
	p.InReplyTo = []string{"parent@example.test"}
	p.References = []string{"root@example.test", "middle@example.test"}

	header, _ := splitMessage(t, mustBuild(t, p))
	if got, want := valueOf(t, header, "In-Reply-To"), "<parent@example.test>"; got != want {
		t.Errorf("In-Reply-To = %q, want %q", got, want)
	}
	want := "<root@example.test> <middle@example.test> <parent@example.test>"
	if got := valueOf(t, header, "References"); got != want {
		t.Errorf("References = %q, want %q", got, want)
	}
}

// A forward starts its own conversation, so it carries neither header even when
// the message it forwards has a chain of its own.
func TestForwardCarriesNoThreadingHeaders(t *testing.T) {
	p := submission()
	p.Body = "\n\n---------- Forwarded message ----------\nFrom: priya@example.test\n\nold text"

	header, _ := splitMessage(t, mustBuild(t, p))
	for _, name := range []string{"In-Reply-To", "References"} {
		if strings.Contains(header, name+":") {
			t.Errorf("a forward carries %s:\n%s", name, header)
		}
	}

	parsed := parseAssembled(t, p)
	if len(parsed.InReplyTo) != 0 || len(parsed.References) != 0 {
		t.Errorf("parsed forward has In-Reply-To %v and References %v, want neither",
			parsed.InReplyTo, parsed.References)
	}
}

// Replying to the same message twice produces the same headers, and a chain that
// already names the message answered does not gain a second copy of it: a longer
// chain says nothing new and a client that walks it would see a message answering
// itself.
func TestRepeatedReplyDoesNotDuplicateTheParent(t *testing.T) {
	p := submission()
	p.InReplyTo = []string{"parent@example.test"}
	p.References = []string{"root@example.test", "parent@example.test"}

	first := parseAssembled(t, p)
	second := parseAssembled(t, p)

	wantRefs := []string{"root@example.test", "parent@example.test"}
	for name, parsed := range map[string]mailparse.Parsed{"first": first, "second": second} {
		if got := strings.Join(parsed.InReplyTo, " "); got != "parent@example.test" {
			t.Errorf("%s send: In-Reply-To = %q, want parent@example.test", name, got)
		}
		if got := strings.Join(parsed.References, " "); got != strings.Join(wantRefs, " ") {
			t.Errorf("%s send: References = %v, want %v", name, parsed.References, wantRefs)
		}
	}
}

// mustBuild assembles the message or fails the test.
func mustBuild(t *testing.T, p store.PendingSubmission) []byte {
	t.Helper()
	raw, err := BuildMessage(p, nil)
	if err != nil {
		t.Fatalf("BuildMessage: %v", err)
	}
	return raw
}
