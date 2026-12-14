package mail

import (
	"context"
	"encoding/json"
	"strconv"
)

// SearchSnippet/get: for the ids a client already holds, the subject and a body
// window with the matched words marked.

// searchSnippetGet answers SearchSnippet/get: for the ids the client already has,
// the subject and a body window with the matched words marked. The query text
// comes from the same filter shape Email/query took.
func (h *Handler) searchSnippetGet(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		EmailIDs []string        `json:"emailIds"`
		Filter   json.RawMessage `json:"filter"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "emailIds is required."}
	}
	if len(req.EmailIDs) == 0 {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `A non-empty "emailIds" is required.`}
	}

	query := ""
	if len(req.Filter) > 0 {
		var filter map[string]json.RawMessage
		if err := json.Unmarshal(req.Filter, &filter); err == nil {
			if raw, ok := filter["text"]; ok {
				_ = json.Unmarshal(raw, &query)
			}
		}
	}

	ids := make([]int32, 0, len(req.EmailIDs))
	for _, raw := range req.EmailIDs {
		id, convErr := strconv.Atoi(raw)
		if convErr != nil {
			continue
		}
		ids = append(ids, int32(id))
	}

	snippets, err := h.Store.Snippets(ctx, accountID, ids, query)
	if err != nil {
		return nil, serverFail("SearchSnippet/get", err)
	}

	found := map[int32]bool{}
	list := make([]map[string]any, 0, len(snippets))
	for _, sn := range snippets {
		found[sn.ID] = true
		list = append(list, map[string]any{
			"emailId": strconv.Itoa(int(sn.ID)),
			"subject": sn.Subject,
			"preview": sn.Preview,
		})
	}
	notFound := make([]string, 0)
	for _, raw := range req.EmailIDs {
		id, convErr := strconv.Atoi(raw)
		if convErr != nil || !found[int32(id)] {
			notFound = append(notFound, raw)
		}
	}

	return map[string]any{
		"accountId": strconv.Itoa(int(accountID)),
		"list":      list,
		"notFound":  notFound,
	}, nil
}
