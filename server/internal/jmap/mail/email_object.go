package mail

import (
	"encoding/json"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/store"
)

// previewLength is RFC 8621's cap on "preview". The stored preview is already
// shorter; the cut only holds the cap (EmailMapper.php:42-43).
const previewLength = 256

// timestampFormat is the reference's format('Y-m-d\TH:i:s\Z'): always UTC, no
// fractional seconds (EmailMapper.php:535-542).
const timestampFormat = "2006-01-02T15:04:05Z"

// emailRead is what Email/get read for one message beyond its row. Both fields
// are empty unless the client asked for a property that needs them.
type emailRead struct {
	body    store.MessageBody // the stored text and the sanitised HTML
	hasBody bool              // false when no body was read at all
	parts   []store.MessagePart
}

// emailObject is one Email/get entry: the requested properties, with "id"
// always present. A property name this slice cannot fill is ignored rather than
// answered as null, which is what the reference's array_key_exists() check does
// (EmailMapper.php:70-83).
func emailObject(row store.MessageRow, mailboxIDs []string, read emailRead, request emailRequest) map[string]any {
	full := fullEmail(row, mailboxIDs, read, request)

	if request.properties == nil {
		return full
	}

	filtered := map[string]any{"id": full["id"]}
	for _, property := range request.properties {
		if value, ok := full[property]; ok {
			filtered[property] = value
		}
	}

	return filtered
}

// fullEmail is every property this slice fills, built once so a filtered answer
// and a full one cannot disagree.
func fullEmail(row store.MessageRow, mailboxIDs []string, read emailRead, request emailRequest) map[string]any {
	full := map[string]any{
		"id":         strconv.FormatInt(int64(row.ID), 10),
		"threadId":   optionalID(row.ThreadID),
		"mailboxIds": mailboxIDMap(mailboxIDs),
		"keywords":   keywords(row),
		"size":       size(row),
		"subject":    row.Subject,
		"from":       fromAddress(row),
		"to":         addressList(row.ToAddresses),
		"cc":         addressList(row.CcAddresses),
		// plMail keeps no Reply-To of its own: the header is in the raw message
		// and in the headers column, which this slice does not read. The
		// reference answers null for the same reason (EmailMapper.php:120).
		"replyTo":    nil,
		"inReplyTo":  messageIDList(row.InReplyTo),
		"references": messageIDList(row.References),
		"sentAt":     sentAt(row),
		"receivedAt": receivedAt(row),
		"preview":    preview(row.Preview),
		// An empty object rather than null when the client asked for no bytes, so
		// a client can read the property without a nil check (EmailMapper.php:496).
		"bodyValues":    bodyValues(read, request),
		"hasAttachment": row.HasAttachments,
		// plMail extensions, `urn:plmail:params:jmap:keys`, with the names the
		// reference's mapper gives them (src/Jmap/Mapper/EmailMapper.php:142-145):
		// what the message is wrapped in, and what checking the signature found.
		// Null means plain, unsigned, or not checked, which the reference also
		// does not tell apart on the wire.
		"cryptoType":     row.Crypto,
		"signatureState": row.SignatureState,
		"signer":         row.Signer,
	}

	// The body tree is in the answer only when it was asked for by name, because
	// only that answer read the bytes (emailRequest.wantsBodyStructure).
	if read.hasBody {
		full["bodyStructure"] = bodyStructure(read, request.bodyProperties)
	}

	return full
}

// optionalID renders a nullable id as a string, or null.
func optionalID(id *int32) any {
	if id == nil {
		return nil
	}

	return strconv.FormatInt(int64(*id), 10)
}

// mailboxIDMap is JMAP set membership: a map id => true, and an empty map
// rather than null when the message sits in no known mailbox
// (EmailMapper.php:165-191).
func mailboxIDMap(ids []string) map[string]bool {
	mailboxIDs := make(map[string]bool, len(ids))
	for _, id := range ids {
		mailboxIDs[id] = true
	}

	return mailboxIDs
}

// keywords are the keywords the message carries. $seen and $flagged come from
// the timestamps the web UI reads and writes; the flags column is an IMAP
// mirror that is authoritative only for the two keywords with no column of
// their own (EmailMapper.php:192-235).
//
// $pinned is absent on purpose: it is the plMail pins extension, whose value
// reaches into the conversation pin rules and lands with the pins slice.
func keywords(row store.MessageRow) map[string]bool {
	found := map[string]bool{}

	if row.SeenAt != nil {
		found["$seen"] = true
	}
	if row.StarredAt != nil {
		found["$flagged"] = true
	}

	var flags []string
	if len(row.Flags) > 0 {
		_ = json.Unmarshal(row.Flags, &flags) // a column that is not a string list carries no keyword
	}
	for _, flag := range flags {
		switch flag {
		case `\Draft`: // MessageFlag::DRAFT (src/Domain/Enum/Mail/MessageFlag.php:13)
			found["$draft"] = true
		case `\Answered`: // MessageFlag::ANSWERED (src/Domain/Enum/Mail/MessageFlag.php:9)
			found["$answered"] = true
		}
	}

	return found
}

// receivedAt is receivedAt, else sentAt, else createdAt, in UTC. A message that
// arrived is dated by its arrival, and a draft by the moment it was written
// (EmailMapper.php:109).
func receivedAt(row store.MessageRow) any {
	moment := row.ReceivedAt
	if moment == nil {
		moment = row.SentAt
	}
	if moment == nil {
		moment = &row.CreatedAt
	}

	return moment.UTC().Format(timestampFormat)
}

// preview is the same one-line preview the web list shows, cut to the RFC's
// length. The stored column is what the ingest wrote; the reference computes it
// lazily from MessageSnippet, which this slice does not have
// (EmailMapper.php:336-349).
func preview(stored *string) string {
	if stored == nil {
		return ""
	}

	runes := []rune(*stored)
	if len(runes) <= previewLength {
		return *stored
	}

	return string(runes[:previewLength])
}

// size is the RFC's "size": the octets of the message as it arrived, or 0 when
// the column is empty, which is what the reference's `$message->size ?? 0` says
// (EmailMapper.php:114).
func size(row store.MessageRow) int64 {
	if row.Size == nil {
		return 0
	}

	return int64(*row.Size)
}

// sentAt is the Date the sender wrote, or null for a message without one.
// receivedAt falls back through sentAt to createdAt; sentAt does not, because a
// message that carried no Date was sent at no time the server knows
// (EmailMapper.php:110).
func sentAt(row store.MessageRow) any {
	if row.SentAt == nil {
		return nil
	}

	return row.SentAt.UTC().Format(timestampFormat)
}

// messageIDList is inReplyTo and references: bare Message-IDs, angle brackets
// stripped, and null when the list is empty (EmailMapper.php:312-337).
func messageIDList(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}

	list := make([]string, 0, len(entries))
	for _, entry := range entries {
		id := strings.Trim(textOrEmpty(entry), "<>")
		if id == "" {
			continue
		}
		list = append(list, id)
	}

	if len(list) == 0 {
		return nil
	}

	return list
}
