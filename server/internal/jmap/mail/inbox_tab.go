package mail

import (
	"context"
	"encoding/json"
	"strconv"
)

// The tab methods: the category strip's tabs, the one account's unified inbox, and
// the /changes answer this port can honestly compute for tabs.

// inboxTabGet answers InboxTab/get: the category strip's tabs as rows.
func (h *Handler) inboxTabGet(ctx context.Context, accountID int32) (any, error) {
	tabs, err := h.Store.InboxTabs(ctx, accountID)
	if err != nil {
		return nil, serverFail("InboxTab/get", err)
	}
	list := make([]map[string]any, 0, len(tabs))
	for i, t := range tabs {
		list = append(list, map[string]any{
			"id":        strconv.Itoa(int(t.ID)),
			"name":      t.Name,
			"sortOrder": i,
		})
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// unifiedInboxGet answers UnifiedInbox/get: the reader's sidebar groups, each with
// the accounts whose Inbox it lists (#265, #218).
//
// Every account of a person answers with the same groups — the shapes belong to
// the reader, not to the mailbox the call named — which is what lets one call
// describe a sidebar whose Inbox row holds two accounts. An account that was
// never put in a group is in the reader's first one, so a second mailbox appears
// in the same Inbox without anybody arranging it.
func (h *Handler) unifiedInboxGet(ctx context.Context, accountID int32) (any, error) {
	userID, err := h.Store.UserOfAccount(ctx, accountID)
	if err != nil {
		return nil, serverFail("UnifiedInbox/get", err)
	}
	groups, err := h.Store.UnifiedInboxes(ctx, userID)
	if err != nil {
		return nil, serverFail("UnifiedInbox/get", err)
	}

	list := make([]map[string]any, 0, len(groups))
	for index, group := range groups {
		accountIDs := make([]string, 0, len(group.AccountIDs))
		for _, id := range group.AccountIDs {
			accountIDs = append(accountIDs, strconv.Itoa(int(id)))
		}
		list = append(list, map[string]any{
			"id":         strconv.Itoa(int(group.ID)),
			"name":       group.Name,
			"icon":       group.Icon,
			"sortOrder":  index,
			"isOther":    group.IsOther,
			"accountIds": accountIDs,
		})
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}

// inboxTabChanges answers InboxTab/changes with the same honesty as Email/changes:
// the port keeps no change log for tabs, so only the empty state is computable.
func (h *Handler) inboxTabChanges(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		SinceState string `json:"sinceState"`
	}
	_ = json.Unmarshal(args, &req)

	tabs, err := h.Store.InboxTabs(ctx, accountID)
	if err != nil {
		return nil, serverFail("InboxTab/changes", err)
	}
	current := "0"
	if len(tabs) > 0 {
		current = strconv.Itoa(int(tabs[len(tabs)-1].ID))
	}

	base := map[string]any{
		"accountId":      strconv.Itoa(int(accountID)),
		"oldState":       req.SinceState,
		"newState":       current,
		"hasMoreChanges": false,
		"updated":        []string{},
		"destroyed":      []string{},
	}
	if req.SinceState == "" {
		created := make([]string, 0, len(tabs))
		for _, t := range tabs {
			created = append(created, strconv.Itoa(int(t.ID)))
		}
		base["created"] = created
		return base, nil
	}
	if req.SinceState == current {
		base["created"] = []string{}
		return base, nil
	}
	return nil, &MethodError{Type: "cannotCalculateChanges", Description: "This server cannot calculate changes from that state."}
}
