package mail

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/muava12/pl_mail/server/internal/jmap/query"
	"github.com/muava12/pl_mail/server/internal/store"
)

// The two /query methods a mail client runs before it reads anything else.
//
// Mailbox/query (RFC 8621 §2.3) is what a client uses to find "the folder with
// role trash" or "the folder called Archive" without fetching every mailbox.
// EmailSubmission/query (§7.3) lists the sends the account has queued.
//
// Both answer here rather than in SQL: an account holds a handful of folders and
// a handful of queued sends, and Store.Mailboxes and Store.Submissions are the
// reads that already exist for them.

// queryWindow is the "position"/"limit"/"calculateTotal" triple both methods
// take, with the reference's defaults: position 0, a limit of MaxLimit, and a
// total unless the client declines it (EmailQueryMethod.php:53-102).
type queryWindow struct {
	position       int
	limit          int
	calculateTotal bool
}

// parseWindow reads the window arguments a query call carries.
func parseWindow(args json.RawMessage) (queryWindow, error) {
	var envelope struct {
		Position       json.RawMessage `json:"position"`
		Limit          json.RawMessage `json:"limit"`
		CalculateTotal json.RawMessage `json:"calculateTotal"`
		Anchor         json.RawMessage `json:"anchor"`
	}
	_ = json.Unmarshal(args, &envelope)

	window := queryWindow{limit: query.MaxLimit, calculateTotal: true}

	if !isNull(envelope.Position) {
		if err := json.Unmarshal(envelope.Position, &window.position); err != nil || window.position < 0 {
			return window, &MethodError{Type: CodeInvalidArguments, Description: `"position" must be a non-negative integer.`}
		}
	}
	if !isNull(envelope.Limit) {
		if err := json.Unmarshal(envelope.Limit, &window.limit); err != nil || window.limit < 0 {
			return window, &MethodError{Type: CodeInvalidArguments, Description: `"limit" must be a non-negative integer or null.`}
		}
		if window.limit > query.MaxLimit {
			window.limit = query.MaxLimit
		}
	}
	if !isNull(envelope.CalculateTotal) {
		if err := json.Unmarshal(envelope.CalculateTotal, &window.calculateTotal); err != nil {
			return window, &MethodError{Type: CodeInvalidArguments, Description: `"calculateTotal" must be a boolean.`}
		}
	}
	// Paging by anchor is refused everywhere on this server, as it is for
	// Email/query: the client pages by position instead
	// (EmailQueryMethod.php:76-80).
	if !isNull(envelope.Anchor) {
		return window, &MethodError{
			Type:        CodeUnsupportedFilter,
			Description: `Anchor-based paging is not supported; use "position".`,
		}
	}

	return window, nil
}

// page applies the window to ids, and adds "total" when the client asked for it.
func (w queryWindow) page(ids []string) (page []string, total *int) {
	if ids == nil {
		ids = []string{}
	}
	total = nil
	if w.calculateTotal {
		count := len(ids)
		total = &count
	}

	if w.position >= len(ids) {
		return []string{}, total
	}
	end := w.position + w.limit
	if end > len(ids) {
		end = len(ids)
	}
	return ids[w.position:end], total
}

// mailboxQuery answers Mailbox/query: the account's folders, filtered, ordered
// and windowed.
//
// The conditions are the two a client needs to find a folder without listing
// them: "role" (an RFC 8621 mailbox role such as "trash") and "name" (a
// case-insensitive contains). Anything else is unsupportedFilter rather than a
// condition quietly dropped, because a filter that matches too many folders
// hands the client the wrong mailbox.
func (h *Handler) mailboxQuery(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	window, err := parseWindow(args)
	if err != nil {
		return nil, err
	}

	var envelope struct {
		Filter json.RawMessage `json:"filter"`
		Sort   json.RawMessage `json:"sort"`
	}
	_ = json.Unmarshal(args, &envelope)

	role, name, err := mailboxFilter(envelope.Filter)
	if err != nil {
		return nil, err
	}
	sorts, err := mailboxSort(envelope.Sort)
	if err != nil {
		return nil, err
	}

	boxes, err := h.Store.Mailboxes(ctx, accountID)
	if err != nil {
		return nil, serverFail("Mailbox/query", err)
	}

	matched := make([]store.MailboxRow, 0, len(boxes))
	for _, box := range boxes {
		if role != "" && !strings.EqualFold(strings.TrimPrefix(box.Role, `\`), role) {
			continue
		}
		if name != "" && !strings.Contains(strings.ToLower(box.Name), strings.ToLower(name)) {
			continue
		}
		matched = append(matched, box)
	}
	sortMailboxes(matched, sorts)

	ids := make([]string, 0, len(matched))
	for _, box := range matched {
		ids = append(ids, strconv.Itoa(int(box.ID)))
	}
	page, total := window.page(ids)

	state, err := h.Store.ObjectState(ctx, accountID, "Mailbox")
	if err != nil {
		return nil, serverFail("Mailbox/query", err)
	}

	answer := map[string]any{
		"accountId":  strconv.Itoa(int(accountID)),
		"queryState": state,
		// Mailbox/changes cannot compute a delta (changes.go), so a client must
		// re-run this query rather than ask what changed.
		"canCalculateChanges": false,
		"position":            window.position,
		"ids":                 page,
		"limit":               window.limit,
	}
	if total != nil {
		answer["total"] = *total
	}
	return answer, nil
}

// mailboxFilter reads the conditions Mailbox/query supports. An empty filter, or
// none at all, matches every folder.
func mailboxFilter(raw json.RawMessage) (role, name string, err error) {
	if isNull(raw) {
		return "", "", nil
	}

	var conditions map[string]json.RawMessage
	if err := json.Unmarshal(raw, &conditions); err != nil {
		return "", "", &MethodError{Type: CodeInvalidArguments, Description: `"filter" must be an object or null.`}
	}

	for _, property := range sortedKeys(conditions) {
		value := conditions[property]
		switch property {
		case "role":
			if err := stringCondition("role", value, &role); err != nil {
				return "", "", err
			}
		case "name":
			if err := stringCondition("name", value, &name); err != nil {
				return "", "", err
			}
		default:
			return "", "", &MethodError{
				Type:        CodeUnsupportedFilter,
				Description: `Filter condition "` + property + `" is not supported.`,
			}
		}
	}
	return role, name, nil
}

// stringCondition reads one string condition, refusing a value that is not a
// non-empty string.
func stringCondition(property string, value json.RawMessage, into *string) error {
	var text string
	if isNull(value) || json.Unmarshal(value, &text) != nil || text == "" {
		return &MethodError{
			Type:        CodeInvalidArguments,
			Description: `"` + property + `" must be a non-empty string.`,
		}
	}
	*into = text
	return nil
}

// mailboxComparator is one Comparator of Mailbox/query's "sort".
type mailboxComparator struct {
	property  string
	ascending bool
}

// mailboxSortable is the two properties this port can order folders by: the name
// a client shows, and the sortOrder Mailbox/get reports (the row id, which is
// also the default order).
var mailboxSortable = map[string]bool{"name": true, "sortOrder": true}

// mailboxSort reads the comparators, or refuses one this port cannot order by
// (unsupportedSort, as Email/query does for its own whitelist).
func mailboxSort(raw json.RawMessage) ([]mailboxComparator, error) {
	if isNull(raw) {
		return nil, nil
	}

	var entries []json.RawMessage
	if err := json.Unmarshal(raw, &entries); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"sort" must be an array or null.`}
	}

	sorts := make([]mailboxComparator, 0, len(entries))
	for _, entry := range entries {
		var comparator struct {
			Property    json.RawMessage `json:"property"`
			IsAscending json.RawMessage `json:"isAscending"`
		}
		if err := json.Unmarshal(entry, &comparator); err != nil {
			return nil, &MethodError{Type: CodeInvalidArguments, Description: `Each "sort" entry must be a Comparator object.`}
		}

		var property string
		if isNull(comparator.Property) || json.Unmarshal(comparator.Property, &property) != nil {
			return nil, &MethodError{Type: CodeInvalidArguments, Description: `A Comparator requires a string "property".`}
		}
		if !mailboxSortable[property] {
			return nil, &MethodError{Type: CodeUnsupportedSort, Description: `Cannot sort on "` + property + `".`}
		}

		ascending := true
		if !isNull(comparator.IsAscending) {
			if err := json.Unmarshal(comparator.IsAscending, &ascending); err != nil {
				return nil, &MethodError{Type: CodeInvalidArguments, Description: `"isAscending" must be a boolean.`}
			}
		}
		sorts = append(sorts, mailboxComparator{property: property, ascending: ascending})
	}
	return sorts, nil
}

// sortMailboxes orders the folders in place, with the id as the tiebreaker so
// two folders with the same name keep a stable order across calls.
func sortMailboxes(boxes []store.MailboxRow, sorts []mailboxComparator) {
	if len(sorts) == 0 {
		sort.SliceStable(boxes, func(i, j int) bool { return boxes[i].ID < boxes[j].ID })
		return
	}

	sort.SliceStable(boxes, func(i, j int) bool {
		left, right := boxes[i], boxes[j]
		for _, clause := range sorts {
			comparison := 0
			switch clause.property {
			case "name":
				comparison = strings.Compare(strings.ToLower(left.Name), strings.ToLower(right.Name))
			default: // sortOrder
				comparison = int(left.ID) - int(right.ID)
			}
			if comparison == 0 {
				continue
			}
			if clause.ascending {
				return comparison < 0
			}
			return comparison > 0
		}
		return left.ID < right.ID
	})
}

// submissionQuery answers EmailSubmission/query: the sends this account has
// queued, newest first, which is the order Store.Submissions returns them in.
//
// No filter condition is supported, and that is honest rather than lazy: the
// reference's submission filters are about delivery status, which this port does
// not track. An empty filter object matches every submission, as RFC 8620
// requires of a filter with no conditions.
func (h *Handler) submissionQuery(ctx context.Context, accountID int32, args json.RawMessage) (any, error) {
	window, err := parseWindow(args)
	if err != nil {
		return nil, err
	}

	var envelope struct {
		Filter json.RawMessage `json:"filter"`
		Sort   json.RawMessage `json:"sort"`
	}
	_ = json.Unmarshal(args, &envelope)

	if !isNull(envelope.Filter) {
		var conditions map[string]json.RawMessage
		if err := json.Unmarshal(envelope.Filter, &conditions); err != nil {
			return nil, &MethodError{Type: CodeInvalidArguments, Description: `"filter" must be an object or null.`}
		}
		if len(conditions) > 0 {
			property := sortedKeys(conditions)[0]
			return nil, &MethodError{
				Type:        CodeUnsupportedFilter,
				Description: `Filter condition "` + property + `" is not supported.`,
			}
		}
	}
	if !isNull(envelope.Sort) {
		var entries []json.RawMessage
		if err := json.Unmarshal(envelope.Sort, &entries); err != nil {
			return nil, &MethodError{Type: CodeInvalidArguments, Description: `"sort" must be an array or null.`}
		}
		if len(entries) > 0 {
			return nil, &MethodError{
				Type:        CodeUnsupportedSort,
				Description: "EmailSubmission/query answers newest first and cannot sort otherwise.",
			}
		}
	}

	subs, err := h.Store.Submissions(ctx, accountID)
	if err != nil {
		return nil, serverFail("EmailSubmission/query", err)
	}
	ids := make([]string, 0, len(subs))
	for _, sub := range subs {
		ids = append(ids, submissionID(sub.MessageID))
	}
	page, total := window.page(ids)

	state, err := h.Store.ObjectState(ctx, accountID, "EmailSubmission")
	if err != nil {
		return nil, serverFail("EmailSubmission/query", err)
	}

	answer := map[string]any{
		"accountId":           strconv.Itoa(int(accountID)),
		"queryState":          state,
		"canCalculateChanges": false,
		"position":            window.position,
		"ids":                 page,
		"limit":               window.limit,
	}
	if total != nil {
		answer["total"] = *total
	}
	return answer, nil
}
