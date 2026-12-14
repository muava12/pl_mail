package mail

import (
	"context"
	"encoding/json"
	"strconv"
)

// The Identity methods: who the account may send as, and the two properties a person
// can change. replyTo is refused, because a reply-to that disagrees with the account
// is a forgery vector.

// identityGet answers Identity/get: who the account may send as. The reference
// builds it from the account plus the user's own name and signature.
func (h *Handler) identityGet(ctx context.Context, accountID int32) (any, error) {
	identities, err := h.Store.Identities(ctx, accountID)
	if err != nil {
		return nil, serverFail("Identity/get", err)
	}
	list := make([]map[string]any, 0, len(identities))
	for _, id := range identities {
		row := map[string]any{
			"id":    strconv.Itoa(int(id.AccountID)),
			"name":  id.Name,
			"email": id.Email,
		}
		if id.Signature != "" {
			row["textSignature"] = id.Signature
		}
		list = append(list, row)
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// identitySet writes the two properties the port persists: name and
// textSignature. replyTo is refused: the reference refuses it too, because a
// reply-to that disagrees with the account is a forgery vector.
func (h *Handler) identitySet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Update map[string]struct {
			Name          string  `json:"name"`
			TextSignature *string `json:"textSignature"`
			ReplyTo       any     `json:"replyTo"`
		} `json:"update"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "update must be an object."}
	}

	updated := map[string]any{}
	notUpdated := map[string]any{}

	for rawID, patch := range req.Update {
		if rawID != strconv.Itoa(int(accountID)) {
			notUpdated[rawID] = map[string]any{"type": "notFound"}
			continue
		}
		if patch.ReplyTo != nil {
			notUpdated[rawID] = map[string]any{
				"type":        "invalidProperties",
				"description": "replyTo cannot be changed.",
			}
			continue
		}
		var name *string
		if patch.Name != "" {
			name = &patch.Name
		}
		if err := h.Store.UpdateIdentity(ctx, accountID, name, patch.TextSignature); err != nil {
			notUpdated[rawID] = errorObject(serverFail("Identity/set", err))
			continue
		}
		updated[rawID] = map[string]any{}
	}

	return map[string]any{
		"accountId":  strconv.Itoa(int(accountID)),
		"updated":    updated,
		"notUpdated": notUpdated,
	}, nil
}
