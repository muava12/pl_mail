package mail

import (
	"context"
	"strconv"
	"strings"
)

// Mailbox/get: the account's mailboxes with their stored counters, and the parent a
// client draws the tree from.

// mailboxGet answers Mailbox/get: the account's mailboxes with their stored
// counters (MailboxGetMethod.php returns the row counters, not a recount).
// parentId comes from the paths, because the frozen schema has no parent column
// (mailbox_set.go:196-215).
func (h *Handler) mailboxGet(ctx context.Context, accountID int32) (any, error) {
	boxes, err := h.Store.Mailboxes(ctx, accountID)
	if err != nil {
		return nil, serverFail("Mailbox/get", err)
	}
	parents := mailboxParents(boxes)
	list := make([]map[string]any, 0, len(boxes))
	for _, b := range boxes {
		row := map[string]any{
			"id":           strconv.Itoa(int(b.ID)),
			"name":         b.Name,
			"totalEmails":  b.Total,
			"unreadEmails": b.Unread,
			"sortOrder":    int(b.ID),
		}
		if b.Role != "" {
			row["role"] = strings.TrimPrefix(b.Role, "\\")
		}
		if parent, ok := parents[b.ID]; ok {
			row["parentId"] = strconv.Itoa(int(parent))
		} else if b.ParentID != 0 {
			row["parentId"] = strconv.Itoa(int(b.ParentID))
		}
		list = append(list, row)
	}
	return map[string]any{"accountId": strconv.Itoa(int(accountID)), "list": list, "notFound": []string{}}, nil
}
