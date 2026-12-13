// Package mailparse turns raw RFC 5322 bytes into the fields the frozen schema
// stores on `message`. It does one thing: headers and the text/HTML bodies. MIME
// parts, attachments and sanitising are later units.
package mailparse

import (
	"bytes"
	"errors"
	"io"
	"mime"
	"net/mail"
	"strings"
	"time"

	gomail "github.com/emersion/go-message/mail"
)

// Part is one non-text MIME part: an attachment or an inline image. The text and
// HTML bodies live on the message itself, as they do in the reference schema.
type Part struct {
	ContentType string
	Filename    string
	ContentID   string
	Disposition string // "attachment" or "inline"
	Size        int
	// Bytes is the decoded part as it arrived, at most 1 MiB. It is carried here
	// because the frozen schema stores a path and a size, not the bytes: the
	// caller writes Bytes under the blob directory and keeps the name it got back
	// (message_part.storage_path). Parse stays free of disk and database work.
	Bytes []byte
}

// Parsed is one message as the store needs it.
type Parsed struct {
	MessageID   string
	Subject     string
	FromAddress string
	FromName    string
	To          []string
	Cc          []string
	InReplyTo   []string
	References  []string
	Date        time.Time
	Text        string
	HTML        string
	// BodyHTMLSafe is HTML after sanitising; empty means nothing safe to show.
	BodyHTMLSafe string
	// Preview is the line the list shows under a subject, at most PreviewLength
	// characters. Made here, at ingest, so the list never has to fetch a body to
	// draw a row. The reference makes it on the first listing instead
	// (src/Service/Mail/ThreadRows.php:369-389); the column and the key that
	// guards it are the same either way.
	Preview string
	// PreviewKey is the version of the preview rules that made Preview, so a
	// stored line made under older rules is recognised and made again. See
	// PreviewRulesKey.
	PreviewKey     int16
	Headers        map[string]string
	Size           int
	HasAttachments bool
	Parts          []Part
	// Crypto is the PGP wrapping Parse found, or empty for a plain message. An
	// encrypted or S/MIME message is not classified here yet.
	Crypto string
	// Signature carries the bytes to check when Crypto is a signed value. Parse
	// does not verify: the key comes from the database, which Parse never reads
	// (see internal/mailcrypto).
	Signature *Signature
	// SignatureState and Signer are what checking the signature concluded, and
	// are set by the caller that holds the keys — the importer. Empty means the
	// message is unsigned, or that no check ran, and the row keeps the NULL the
	// frozen schema documents for both (migrations/Version20261013090000.php).
	SignatureState string
	Signer         string
}

// Parse reads raw bytes into Parsed. A message that cannot be read as MIME still
// yields its raw headers, because losing a message is worse than an empty body.
func Parse(raw []byte) (Parsed, error) {
	p := Parsed{Size: len(raw), Headers: map[string]string{}}
	if len(raw) == 0 {
		return p, errors.New("empty message")
	}

	// Raw headers first: they survive even when the MIME walk fails.
	if hm, err := mail.ReadMessage(bytes.NewReader(raw)); err == nil {
		for k, vs := range hm.Header {
			if len(vs) > 0 {
				p.Headers[strings.ToLower(k)] = vs[0]
			}
		}
	}

	// The PGP/MIME signature is read off the raw bytes before anything is
	// decoded, because the signature covers the part as it arrived.
	p.Signature = detectPGPSignature(p.Headers["content-type"], raw)
	if p.Signature != nil {
		p.Crypto = p.Signature.Crypto
	}

	mr, err := gomail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		// Fall back to net/mail headers and no body.
		if hm, herr := mail.ReadMessage(bytes.NewReader(raw)); herr == nil {
			fillFromNetMail(&p, hm.Header)
			body, _ := io.ReadAll(io.LimitReader(hm.Body, 1<<20))
			p.Text = string(body)
			fillPreview(&p)
			return p, nil
		}
		return p, err
	}
	fillHeaders(&p, mr.Header)

	for {
		part, err := mr.NextPart()
		if err == io.EOF {
			break
		}
		if err != nil {
			break
		}
		body, _ := io.ReadAll(io.LimitReader(part.Body, 1<<20))
		// A part with no Content-Type is text/plain by default. Treating an empty
		// header as an attachment is how a mail client shows blank messages.
		switch ct := ContentType(part.Header.Get("Content-Type")); ct {
		case "application/pgp-signature":
			// The signature is the wrapping, not something to open: the
			// reference never offers it as an attachment
			// (MessageCryptoDetector::isWrapping), and a reader that sees
			// "signature.asc" concludes the mail is broken.
		case "text/html":
			if p.HTML == "" {
				p.HTML = string(body)
			}
		case "text/plain":
			if p.Text == "" {
				p.Text = string(body)
			}
		default:
			partRow := Part{
				ContentType: ct,
				ContentID:   strings.Trim(part.Header.Get("Content-Id"), "<>"),
				Disposition: dispositionOf(part.Header.Get("Content-Disposition")),
				Size:        len(body),
				Bytes:       body,
			}
			if ah, ok := part.Header.(*gomail.AttachmentHeader); ok {
				if name, err := ah.Filename(); err == nil {
					partRow.Filename = name
				}
			}
			if partRow.Filename == "" {
				partRow.Filename = filenameOf(part.Header.Get("Content-Type"))
			}
			if partRow.Disposition == "attachment" {
				p.HasAttachments = true
			}
			p.Parts = append(p.Parts, partRow)
		}
	}
	// A clearsigned body is inline PGP: the block is in the text, not in a
	// MIME structure of its own.
	if p.Signature == nil {
		if inline := detectInlineSignature(p.Text); inline != nil {
			p.Signature = inline
			p.Crypto = inline.Crypto
		}
	}

	fillPreview(&p)
	return p, nil
}

// fillPreview makes the preview from the body the reader would see.
//
// The text part wins when there is one, and only an empty text part falls back
// to the HTML, because a sender's text/plain is what most recipients never see:
// bulk mail puts "Email is only available as html" there, and other senders put
// raw markup (src/Service/Mail/MessageSnippet.php:15-26). The reference prefers
// the sanitised HTML over the text; at parse time the sanitiser has not run, so
// this port uses the text when it exists and the raw HTML otherwise.
func fillPreview(p *Parsed) {
	body := p.Text
	if strings.TrimSpace(body) == "" {
		body = TextFromHTML(p.HTML)
	}
	if strings.TrimSpace(body) == "" {
		return
	}
	p.Preview = Preview(body, PreviewLength)
	p.PreviewKey = PreviewRulesKey
}

// fillFromNetMail reads what net/mail gives, for mail whose MIME is too broken for
// the go-message walk. Fewer fields, but the message still lands.
func fillFromNetMail(p *Parsed, h mail.Header) {
	if v := h.Get("Subject"); v != "" {
		p.Subject = v
	}
	if v := h.Get("Message-Id"); v != "" {
		p.MessageID = strings.Trim(v, "<>")
	}
	if list, err := h.AddressList("From"); err == nil && len(list) > 0 {
		p.FromAddress = list[0].Address
		p.FromName = list[0].Name
	}
	if list, err := h.AddressList("To"); err == nil {
		for _, a := range list {
			p.To = append(p.To, a.String())
		}
	}
	if t, err := h.Date(); err == nil {
		p.Date = t
	}
}

func fillHeaders(p *Parsed, h gomail.Header) {
	if v, err := h.Subject(); err == nil {
		p.Subject = v
	}
	if v, err := h.Text("Message-Id"); err == nil {
		p.MessageID = strings.Trim(v, "<>")
	}
	if v, err := h.Text("In-Reply-To"); err == nil && v != "" {
		p.InReplyTo = []string{strings.Trim(v, "<>")}
	}
	if v, err := h.Text("References"); err == nil && v != "" {
		for _, ref := range strings.Fields(v) {
			p.References = append(p.References, strings.Trim(ref, "<>"))
		}
	}
	if list, err := h.AddressList("From"); err == nil && len(list) > 0 {
		p.FromAddress = list[0].Address
		p.FromName = list[0].Name
	}
	if list, err := h.AddressList("To"); err == nil {
		for _, a := range list {
			p.To = append(p.To, a.String())
		}
	}
	if list, err := h.AddressList("Cc"); err == nil {
		for _, a := range list {
			p.Cc = append(p.Cc, a.String())
		}
	}
	if t, err := h.Date(); err == nil {
		p.Date = t
	}
}

func dispositionOf(v string) string {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(v)), "attachment") {
		return "attachment"
	}
	return "inline"
}

func filenameOf(contentType string) string {
	_, params, err := mime.ParseMediaType(contentType)
	if err != nil {
		return ""
	}
	return params["name"]
}

// ContentType decodes a Content-Type header defensively; the reference has to cope
// with the same broken mail this does.
func ContentType(v string) string {
	if strings.TrimSpace(v) == "" {
		return "text/plain"
	}
	if mt, _, err := mime.ParseMediaType(v); err == nil {
		return mt
	}
	return strings.ToLower(strings.TrimSpace(strings.SplitN(v, ";", 2)[0]))
}
