package mail

import (
	"context"
	"encoding/json"
	"errors"
	"net/mail"
	"strconv"
	"strings"

	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/jmap/query"
	"github.com/muava12/pl_mail/server/internal/store"
)

// maxObjectsPerGet is Email/get's ids ceiling, matching maxObjectsInGet in the
// Session object (EmailGetMethod.php:72-75).
const maxObjectsPerGet = 500

// previewLength is RFC 8621's cap on "preview". The stored preview is already
// shorter; the cut only holds the cap (EmailMapper.php:42-43).
const previewLength = 256

// timestampFormat is the reference's format('Y-m-d\TH:i:s\Z'): always UTC, no
// fractional seconds (EmailMapper.php:535-542).
const timestampFormat = "2006-01-02T15:04:05Z"

// The two synthetic body parts the flattened body is published under. plMail
// stores a flattened body, not a MIME tree, so a client gets at most these two
// and treats a partId as opaque (docs/CLIENT_DEVELOPMENT.md, "Bodies are
// synthetic parts"; EmailMapper.php:45-46).
const (
	textPartID = "text"
	htmlPartID = "html"
)

// emailRequest is the part of Email/get's arguments that decides how much is
// read and how much of what is read reaches the client.
type emailRequest struct {
	properties     []string // nil means every property this slice can fill
	bodyProperties []string // nil means every BodyPart property; partId always
	fetchText      bool     // fetchTextBodyValues
	fetchHTML      bool     // fetchHTMLBodyValues
}

// wantsBodyStructure reports whether the client asked for the body tree, which
// is the one property whose answer needs the stored bytes.
func (r emailRequest) wantsBodyStructure() bool {
	return r.names("bodyStructure")
}

// wantsBodyValues reports whether the answer will carry body text. The values
// themselves arrive only when a fetch flag asked for them, so this is the flag
// and the property together: a client that names bodyValues without the flag
// gets an empty object, and its body is never read.
func (r emailRequest) wantsBodyValues() bool {
	return (r.fetchText || r.fetchHTML) && r.names("bodyValues")
}

// names reports whether the client will actually receive this property. A get
// with no properties publishes no bodyStructure and an empty bodyValues, so
// neither counts as asked for (EmailGetMethod.php:112-115).
func (r emailRequest) names(property string) bool {
	if r.properties == nil {
		return false
	}

	for _, name := range r.properties {
		if name == property {
			return true
		}
	}

	return false
}

// emailQuery answers Email/query: ids of the Emails matching a filter, in sort
// order, windowed by position and limit.
func (h *Handler) emailQuery(ctx context.Context, account jmapserver.Account, number int32, args json.RawMessage) (any, error) {
	// The envelope owns the argument checks and their order
	// (EmailQueryMethod.php:41-86), so it is the only parser used here.
	parsed, err := query.ParseQueryArgs(args)
	if err != nil {
		return nil, methodErrorOf(err)
	}
	normalized := parsed.Normalize()

	sorts := make([]store.MessageSort, 0, len(normalized.Sort))
	for _, clause := range normalized.Sort {
		sorts = append(sorts, store.MessageSort{Property: clause.Property, Descending: !clause.IsAscending})
	}

	page, err := h.Store.QueryMessages(ctx, number, store.MessageQueryArgs{
		Filter:          normalized.Filter,
		Sort:            sorts,
		CollapseThreads: normalized.CollapseThreads,
		Position:        normalized.Position,
		Limit:           normalized.Limit,
		CountTotal:      normalized.CalculateTotal,
	})
	if err != nil {
		return nil, storeErrorOf("Email/query", err)
	}

	state, err := h.Store.EmailState(ctx, number)
	if err != nil {
		return nil, unexpected("Email/query", err)
	}

	response := map[string]any{
		"accountId":  string(account.ID),
		"queryState": state,
		// No Email/queryChanges yet, so a client must re-run the query rather
		// than ask for a delta against queryState (EmailQueryMethod.php:93-95).
		"canCalculateChanges": false,
		"position":            normalized.Position,
		"ids":                 page.IDs,
		"limit":               normalized.Limit,
	}

	if page.Total != nil {
		// Absent, not null, when the client declined to have it counted
		// (EmailQueryMethod.php:100-102).
		response["total"] = *page.Total
	}

	return response, nil
}

// emailGet answers Email/get for the properties this slice can fill.
func (h *Handler) emailGet(ctx context.Context, account jmapserver.Account, number int32, args json.RawMessage) (any, error) {
	var arguments struct {
		IDs                 json.RawMessage `json:"ids"`
		Properties          json.RawMessage `json:"properties"`
		BodyProperties      json.RawMessage `json:"bodyProperties"`
		FetchTextBodyValues json.RawMessage `json:"fetchTextBodyValues"`
		FetchHTMLBodyValues json.RawMessage `json:"fetchHTMLBodyValues"`
	}
	_ = json.Unmarshal(args, &arguments)

	// An absent ids is requestTooLarge rather than "return everything": an
	// account's full mail is unbounded, so the spec has clients reach Emails
	// through Email/query (EmailGetMethod.php:108-110).
	if isNull(arguments.IDs) {
		return nil, &MethodError{
			Type:        CodeRequestTooLarge,
			Description: `"ids" is required for Email/get; use Email/query to select them.`,
		}
	}

	requested, err := idList(arguments.IDs)
	if err != nil {
		return nil, err
	}

	if len(requested) > maxObjectsPerGet {
		return nil, &MethodError{
			Type:        CodeRequestTooLarge,
			Description: "At most " + strconv.Itoa(maxObjectsPerGet) + " ids per Email/get.",
		}
	}

	properties, err := propertyList(arguments.Properties, "properties")
	if err != nil {
		return nil, err
	}

	bodyProperties, err := propertyList(arguments.BodyProperties, "bodyProperties")
	if err != nil {
		return nil, err
	}

	request := emailRequest{
		properties:     properties,
		bodyProperties: bodyProperties,
		// The RFC spelling is fetchHTMLBodyValues; a client that sends another
		// one is simply not understood, as in the reference
		// (EmailGetMethod.php:189-190).
		fetchText: boolArg(arguments.FetchTextBodyValues),
		fetchHTML: boolArg(arguments.FetchHTMLBodyValues),
	}

	// A "#creationId" names an Email created earlier in the same request. This
	// server answers no Email/set yet, so nothing can have been created and the
	// id stays as sent, falling out as notFound - which is what the reference
	// does with an unknown creation id (EmailGetMethod.php:132-137).
	ids := make([]int32, 0, len(requested))
	for _, id := range requested {
		parsed, err := strconv.ParseInt(id, 10, 32)
		if err != nil {
			// The reference casts with intval(), so a word becomes 0 and
			// matches no row; it stays in requested and reports notFound.
			continue
		}
		ids = append(ids, int32(parsed))
	}

	messages, err := h.Store.MessagesByID(ctx, number, ids)
	if err != nil {
		return nil, unexpected("Email/get", err)
	}

	messageIDs := make([]int32, 0, len(messages))
	for _, message := range messages {
		messageIDs = append(messageIDs, message.ID)
	}

	mailboxes, err := h.Store.MailboxIDsByMessage(ctx, number, messageIDs)
	if err != nil {
		return nil, unexpected("Email/get", err)
	}

	// The bytes are read only when the answer will carry them: a client listing
	// 50 messages by subject must not pay for 50 bodies, and a get that names
	// neither bodyStructure nor bodyValues never sees one
	// (EmailGetMethod.php:180-191).
	var bodies map[int32]store.MessageBody
	var parts map[int32][]store.MessagePart
	if request.wantsBodyStructure() || request.wantsBodyValues() {
		bodies, err = h.Store.MessageBodies(ctx, number, messageIDs)
		if err != nil {
			return nil, unexpected("Email/get", err)
		}
	}
	if request.wantsBodyStructure() {
		parts, err = h.Store.MessageParts(ctx, number, messageIDs)
		if err != nil {
			return nil, unexpected("Email/get", err)
		}
	}

	state, err := h.Store.EmailState(ctx, number)
	if err != nil {
		return nil, unexpected("Email/get", err)
	}

	list := make([]map[string]any, 0, len(messages))
	found := make(map[string]bool, len(messages))
	for _, message := range messages {
		id := strconv.FormatInt(int64(message.ID), 10)
		found[id] = true
		list = append(list, emailObject(message, mailboxes[message.ID], emailRead{
			body:    bodies[message.ID],
			hasBody: bodies != nil,
			parts:   parts[message.ID],
		}, request))
	}

	// notFound keeps the requested order and its duplicates, as array_diff does
	// (EmailGetMethod.php:189).
	notFound := make([]string, 0)
	for _, id := range requested {
		if !found[id] {
			notFound = append(notFound, id)
		}
	}

	return map[string]any{
		"accountId": string(account.ID),
		"state":     state,
		"list":      list,
		"notFound":  notFound,
	}, nil
}

// idList reads "ids" as the list of strings the reference compares and echoes.
// A non-string entry is stringified, because PHP's (string) cast does that
// (EmailGetMethod.php:134-137).
func idList(raw json.RawMessage) ([]string, error) {
	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"ids" must be an array.`}
	}

	ids := make([]string, 0, len(entries))
	for _, entry := range entries {
		var id string
		if err := json.Unmarshal(entry, &id); err != nil {
			ids = append(ids, scalarText(entry))
			continue
		}
		ids = append(ids, id)
	}

	return ids, nil
}

// scalarText renders a JSON scalar the way PHP's (string) cast does, for the
// ids a client sends as numbers.
func scalarText(raw json.RawMessage) string {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}

	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		if typed {
			return "1"
		}
		return ""
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		return string(raw)
	}
}

// propertyList reads an array of property names. Absent or null means every
// property this slice can fill; a non-string entry never matches a property
// name, so it is dropped, as in the reference's in_array() test
// (EmailMapper.php:77-81).
func propertyList(raw json.RawMessage, name string) ([]string, error) {
	if isNull(raw) {
		return nil, nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"` + name + `" must be an array or null.`}
	}

	properties := make([]string, 0, len(entries))
	for _, entry := range entries {
		var property string
		if err := json.Unmarshal(entry, &property); err != nil {
			continue
		}
		properties = append(properties, property)
	}

	return properties, nil
}

// boolArg reads a boolean argument. Anything a JSON bool is not is false, which
// is what the reference's true === ($arguments[...] ?? false) answers.
func boolArg(raw json.RawMessage) bool {
	var value bool
	return json.Unmarshal(raw, &value) == nil && value
}

// methodErrorOf converts an error from the envelope parser into the JMAP error
// the client reads. Anything else is unexpected and its text stays off the wire.
func methodErrorOf(err error) *MethodError {
	var envelope *query.Error
	if errors.As(err, &envelope) {
		return &MethodError{Type: envelope.Code, Description: envelope.Message}
	}

	return unexpected("Email/query", err)
}

// storeErrorOf converts a store error into the JMAP error it carries.
func storeErrorOf(method string, err error) *MethodError {
	var queryErr *store.QueryError
	if errors.As(err, &queryErr) {
		return &MethodError{Type: queryErr.Code, Description: queryErr.Message}
	}

	return unexpected(method, err)
}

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

// fromAddress is the single sender, or null when the row has no address
// (EmailMapper.php:237-252). A display name that is absent stays null.
func fromAddress(row store.MessageRow) any {
	if row.FromAddress == nil || *row.FromAddress == "" {
		return nil
	}

	return []map[string]any{{"name": row.FromName, "email": *row.FromAddress}}
}

// addressList translates a stored address column into JMAP EmailAddress objects
// ({name, email}). An entry with no address is dropped, and an empty list is
// null (EmailMapper.php:254-294).
//
// The column holds two shapes: the reference's {"name":…,"address":…} object,
// and the bare "Name <address>" string mailparse writes from a header (both are
// documented in store/vacation.go). A client reads one shape, so both are read
// here — a message imported by the Go importer would otherwise publish no
// sender list at all.
func addressList(raw []byte) any {
	if len(raw) == 0 {
		return nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil
	}

	list := make([]map[string]any, 0, len(entries))
	for _, entry := range entries {
		if address, ok := storedAddress(entry); ok {
			list = append(list, address)
		}
	}

	if len(list) == 0 {
		return nil
	}

	return list
}

// storedAddress is one element of an address column as a JMAP EmailAddress.
func storedAddress(entry json.RawMessage) (map[string]any, bool) {
	// The bare string an import writes.
	var bare string
	if err := json.Unmarshal(entry, &bare); err == nil {
		parsed, err := mail.ParseAddress(bare)
		if err != nil {
			return nil, false
		}

		var name any
		if parsed.Name != "" {
			name = parsed.Name
		}

		return map[string]any{"name": name, "email": parsed.Address}, true
	}

	// The object the composer writes.
	var object struct {
		Name    json.RawMessage `json:"name"`
		Address json.RawMessage `json:"address"`
		Email   json.RawMessage `json:"email"`
	}
	if err := json.Unmarshal(entry, &object); err != nil {
		return nil, false // not an object, so it names no address
	}

	email := textOrEmpty(object.Address)
	if email == "" {
		email = textOrEmpty(object.Email)
	}
	if email == "" {
		return nil, false
	}

	var name any
	if text := textOrEmpty(object.Name); text != "" {
		name = text
	}

	return map[string]any{"name": name, "email": email}, true
}

// textOrEmpty reads a JSON string, or "" for anything else.
func textOrEmpty(raw json.RawMessage) string {
	var text string
	if err := json.Unmarshal(raw, &text); err != nil {
		return ""
	}

	return text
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
