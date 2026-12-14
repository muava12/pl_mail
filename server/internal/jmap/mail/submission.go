package mail

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"strconv"

	"github.com/muava12/pl_mail/server/internal/store"
)

// The EmailSubmission methods: a send request recorded, cancelled inside the undo
// window, and listed. Delivery itself belongs to the transport slice.

// submissionSet records a send request. Delivery itself is the transport slice:
// this answers the protocol honestly — the intent is stored, and nothing claims
// it left the building.
//
// The row is due after UndoWindow, so a client that offers undo has something
// real to cancel. The cancel is this method's own update: undoStatus "canceled"
// withdraws the request, and a request that already left is refused rather than
// answered with a cancellation that did not happen.
func (h *Handler) submissionSet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Create map[string]struct {
			EmailID json.RawMessage `json:"emailId"`
		} `json:"create"`
		Update map[string]struct {
			UndoStatus string `json:"undoStatus"`
		} `json:"update"`
		OnSuccessDestroyEmail []string `json:"onSuccessDestroyEmail"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "create must be an object."}
	}

	created := map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}
	_ = req.OnSuccessDestroyEmail

	for _, tempID := range sortedKeys(req.Create) {
		patch := req.Create[tempID]
		var emailID string
		if err := json.Unmarshal(patch.EmailID, &emailID); err != nil || emailID == "" {
			notCreated[tempID] = map[string]any{"type": CodeInvalidArguments, "description": "emailId is required."}
			continue
		}
		id, convErr := strconv.Atoi(emailID)
		if convErr != nil {
			notCreated[tempID] = map[string]any{"type": "invalidProperties", "description": "emailId is not an id."}
			continue
		}
		if err := h.Store.MarkSubmission(ctx, accountID, int32(id), UndoWindow); err != nil {
			log.Printf("jmap: EmailSubmission/set: %v", err)
			notCreated[tempID] = map[string]any{"type": "invalidEmail", "description": serverFailDescription}
			continue
		}
		created[tempID] = map[string]any{"id": submissionID(int32(id)), "undoStatus": "pending"}
	}

	for _, rawID := range sortedKeys(req.Update) {
		patch := req.Update[rawID]
		messageID, ok := parseSubmissionID(rawID)
		if !ok {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		if patch.UndoStatus != "canceled" {
			notUpdated[rawID] = map[string]any{
				"type":        "invalidProperties",
				"description": "Only undoStatus \"canceled\" can be set on a submission.",
			}
			continue
		}
		if err := h.Store.CancelSubmission(ctx, accountID, messageID); err != nil {
			if errors.Is(err, store.ErrNotPending) {
				notUpdated[rawID] = map[string]any{
					"type":        "cannotUnsend",
					"description": "This message is not waiting to be sent, so it cannot be taken back.",
				}
				continue
			}
			notUpdated[rawID] = errorObject(unexpected("EmailSubmission/set", err))
			continue
		}
		updated[rawID] = map[string]any{"undoStatus": "canceled"}
	}

	if (len(created) > 0 || len(updated) > 0) && h.Notify != nil {
		h.Notify()
	}
	return map[string]any{
		"accountId":  strconv.Itoa(int(accountID)),
		"created":    created,
		"notCreated": notCreated,
		"updated":    updated,
		"notUpdated": notUpdated,
	}, nil
}

// submissionID names one submission on the wire. The frozen schema records a
// send request on the message row, so the message id is the whole identity.
func submissionID(messageID int32) string { return "s" + strconv.Itoa(int(messageID)) }

// parseSubmissionID reads the id submissionSet minted. Anything else names no
// submission this server has.
func parseSubmissionID(raw string) (int32, bool) {
	if len(raw) < 2 || raw[0] != 's' {
		return 0, false
	}
	number, err := strconv.Atoi(raw[1:])
	if err != nil {
		return 0, false
	}
	return int32(number), true
}

// submissionGet lists the recorded send requests.
func (h *Handler) submissionGet(ctx context.Context, accountID int32) (any, error) {
	subs, err := h.Store.Submissions(ctx, accountID)
	if err != nil {
		return nil, serverFail("EmailSubmission/get", err)
	}
	list := make([]map[string]any, 0, len(subs))
	for _, sub := range subs {
		state := "pending"
		if sub.Cancelled {
			state = "canceled"
		}
		list = append(list, map[string]any{
			"id":             "s" + strconv.Itoa(int(sub.ID)),
			"emailId":        strconv.Itoa(int(sub.MessageID)),
			"sendAt":         sub.SendAt,
			"undoStatus":     map[bool]string{true: "canceled", false: "pending"}[sub.Cancelled],
			"deliveryStatus": map[string]any{},
			"_state":         state,
		})
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}
