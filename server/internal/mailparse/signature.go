package mailparse

import (
	"bytes"
	"mime"
	"strings"
)

// What a message is wrapped in, as far as this package can tell without a key.
// The strings are the reference's enum values (src/Domain/Enum/Crypto/
// MessageCrypto.php), so a row written here reads the same as one the PHP side
// wrote.
const (
	CryptoPGPSigned       = "pgp_signed"
	CryptoPGPInlineSigned = "pgp_inline_signed"
)

// The parts of a PGP signature an ingest holds but cannot read: this package
// carries the bytes, and internal/mailcrypto does the OpenPGP work. Parsing
// stays free of a crypto dependency for the same reason it stays free of disk
// and database work.
type Signature struct {
	// Crypto is one of the Crypto* values above.
	Crypto string
	// Signed is exactly the bytes the signature covers. For pgp_signed that is
	// the first MIME part, headers included; for pgp_inline_signed it is the
	// clearsigned block as it arrived, armour included.
	Signed []byte
	// Detached is the armored signature part of a pgp_signed message. Inline
	// signatures carry their own, inside Signed.
	Detached []byte
}

// detectPGPSignature finds a PGP/MIME signature (RFC 3156) in a message.
//
// It reads the raw bytes rather than the parsed parts because the signature
// covers the first part exactly as it arrived: its own headers, its line
// endings, its trailing whitespace. Re-serialising the part from a parsed
// entity would verify only by luck, and a message that verifies only by luck is
// worse than one nobody checked.
//
// The signature part itself is left out of the walk by Parse, so it never shows
// up as an attachment named "signature.asc" — what the reference does to every
// signature part (MessageCryptoDetector::isWrapping).
func detectPGPSignature(contentType string, raw []byte) *Signature {
	mediaType, params, err := mime.ParseMediaType(contentType)
	if err != nil || !strings.EqualFold(mediaType, "multipart/signed") {
		return nil
	}
	if !strings.EqualFold(params["protocol"], "application/pgp-signature") {
		return nil
	}
	boundary := params["boundary"]
	if boundary == "" {
		return nil
	}

	signed, detached, ok := splitSignedBody(rawBody(raw), []byte("--"+boundary))
	if !ok {
		return nil
	}

	return &Signature{Crypto: CryptoPGPSigned, Signed: signed, Detached: detached}
}

// detectInlineSignature finds a clearsigned body: the armored block PGP stands
// in the text of a plain message. Only the markers are checked here; whether
// the signature inside them holds is internal/mailcrypto's question.
func detectInlineSignature(text string) *Signature {
	body := []byte(strings.ReplaceAll(text, "\r\n", "\n"))
	if !bytes.Contains(body, []byte("-----BEGIN PGP SIGNED MESSAGE-----")) {
		return nil
	}
	if !bytes.Contains(body, []byte("-----BEGIN PGP SIGNATURE-----")) {
		return nil
	}

	return &Signature{Crypto: CryptoPGPInlineSigned, Signed: []byte(text)}
}

// rawBody drops the header block of a raw message. A message with no blank line
// has no body, which reads as no signature.
func rawBody(raw []byte) []byte {
	if i := bytes.Index(raw, []byte("\r\n\r\n")); i >= 0 {
		return raw[i+4:]
	}
	if i := bytes.Index(raw, []byte("\n\n")); i >= 0 {
		return raw[i+2:]
	}

	return nil
}

// splitSignedBody cuts a multipart/signed body into the part that was signed and
// the armor that signs it.
//
// The line break before a boundary belongs to the boundary, not to the part
// (RFC 2046 5.1.1), so exactly one is removed from the end of each part. The
// signature part's own headers are dropped: what is left is the armored
// signature block.
func splitSignedBody(body []byte, delimiter []byte) (signed, detached []byte, ok bool) {
	marks := boundaryLines(body, delimiter)
	if len(marks) < 2 {
		return nil, nil, false
	}

	signed = trimOneLineBreak(body[marks[0].after:marks[1].start])

	signatureEnd := len(body)
	if len(marks) > 2 {
		signatureEnd = marks[2].start
	}
	part := trimOneLineBreak(body[marks[1].after:signatureEnd])
	if blank := partHeaderEnd(part); blank >= 0 {
		part = part[blank:]
	}
	if len(part) == 0 {
		return nil, nil, false
	}

	return signed, part, true
}

// boundaryLine is one "--boundary" line in a body, with the offset just past it
// so a caller can take what the line encloses.
type boundaryLine struct {
	start int
	after int
}

// boundaryLines lists the delimiter lines of one body, closing delimiter
// included: the closing one is what bounds the last part.
func boundaryLines(body, delimiter []byte) []boundaryLine {
	var marks []boundaryLine

	for index := 0; index < len(body); {
		lineEnd := bytes.IndexByte(body[index:], '\n')
		next := len(body)
		line := body[index:]
		if lineEnd >= 0 {
			next = index + lineEnd + 1
			line = body[index : index+lineEnd]
		}

		trimmed := bytes.TrimSuffix(line, []byte("\r"))
		if rest, found := bytes.CutPrefix(trimmed, delimiter); found &&
			(len(rest) == 0 || bytes.Equal(rest, []byte("--"))) {
			marks = append(marks, boundaryLine{start: index, after: next})
		}

		index = next
	}

	return marks
}

// trimOneLineBreak removes the single line break a boundary takes with it.
func trimOneLineBreak(part []byte) []byte {
	if bytes.HasSuffix(part, []byte("\r\n")) {
		return part[:len(part)-2]
	}
	if bytes.HasSuffix(part, []byte("\n")) {
		return part[:len(part)-1]
	}

	return part
}

// partHeaderEnd is the offset just past a part's header block, or -1 when the
// part has none.
func partHeaderEnd(part []byte) int {
	if i := bytes.Index(part, []byte("\r\n\r\n")); i >= 0 {
		return i + 4
	}
	if i := bytes.Index(part, []byte("\n\n")); i >= 0 {
		return i + 2
	}

	return -1
}
