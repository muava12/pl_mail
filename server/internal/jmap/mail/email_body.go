package mail

import (
	"strconv"
	"strings"
)

// The two synthetic body parts the flattened body is published under. plMail
// stores a flattened body, not a MIME tree, so a client gets at most these two
// and treats a partId as opaque (docs/CLIENT_DEVELOPMENT.md, "Bodies are
// synthetic parts"; EmailMapper.php:45-46).
const (
	textPartID = "text"
	htmlPartID = "html"
)

// bodyValues carries the bytes of the parts the client asked for. It is an
// empty map rather than null when nothing was fetched, so the property is always
// readable and a 50 row list that asked for no bytes pays for none
// (EmailMapper.php:496-524).
func bodyValues(read emailRead, request emailRequest) map[string]any {
	values := map[string]any{}
	if !read.hasBody {
		return values
	}

	// The HTML published is the sanitised column and never body_html: this body
	// goes straight to third-party clients that render it (message_read.go).
	if request.fetchText && read.body.Text != "" {
		values[textPartID] = bodyValue(read.body.Text)
	}
	if request.fetchHTML && read.body.HTML != "" {
		values[htmlPartID] = bodyValue(read.body.HTML)
	}

	return values
}

// bodyValue is one part's text. It is already UTF-8 and never a truncated head,
// so both flags are false.
func bodyValue(value string) map[string]any {
	return map[string]any{
		"value":             value,
		"isEncodingProblem": false,
		"isTruncated":       false,
	}
}

// bodyStructure is the part tree of one message (RFC 8621 §4.1.4), built from
// what this server actually keeps.
//
// plMail stores a flattened body (body_text, body_html_safe) rather than the
// MIME tree the sender wrote, so the tree here is the one the storage can
// support: at most two synthetic body parts, then one part per stored
// message_part row. Above one part the container is multipart/mixed, the MIME
// type that claims no relationship between its children — the flattened body
// cannot say whether the sender wrote multipart/alternative or multipart/mixed.
//
// Two honest gaps, both marked on the wire rather than filled in:
//
//   - blobId is null on every part. No blob endpoint of this server answers for
//     a message body or a stored part, so an id here would be one the client
//     could not download.
//   - headers, language and location are null on every part: the flattening at
//     ingest dropped the per-part header fields, and the message's own headers
//     are not this property's to publish.
func bodyStructure(read emailRead, bodyProperties []string) any {
	leaves := make([]map[string]any, 0, 2+len(read.parts))

	if read.body.Text != "" {
		leaves = append(leaves, bodyPart(textPartID, "text/plain", "utf-8", len(read.body.Text), nil, nil, nil).
			object(bodyProperties))
	}
	if read.body.HTML != "" {
		leaves = append(leaves, bodyPart(htmlPartID, "text/html", "utf-8", len(read.body.HTML), nil, nil, nil).
			object(bodyProperties))
	}

	for _, part := range read.parts {
		var size int
		if part.Size != nil {
			size = int(*part.Size)
		}

		disposition := part.Disposition
		if disposition == "" {
			disposition = "attachment"
		}

		leaves = append(leaves, bodyPart(
			strconv.FormatInt(int64(part.ID), 10),
			part.ContentType,
			// A stored part's charset went with its header fields.
			nil,
			size,
			optionalText(part.Filename),
			&disposition,
			optionalContentID(part.ContentID),
		).object(bodyProperties))
	}

	// Nothing stored: no body part and no attachment. The property is then null
	// rather than an empty multipart, which would claim a container that holds
	// nothing.
	if len(leaves) == 0 {
		return nil
	}

	if len(leaves) == 1 {
		return leaves[0]
	}

	// A multipart's partId is null by definition, and its own size is the bytes
	// of its children: the framing this server dropped is not counted.
	container := bodyPart("", "multipart/mixed", nil, totalSize(leaves), nil, nil, nil).object(bodyProperties)
	container["subParts"] = leaves

	return container
}

// bodyPartValue is one EmailBodyPart of RFC 8621 §4.1.4, in the Properties that
// describe a stored part. The nullable Properties are `any` so a caller can hand
// over null where this server holds nothing.
type bodyPartValue struct {
	partID      string
	contentType string
	charset     any
	size        int
	name        any
	disposition any
	cid         any
}

func bodyPart(partID, contentType string, charset any, size int, name, disposition, cid any) bodyPartValue {
	return bodyPartValue{
		partID:      partID,
		contentType: contentType,
		charset:     charset,
		size:        size,
		name:        name,
		disposition: disposition,
		cid:         cid,
	}
}

// object renders the BodyPart, cut to the names "bodyProperties" asked for.
// partId is always present, as the reference's bodyPart() does
// (EmailMapper.php:452-490).
func (p bodyPartValue) object(bodyProperties []string) map[string]any {
	// partId is null if, and only if, the type is multipart/*, so a multipart
	// container reports null here and a leaf reports its id.
	var partID any
	if !strings.HasPrefix(p.contentType, "multipart/") {
		partID = p.partID
	}

	part := map[string]any{
		"partId": partID,
		// No blob endpoint answers for these parts; see bodyStructure.
		"blobId":      nil,
		"size":        p.size,
		"type":        p.contentType,
		"charset":     p.charset,
		"name":        p.name,
		"disposition": p.disposition,
		"cid":         p.cid,
		// The flattening at ingest dropped the per-part header fields.
		"language": nil,
		"location": nil,
		"headers":  nil,
	}

	if bodyProperties == nil {
		return part
	}

	filtered := map[string]any{"partId": partID}
	for _, property := range bodyProperties {
		if value, ok := part[property]; ok {
			filtered[property] = value
		}
	}

	return filtered
}

// totalSize adds up the parts of a container, which is the only size this
// server can state for a multipart it no longer holds the framing of.
func totalSize(parts []map[string]any) int {
	total := 0
	for _, part := range parts {
		if size, ok := part["size"].(int); ok {
			total += size
		}
	}

	return total
}

// optionalText is a nullable text column as a string, or null.
func optionalText(value *string) any {
	if value == nil || *value == "" {
		return nil
	}

	return *value
}

// optionalContentID is a part's Content-ID with the surrounding angle brackets
// removed, or null (EmailMapper.php:437-448).
func optionalContentID(value *string) any {
	if value == nil {
		return nil
	}

	trimmed := strings.Trim(*value, "<>")
	if trimmed == "" {
		return nil
	}

	return trimmed
}
