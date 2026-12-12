package sendqueue

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"mime"
	"strings"
	"time"

	"github.com/muava12/pl_mail/server/internal/compose"
	"github.com/muava12/pl_mail/server/internal/store"
)

// Assembling the message the transport hands over: the headers a submission
// server needs, the body with the account's signature once, and one MIME part per
// attached file.
//
// The draft is not the message. A draft is what a person is still editing and is
// stored as three columns; this is what leaves the mailbox, so the signature is
// appended here rather than saved into the draft — which is also why an edit can
// never produce a second copy of it (compose.AppendSignature is idempotent on top
// of that, for a retried send).

// blobReader is the read half of internal/blob. An interface rather than the store
// itself so a test can prove the assembly without a directory.
type blobReader interface {
	Read(rel string) ([]byte, error)
}

// attachment is one part read from disk, ready to be encoded.
type attachment struct {
	filename    string
	contentType string
	data        []byte
}

// BuildMessage composes the RFC 5322 message for one send request. An attachment
// whose bytes are gone fails the assembly: a message sent without the file its
// sender attached is worse than a send that reports why it did not happen.
func BuildMessage(p store.PendingSubmission, blobs blobReader) ([]byte, error) {
	files, err := readAttachments(p.Attachments, blobs)
	if err != nil {
		return nil, err
	}

	body := compose.AppendSignature(p.Body, p.Signature)

	var b strings.Builder
	writeHeader(&b, "From", p.From)
	if len(p.To) > 0 {
		writeHeader(&b, "To", strings.Join(p.To, ", "))
	}
	if len(p.Cc) > 0 {
		writeHeader(&b, "Cc", strings.Join(p.Cc, ", "))
	}
	writeHeader(&b, "Subject", p.Subject)
	// A row that says it is an autoresponse says so on the wire too (RFC 3834).
	// Without this the vacation responder's own reply would look like a message a
	// person typed, and a correspondent's client would answer it.
	if p.AutoSubmitted != "" {
		writeHeader(&b, "Auto-Submitted", p.AutoSubmitted)
	}
	writeThreading(&b, p.InReplyTo, p.References)
	writeHeader(&b, "Date", time.Now().UTC().Format(time.RFC1123Z))
	writeHeader(&b, "MIME-Version", "1.0")

	if len(files) == 0 {
		writeHeader(&b, "Content-Type", "text/plain; charset=utf-8")
		writeHeader(&b, "Content-Transfer-Encoding", "8bit")
		b.WriteString("\r\n")
		b.WriteString(crlfText(body))
		return []byte(b.String()), nil
	}

	boundary, err := newBoundary()
	if err != nil {
		return nil, err
	}
	writeHeader(&b, "Content-Type", fmt.Sprintf("multipart/mixed; boundary=%q", boundary))
	b.WriteString("\r\n")

	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: 8bit\r\n\r\n")
	b.WriteString(crlfText(body))

	for _, file := range files {
		b.WriteString("\r\n--" + boundary + "\r\n")
		b.WriteString("Content-Type: " + mediaType(file.contentType, "name", file.filename) + "\r\n")
		b.WriteString("Content-Disposition: " + mime.FormatMediaType("attachment",
			map[string]string{"filename": file.filename}) + "\r\n")
		b.WriteString("Content-Transfer-Encoding: base64\r\n\r\n")
		b.WriteString(wrapBase64(file.data))
	}
	b.WriteString("\r\n--" + boundary + "--\r\n")

	return []byte(b.String()), nil
}

// readAttachments loads each attached file's bytes.
func readAttachments(parts []store.PendingAttachment, blobs blobReader) ([]attachment, error) {
	out := make([]attachment, 0, len(parts))
	for _, part := range parts {
		if part.Path == "" || blobs == nil {
			return nil, fmt.Errorf("attachment %q has no stored bytes", part.Filename)
		}
		data, err := blobs.Read(part.Path)
		if err != nil {
			return nil, fmt.Errorf("attachment %q: %w", part.Filename, err)
		}
		contentType := part.ContentType
		if contentType == "" {
			contentType = "application/octet-stream"
		}
		out = append(out, attachment{
			filename:    part.Filename,
			contentType: contentType,
			data:        data,
		})
	}
	return out, nil
}

// writeThreading writes In-Reply-To and References, the two headers another mail
// client threads a reply by (#91).
//
// Nothing is written when the draft answers nothing: a message written from
// scratch and a forward both start their own conversation, and a References
// header on either would file it under mail it does not answer.
func writeThreading(b *strings.Builder, inReplyTo, references []string) {
	answered := messageIDs(inReplyTo)
	if len(answered) == 0 {
		return
	}
	writeHeader(b, "In-Reply-To", angleIDs(answered))
	writeHeader(b, "References", angleIDs(referencesOf(references, answered)))
}

// referencesOf is the chain a reply carries: the ancestors the draft already
// names, in their order, then the message it answers at the end (RFC 5322 3.6.4).
//
// An id is kept once. Replying to the same message twice, or to a message whose
// chain already names itself, must not make the chain longer — the chain is what
// a client walks to place the message, and a repeated id says nothing new.
func referencesOf(references, answered []string) []string {
	chain := make([]string, 0, len(references)+len(answered))
	seen := make(map[string]bool, len(chain))
	for _, id := range append(append([]string{}, references...), answered...) {
		id = strings.TrimSpace(strings.Trim(id, "<>"))
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		chain = append(chain, id)
	}
	return chain
}

// messageIDs reads the ids of a stored header chain, dropping the empties and the
// brackets a client may have kept.
func messageIDs(ids []string) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		if id = strings.TrimSpace(strings.Trim(id, "<>")); id != "" {
			out = append(out, id)
		}
	}
	return out
}

// angleIDs renders ids as one header value. The angle brackets are the msg-id
// delimiters of RFC 5322 3.6.2, and the stored column holds the bare id.
func angleIDs(ids []string) string {
	bracketed := make([]string, 0, len(ids))
	for _, id := range ids {
		bracketed = append(bracketed, "<"+id+">")
	}
	return strings.Join(bracketed, " ")
}

// writeHeader writes one unfolded header line.
//
// The value is stripped of CR and LF, which is not cosmetic: a subject is text a
// person typed, and a newline in it would otherwise end the header and start
// another one — "Subject: hi\r\nBcc: everyone" would send the copy the sender never
// asked for.
func writeHeader(b *strings.Builder, name, value string) {
	value = strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(value)
	b.WriteString(name + ": " + value + "\r\n")
}

// crlfText renders the body with the line endings a message carries. A text body
// always ends with exactly one CRLF, so the closing boundary does not land on the
// last line of the person's text.
func crlfText(body string) string {
	text := strings.ReplaceAll(body, "\r\n", "\n")
	text = strings.TrimRight(text, "\n")
	if text == "" {
		return "\r\n"
	}
	return strings.ReplaceAll(text, "\n", "\r\n") + "\r\n"
}

// mediaType renders a part's declared type with its name parameter, and refuses to
// render a type that would end the header.
func mediaType(contentType, parameter, value string) string {
	contentType = strings.NewReplacer("\r", "", "\n", "").Replace(contentType)
	if rendered := mime.FormatMediaType(contentType, map[string]string{parameter: value}); rendered != "" {
		return rendered
	}
	return "application/octet-stream"
}

// wrapBase64 encodes a file for a MIME part at the 76 columns the format expects.
func wrapBase64(data []byte) string {
	encoded := base64.StdEncoding.EncodeToString(data)
	var b strings.Builder
	for len(encoded) > 76 {
		b.WriteString(encoded[:76] + "\r\n")
		encoded = encoded[76:]
	}
	if encoded != "" {
		b.WriteString(encoded)
	}
	return b.String()
}

// newBoundary makes a boundary no part can contain by accident.
func newBoundary() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("boundary: %w", err)
	}
	return "plmail-" + hex.EncodeToString(raw[:]), nil
}
