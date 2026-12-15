package mail

import (
	"context"
	"encoding/json"
	"strconv"

	jmapserver "github.com/yno9/go-jmapserver"

	"github.com/muava12/pl_mail/server/internal/store"
)

// maxObjectsPerGet is Email/get's ids ceiling, matching maxObjectsInGet in the
// Session object (EmailGetMethod.php:72-75).
const maxObjectsPerGet = 500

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
