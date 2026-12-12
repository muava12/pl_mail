package mail

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Mailbox/set is the folder write (RFC 8621 §2.5): a client creates, renames and
// destroys the folders of an account, and the three writes live in
// internal/store/mailbox_write.go. This file is the JMAP face of them: the
// envelope, the per-id answers, and the errors a client switches on.
//
// Two refusals are deliberately the method's own: destroying a folder that still
// holds messages is mailboxHasEmail, and one that still holds folders is
// mailboxHasChild. A folder with a role (INBOX, Trash, Sent, Drafts) cannot be
// renamed or destroyed at all, because the account's own reference to it is that
// role. Emptying a folder is the caller's explicit decision, and it arrives as
// the method's onDestroyRemoveEmails argument.

// mailboxSet answers Mailbox/set.
func (h *Handler) mailboxSet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Create                map[string]json.RawMessage `json:"create"`
		Update                map[string]json.RawMessage `json:"update"`
		Destroy               []string                   `json:"destroy"`
		OnDestroyRemoveEmails bool                       `json:"onDestroyRemoveEmails"`

		// IfInState is accepted and not compared: the port keeps no state token
		// for the folder list, so a client that sends one is not refused for it.
		IfInState string `json:"ifInState"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{
			Type:        CodeInvalidArguments,
			Description: "create and update must be objects, and destroy a list of ids.",
		}
	}

	created := map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}
	destroyed := make([]string, 0, len(req.Destroy))
	notDestroyed := map[string]any{}

	for _, tempID := range sortedKeys(req.Create) {
		name, parentID, parseErr := mailboxCreateOf(req.Create[tempID])
		if parseErr != nil {
			notCreated[tempID] = mailboxSetError(parseErr)
			continue
		}
		id, err := h.Store.CreateMailbox(ctx, accountID, name, parentID)
		if err != nil {
			notCreated[tempID] = mailboxSetError(err)
			continue
		}
		created[tempID] = map[string]any{"id": strconv.Itoa(int(id))}
	}

	for _, rawID := range sortedKeys(req.Update) {
		number, convErr := strconv.Atoi(rawID)
		if convErr != nil {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		name, parseErr := mailboxRenameOf(req.Update[rawID])
		if parseErr != nil {
			notUpdated[rawID] = mailboxSetError(parseErr)
			continue
		}
		if err := h.Store.RenameMailbox(ctx, accountID, int32(number), name); err != nil {
			notUpdated[rawID] = mailboxSetError(err)
			continue
		}
		updated[rawID] = map[string]any{}
	}

	for _, rawID := range req.Destroy {
		number, convErr := strconv.Atoi(rawID)
		if convErr != nil {
			notDestroyed[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		if _, err := h.Store.DestroyMailbox(ctx, accountID, int32(number), req.OnDestroyRemoveEmails); err != nil {
			notDestroyed[rawID] = mailboxSetError(err)
			continue
		}
		destroyed = append(destroyed, rawID)
	}

	if (len(created) > 0 || len(updated) > 0 || len(destroyed) > 0) && h.Notify != nil {
		h.Notify()
	}

	return map[string]any{
		"accountId":    strconv.Itoa(int(accountID)),
		"created":      created,
		"notCreated":   notCreated,
		"updated":      updated,
		"notUpdated":   notUpdated,
		"destroyed":    destroyed,
		"notDestroyed": notDestroyed,
	}, nil
}

// mailboxCreateOf reads a create: the name, and the folder it belongs inside.
func mailboxCreateOf(raw json.RawMessage) (string, int32, error) {
	var props struct {
		Name     string          `json:"name"`
		ParentID json.RawMessage `json:"parentId"`
	}
	if err := json.Unmarshal(raw, &props); err != nil {
		return "", 0, &MethodError{Type: "invalidProperties", Description: "Each create must be an object."}
	}
	if strings.TrimSpace(props.Name) == "" {
		return "", 0, &MethodError{Type: "invalidProperties", Description: "A folder needs a name."}
	}

	parentID := int32(0)
	if !isNull(props.ParentID) {
		var parent string
		if err := json.Unmarshal(props.ParentID, &parent); err != nil {
			return "", 0, &MethodError{Type: "invalidProperties", Description: "parentId is not an id."}
		}
		number, convErr := strconv.Atoi(parent)
		if convErr != nil {
			return "", 0, &MethodError{Type: "invalidProperties", Description: "parentId is not an id."}
		}
		parentID = int32(number)
	}
	return props.Name, parentID, nil
}

// mailboxRenameOf reads an update: the one property the port can write is the
// name. Moving a folder under another parent is a path rewrite that no client
// has asked for yet, so a patch that tries it is refused rather than half
// applied.
func mailboxRenameOf(raw json.RawMessage) (string, error) {
	var props struct {
		Name     *string         `json:"name"`
		ParentID json.RawMessage `json:"parentId"`
	}
	if err := json.Unmarshal(raw, &props); err != nil {
		return "", &MethodError{Type: "invalidProperties", Description: "Each update must be an object."}
	}
	if !isNull(props.ParentID) {
		return "", &MethodError{
			Type:        "invalidProperties",
			Description: "A folder cannot be moved to another parent. Create a folder inside it instead.",
		}
	}
	if props.Name == nil {
		return "", &MethodError{Type: "invalidProperties", Description: "name is required."}
	}
	return *props.Name, nil
}

// mailboxSetError turns a store refusal into the SetError a client reads.
func mailboxSetError(err error) map[string]any {
	switch {
	case errors.Is(err, store.ErrMailboxNotFound):
		return map[string]any{"type": "notFound"}
	case errors.Is(err, store.ErrMailboxRole):
		return map[string]any{
			"type":        "forbidden",
			"description": "A folder with a role cannot be renamed or destroyed.",
		}
	case errors.Is(err, store.ErrMailboxHasEmail):
		return map[string]any{
			"type":        "mailboxHasEmail",
			"description": "The folder still holds messages. Send onDestroyRemoveEmails to empty it.",
		}
	case errors.Is(err, store.ErrMailboxHasChild):
		return map[string]any{
			"type":        "mailboxHasChild",
			"description": "The folder still holds other folders.",
		}
	case errors.Is(err, store.ErrMailboxName):
		return map[string]any{
			"type":        "invalidProperties",
			"description": `A folder name must be 1 to 255 characters and carry no "/".`,
		}
	case errors.Is(err, store.ErrMailboxParent):
		return map[string]any{
			"type":        "invalidProperties",
			"description": "parentId names no folder of this account.",
		}
	default:
		return errorObject(unexpected("Mailbox/set", err))
	}
}

// parentPathOf is the path of the folder that holds one at path: everything
// before the last separator, or the empty string at the top of the tree.
func parentPathOf(path, delimiter string) string {
	if delimiter == "" || path == "" {
		return ""
	}
	index := strings.LastIndex(path, delimiter)
	if index <= 0 {
		return ""
	}
	return path[:index]
}

// mailboxParents maps each folder id to the id of the folder that holds it, so
// Mailbox/get can answer parentId. The schema has no parent column: the tree is
// the paths (store/mailbox_write.go:15-19).
func mailboxParents(boxes []store.MailboxRow) map[int32]int32 {
	byPath := make(map[string]int32, len(boxes))
	for _, box := range boxes {
		byPath[box.Path] = box.ID
	}

	parents := make(map[int32]int32, len(boxes))
	for _, box := range boxes {
		delimiter := box.Delimiter
		if delimiter == "" {
			delimiter = store.MailboxDelimiter
		}
		if parent, ok := byPath[parentPathOf(box.Path, delimiter)]; ok && parent != box.ID {
			parents[box.ID] = parent
		}
	}
	return parents
}
