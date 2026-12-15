package mail

import (
	"context"
	"encoding/json"
	"errors"
	"sort"
	"strconv"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Email/set: create a draft, edit one, the three keywords the port stores, and filing
// a message into any mailbox, Trash included. A request is checked whole before
// anything is written.

// emailSet answers the part of Email/set the port can honour: creating a draft,
// editing one, the keywords it can store, and filing a message into any mailbox,
// Trash included.
//
// A request is checked whole before anything is written: a keyword or a mailbox
// the port cannot store refuses the message with invalidProperties and leaves it
// as it was. The only message a create can make is a draft, because every other
// message arrives from a server this port reads.
func (h *Handler) emailSet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Create  map[string]json.RawMessage `json:"create"`
		Update  map[string]json.RawMessage `json:"update"`
		Destroy json.RawMessage            `json:"destroy"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "create and update must be objects."}
	}

	created := map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}

	for _, tempID := range sortedKeys(req.Create) {
		props, fields, parseErr := draftFromCreate(req.Create[tempID])
		if parseErr != nil {
			notCreated[tempID] = errorObject(parseErr)
			continue
		}
		h.createDraft(ctx, accountID, props, fields, created, notCreated, tempID)
	}

	for _, rawID := range sortedKeys(req.Update) {
		var patch struct {
			Keywords   map[string]bool `json:"keywords"`
			MailboxIDs map[string]bool `json:"mailboxIds"`
		}
		if err := json.Unmarshal(req.Update[rawID], &patch); err != nil {
			notUpdated[rawID] = map[string]any{"type": CodeInvalidArguments, "description": "Each update must be an object."}
			continue
		}

		number, err := strconv.Atoi(rawID)
		if err != nil {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		id := int32(number)

		// Both halves of the patch are read before either is applied.
		ops, keyErr := keywordOps(patch.Keywords)
		if keyErr != nil {
			notUpdated[rawID] = errorObject(keyErr)
			continue
		}
		fields, fieldErr := draftFieldsFromPatch(req.Update[rawID])
		if fieldErr != nil {
			notUpdated[rawID] = errorObject(fieldErr)
			continue
		}
		hasMove := patch.MailboxIDs != nil
		to, moveErr := moveTarget(patch.MailboxIDs)
		if moveErr != nil {
			notUpdated[rawID] = errorObject(moveErr)
			continue
		}

		found, err := h.Store.MessageExists(ctx, accountID, id)
		if err != nil {
			notUpdated[rawID] = errorObject(unexpected("Email/set", err))
			continue
		}
		if !found {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}

		// The draft edit runs first: it is the half that can refuse the patch, and a
		// refusal after a move would be a half-written update.
		if fields.touched() {
			if draftErr := h.updateDraft(ctx, accountID, id, fields); draftErr != nil {
				notUpdated[rawID] = errorObject(draftErr)
				continue
			}
		}

		if hasMove {
			if _, err := h.Store.MoveMessage(ctx, accountID, id, to); err != nil {
				if errors.Is(err, store.ErrNoMailbox) {
					notUpdated[rawID] = map[string]any{
						"type":        "invalidProperties",
						"description": "mailboxIds names no mailbox of this account.",
					}
				} else {
					notUpdated[rawID] = errorObject(unexpected("Email/set", err))
				}
				continue
			}
			// Marked for the provider after the local write, never before: a marker
			// with no move behind it would aim a MOVE at a folder the message
			// never entered (#141).
			if err := h.Store.MarkMovePending(ctx, accountID, id); err != nil {
				notUpdated[rawID] = errorObject(unexpected("Email/set", err))
				continue
			}
		}

		if opErr := h.applyKeywords(ctx, accountID, id, ops); opErr != nil {
			notUpdated[rawID] = errorObject(opErr)
			continue
		}
		updated[rawID] = map[string]any{}
	}

	destroyed := []string{}
	notDestroyed := map[string]any{}
	if !isNull(req.Destroy) {
		ids, listErr := idList(req.Destroy)
		if listErr != nil {
			return nil, &MethodError{Type: CodeInvalidArguments, Description: `"destroy" must be an array of ids.`}
		}
		h.destroyMessages(ctx, accountID, ids, &destroyed, notDestroyed)
	}

	if (len(updated) > 0 || len(destroyed) > 0) && h.Notify != nil {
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

// notFoundEmail is the notDestroyed entry for an id this account does not hold.
// The text is the reference's (EmailSetMethod.php:216).
var notFoundEmail = map[string]any{"type": "notFound", "description": "No such Email in this account."}

// destroyMessages files each id into Trash, which is what a destroy means on
// this server.
//
// plMail has no hard delete: the reference's destroy is a move to Trash, "so
// removing the row would discard the local copy of mail the provider still
// holds" (src/Jmap/Method/Mail/EmailSetMethod.php:36-39), and the Go port has
// the same one copy per message. The move is the store's, so the message leaves
// its old folder in the same statement that files it, and the next Email/query
// for that folder no longer lists it. A client that deleted a message therefore
// does not see it come back.
func (h *Handler) destroyMessages(ctx context.Context, accountID int32, ids []string, destroyed *[]string, notDestroyed map[string]any) {
	if len(ids) == 0 {
		return
	}

	// One Trash for the whole request: the folder is made when the account has
	// none, and a request that destroys twenty messages must not try twenty
	// times.
	trash, err := h.Store.EnsureTrashMailbox(ctx, accountID)
	if err != nil {
		for _, rawID := range ids {
			notDestroyed[rawID] = errorObject(unexpected("Email/set", err))
		}
		return
	}

	for _, rawID := range ids {
		number, convErr := strconv.Atoi(rawID)
		if convErr != nil {
			notDestroyed[rawID] = notFoundEmail
			continue
		}
		id := int32(number)

		found, err := h.Store.MessageExists(ctx, accountID, id)
		if err != nil {
			notDestroyed[rawID] = errorObject(unexpected("Email/set", err))
			continue
		}
		if !found {
			notDestroyed[rawID] = notFoundEmail
			continue
		}

		if _, err := h.Store.MoveMessage(ctx, accountID, id, trash); err != nil {
			notDestroyed[rawID] = errorObject(unexpected("Email/set", err))
			continue
		}
		// Destroy is a move to the account's Trash, and the server's copy has to
		// follow it. The marker is the whole instruction.
		if err := h.Store.MarkMovePending(ctx, accountID, id); err != nil {
			notDestroyed[rawID] = errorObject(unexpected("Email/set", err))
			continue
		}
		*destroyed = append(*destroyed, rawID)
	}
}

// keywordOp is one keyword write: the name a client sends and the value it sets.
type keywordOp struct {
	name string
	on   bool
}

// keywordOps lists the keyword writes a patch asks for, or refuses the patch.
//
// $seen, $flagged and $draft are the three the port stores: two columns and the
// flags mirror. Anything else is invalidProperties rather than a silent no-op,
// because a client that is told nothing believes the keyword was kept.
func keywordOps(patch map[string]bool) ([]keywordOp, error) {
	if len(patch) == 0 {
		return nil, nil
	}
	ops := make([]keywordOp, 0, len(patch))
	for keyword, on := range patch {
		switch keyword {
		case "$seen", "$flagged", "$draft":
			ops = append(ops, keywordOp{name: keyword, on: on})
		default:
			return nil, &MethodError{
				Type:        "invalidProperties",
				Description: "Only $seen, $flagged and $draft can be set, not " + keyword + ".",
			}
		}
	}
	// A map has no order; sort so one patch writes its keywords in one order.
	sort.Slice(ops, func(i, j int) bool { return ops[i].name < ops[j].name })
	return ops, nil
}

// moveTarget is the mailbox a move files the message into. Membership is
// replaced, not extended, so a patch must name exactly one mailbox.
func moveTarget(mailboxIDs map[string]bool) (int32, error) {
	if mailboxIDs == nil {
		return 0, nil
	}
	target := ""
	for mailboxID, on := range mailboxIDs {
		if !on {
			continue
		}
		if target != "" {
			return 0, &MethodError{Type: "invalidProperties", Description: "mailboxIds must name exactly one mailbox."}
		}
		target = mailboxID
	}
	if target == "" {
		return 0, &MethodError{Type: "invalidProperties", Description: "mailboxIds must name exactly one mailbox."}
	}
	number, err := strconv.Atoi(target)
	if err != nil {
		return 0, &MethodError{Type: "invalidProperties", Description: "mailboxIds is not an id."}
	}
	return int32(number), nil
}

// applyKeywords writes the keywords of one message.
func (h *Handler) applyKeywords(ctx context.Context, accountID, messageID int32, ops []keywordOp) error {
	for _, op := range ops {
		switch op.name {
		case "$seen":
			if _, err := h.Store.SetSeen(ctx, accountID, messageID, op.on); err != nil {
				return unexpected("Email/set", err)
			}
		case "$flagged":
			if err := h.Store.SetStarred(ctx, accountID, messageID, op.on); err != nil {
				return unexpected("Email/set", err)
			}
		case "$draft":
			if err := h.Store.SetDraft(ctx, accountID, messageID, op.on); err != nil {
				return unexpected("Email/set", err)
			}
		}
		// A keyword change is a local change until the provider confirms it. The
		// marker is set once per write, after the branch, so a keyword added here
		// later cannot quietly skip the write-back. $draft is left out: a draft is
		// this port's own row and has no server copy to mark.
		if op.name != "$draft" {
			if err := h.Store.MarkFlagsPending(ctx, accountID, messageID); err != nil {
				return unexpected("Email/set", err)
			}
		}
	}
	return nil
}
