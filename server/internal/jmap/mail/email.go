package mail

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"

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
		IDs            json.RawMessage `json:"ids"`
		Properties     json.RawMessage `json:"properties"`
		BodyProperties json.RawMessage `json:"bodyProperties"`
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

	properties, err := propertyList(arguments.Properties)
	if err != nil {
		return nil, err
	}

	// "bodyProperties" is checked here and used by the body slices; no body is
	// published yet, so only its type matters (EmailGetMethod.php:126-130).
	if !isNull(arguments.BodyProperties) {
		var raw []json.RawMessage
		if err := json.Unmarshal(arguments.BodyProperties, &raw); err != nil {
			return nil, &MethodError{
				Type:        CodeInvalidArguments,
				Description: `"bodyProperties" must be an array or null.`,
			}
		}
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

	state, err := h.Store.EmailState(ctx, number)
	if err != nil {
		return nil, unexpected("Email/get", err)
	}

	list := make([]map[string]any, 0, len(messages))
	found := make(map[string]bool, len(messages))
	for _, message := range messages {
		id := strconv.FormatInt(int64(message.ID), 10)
		found[id] = true
		list = append(list, emailObject(message, mailboxes[message.ID], properties))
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

// propertyList reads "properties". Absent or null means every property this
// slice can fill; a non-string entry never matches a property name, so it is
// dropped, as in the reference's in_array() test (EmailMapper.php:77-81).
func propertyList(raw json.RawMessage) ([]string, error) {
	if isNull(raw) {
		return nil, nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"properties" must be an array or null.`}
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

// emailObject is one Email/get entry: the requested properties, with "id"
// always present. A property name this slice cannot fill is ignored rather than
// answered as null, which is what the reference's array_key_exists() check does
// (EmailMapper.php:70-83).
func emailObject(row store.MessageRow, mailboxIDs []string, properties []string) map[string]any {
	full := fullEmail(row, mailboxIDs)

	if properties == nil {
		return full
	}

	filtered := map[string]any{"id": full["id"]}
	for _, property := range properties {
		if value, ok := full[property]; ok {
			filtered[property] = value
		}
	}

	return filtered
}

// fullEmail is every property this slice fills, built once so a filtered answer
// and a full one cannot disagree.
func fullEmail(row store.MessageRow, mailboxIDs []string) map[string]any {
	return map[string]any{
		"id":            strconv.FormatInt(int64(row.ID), 10),
		"threadId":      optionalID(row.ThreadID),
		"mailboxIds":    mailboxIDMap(mailboxIDs),
		"keywords":      keywords(row),
		"subject":       row.Subject,
		"from":          fromAddress(row),
		"to":            addressList(row.ToAddresses),
		"receivedAt":    receivedAt(row),
		"preview":       preview(row.Preview),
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

// addressList translates the stored {name, address} list into JMAP
// EmailAddress objects ({name, email}). An entry with no address is dropped,
// and an empty list is null (EmailMapper.php:254-294).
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
		var address struct {
			Name    json.RawMessage `json:"name"`
			Address json.RawMessage `json:"address"`
			Email   json.RawMessage `json:"email"`
		}
		if err := json.Unmarshal(entry, &address); err != nil {
			continue // not an object, so it names no address
		}

		email := textOrEmpty(address.Address)
		if email == "" {
			email = textOrEmpty(address.Email)
		}
		if email == "" {
			continue
		}

		var name any
		if text := textOrEmpty(address.Name); text != "" {
			name = text
		}

		list = append(list, map[string]any{"name": name, "email": email})
	}

	if len(list) == 0 {
		return nil
	}

	return list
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
