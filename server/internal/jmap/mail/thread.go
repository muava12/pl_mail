package mail

import (
	"context"
	"encoding/json"
	"strconv"
)

// Thread/get. A thread object on the reference is the thread id plus its email ids;
// everything else a client shows comes from Email/get.

// threadGet answers Thread/get. The reference's thread objects are the thread id
// plus its email ids; everything else a client shows comes from Email/get.
func (h *Handler) threadGet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		IDs []string `json:"ids"`
	}
	if err := json.Unmarshal(args, &req); err != nil || len(req.IDs) == 0 {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "ids is required."}
	}

	list := make([]map[string]any, 0, len(req.IDs))
	notFound := make([]string, 0)
	for _, raw := range req.IDs {
		threadID, err := strconv.Atoi(raw)
		if err != nil {
			notFound = append(notFound, raw)
			continue
		}
		emailIDs, err := h.Store.EmailIDsByThread(ctx, accountID, int32(threadID))
		if err != nil || len(emailIDs) == 0 {
			notFound = append(notFound, raw)
			continue
		}
		list = append(list, map[string]any{"id": raw, "emailIds": emailIDs})
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": notFound}, nil
}
