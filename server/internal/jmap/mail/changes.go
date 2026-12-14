package mail

import (
	"context"
	"encoding/json"
	"strconv"
)

// The /changes methods the port registers. RFC 8620 §5.2 asks one question:
// what changed between the state a client holds and the state now. Answering it
// needs a log of changes, and the Go server writes none: jmap_change_log is in
// the frozen schema and this port's writes leave it empty, so ObjectState
// answers "0" for every object type.
//
// Three answers are honest without a log, and they are the ones Email/changes
// already gives (below):
//
//   - the client holds no state yet, so everything is new: "created" is every id
//     the account has;
//   - the client holds the current state, so nothing changed;
//   - the client holds any other state, which cannot be calculated:
//     cannotCalculateChanges, and the client refetches.
//
// The alternative, an empty delta for every state, is the bug this file exists
// to avoid: a client would believe its mailbox is up to date forever.

// changeAnswer builds the response of one /changes method from the ids the
// account holds now. current is called only when the client needs them.
func (h *Handler) changeAnswer(ctx context.Context, accountID int32, method, objectType, sinceState string, current func(context.Context) ([]string, error)) (any, error) {
	state, err := h.Store.ObjectState(ctx, accountID, objectType)
	if err != nil {
		return nil, serverFail(method, err)
	}

	answer := map[string]any{
		"accountId":      strconv.Itoa(int(accountID)),
		"oldState":       sinceState,
		"newState":       state,
		"hasMoreChanges": false,
	}

	switch sinceState {
	case state:
		answer["created"] = []string{}
		answer["updated"] = []string{}
		answer["destroyed"] = []string{}
		return answer, nil
	case "":
		ids, err := current(ctx)
		if err != nil {
			return nil, serverFail(method, err)
		}
		if ids == nil {
			ids = []string{}
		}
		answer["created"] = ids
		answer["updated"] = []string{}
		answer["destroyed"] = []string{}
		return answer, nil
	default:
		return nil, &MethodError{
			Type:        "cannotCalculateChanges",
			Description: "This server cannot calculate changes from that state.",
		}
	}
}

// sinceStateOf reads the one argument every /changes method takes.
func sinceStateOf(args json.RawMessage) string {
	var req struct {
		SinceState string `json:"sinceState"`
	}
	_ = json.Unmarshal(args, &req)
	return req.SinceState
}

// mailboxChanges answers Mailbox/changes. A new mailbox, a rename and a destroy
// are the changes a client asks about; none of them is recorded, so the answers
// are the three changeAnswer can give.
func (h *Handler) mailboxChanges(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	return h.changeAnswer(ctx, accountID, "Mailbox/changes", "Mailbox", sinceStateOf(args),
		func(ctx context.Context) ([]string, error) {
			boxes, err := h.Store.Mailboxes(ctx, accountID)
			if err != nil {
				return nil, err
			}
			ids := make([]string, 0, len(boxes))
			for _, box := range boxes {
				ids = append(ids, strconv.Itoa(int(box.ID)))
			}
			return ids, nil
		})
}

// threadChanges answers Thread/changes: the conversations the account holds.
func (h *Handler) threadChanges(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	return h.changeAnswer(ctx, accountID, "Thread/changes", "Thread", sinceStateOf(args),
		func(ctx context.Context) ([]string, error) {
			return h.Store.AllThreadIDs(ctx, accountID)
		})
}

// identityChanges answers Identity/changes. One account has one identity in this
// port (Identity/get answers the account row), so the account id is the whole
// list.
func (h *Handler) identityChanges(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	return h.changeAnswer(ctx, accountID, "Identity/changes", "Identity", sinceStateOf(args),
		func(context.Context) ([]string, error) {
			return []string{strconv.Itoa(int(accountID))}, nil
		})
}

// emailChanges answers Email/changes. The port has no change log of its own yet:
// the reference's jmap_change_log is written by its ingest, not ours. So the
// honest answers are "nothing changed" and, for the empty state, "everything is
// new"; any other old state asks the client to refetch instead of inventing a
// delta it cannot compute (RFC 8620 §5.2 cannotCalculateChanges).
func (h *Handler) emailChanges(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		SinceState string `json:"sinceState"`
	}
	_ = json.Unmarshal(args, &req)

	current, err := h.Store.EmailState(ctx, accountID)
	if err != nil {
		return nil, serverFail("Email/changes", err)
	}
	currentString := current

	base := map[string]any{
		"accountId":      strconv.Itoa(int(accountID)),
		"oldState":       req.SinceState,
		"newState":       currentString,
		"hasMoreChanges": false,
	}

	if req.SinceState == currentString {
		base["created"] = []string{}
		base["updated"] = []string{}
		base["destroyed"] = []string{}
		return base, nil
	}
	if req.SinceState == "" {
		ids, err := h.Store.AllMessageIDs(ctx, accountID)
		if err != nil {
			return nil, serverFail("Email/changes", err)
		}
		base["created"] = ids
		base["updated"] = []string{}
		base["destroyed"] = []string{}
		return base, nil
	}
	return nil, &MethodError{Type: "cannotCalculateChanges", Description: "This server cannot calculate changes from that state."}
}
