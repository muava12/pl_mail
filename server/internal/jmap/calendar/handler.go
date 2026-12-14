// Package calendar answers the JMAP calendar methods this slice covers:
// CalendarEvent/get, CalendarEvent/query and CalendarEvent/set, with JSCalendar
// (RFC 8984) objects on the wire.
//
// It follows internal/jmap/mail in shape: the same account resolution, the same
// method-level error type, the same "refuse rather than invent" answers. The
// difference is that a calendar read has a window, so both methods require one:
//
//   - CalendarEvent/query without "after" and "before" is refused with
//     invalidArguments. An unbounded query over an account's whole calendar
//     history is the case RFC 8620 §5.5 names requestTooLarge for, and the month
//     view always sends a window.
//   - CalendarEvent/get expands recurrences only when it is given a window
//     (expandRecurrences true plus after and before). Without a window it returns
//     the event with its rule, which is the whole event and not a guess about how
//     far to run the rule.
package calendar

import (
	"context"
	"encoding/json"
	"strconv"
	"time"

	jmap "git.sr.ht/~rockorager/go-jmap"
	jmapserver "github.com/yno9/go-jmapserver"

	cal "github.com/muava12/pl_mail/server/internal/calendar"
)

// CapabilityURI is the calendar capability this package advertises.
const CapabilityURI jmap.URI = "urn:ietf:params:jmap:calendars"

// maxObjectsPerGet is the ceiling on ids in one CalendarEvent/get. It matches the
// mail handler's, which is the session object's maxObjectsInGet.
const maxObjectsPerGet = 500

// Method-level error types, the same strings the mail package uses.
const (
	CodeInvalidArguments = "invalidArguments"
	CodeRequestTooLarge  = "requestTooLarge"
	CodeAccountNotFound  = "accountNotFound"
	CodeServerFail       = "serverFail"
)

// MethodError is one method-level JMAP error. Type reaches the client through the
// /jmap/api/ route in cmd/plmail, which reads it with JMAPType; the library's own
// writer sends every error as serverFail (go-jmapserver@v0.1.4 server.go:313-318,
// issue #193). Description is what a client reads.
type MethodError struct {
	Type        string
	Description string
	cause       error
}

func (e *MethodError) Error() string { return e.Description }

// JMAPType is the "type" this error takes in a method response; the wire writer
// in cmd/plmail reads it.
func (e *MethodError) JMAPType() string { return e.Type }

// Unwrap exposes the underlying failure to errors.Is and errors.As.
func (e *MethodError) Unwrap() error { return e.cause }

// Handler answers CalendarEvent/get and CalendarEvent/query.
type Reader interface {
	UserOfAccount(ctx context.Context, accountID int32) (int32, error)
	State(ctx context.Context, userID int32) (string, error)
	Ids(ctx context.Context, q cal.Query) ([]int32, error)
	Get(ctx context.Context, userID int32, ids []int32) ([]cal.Event, error)
	Instances(ctx context.Context, q cal.Query) ([]cal.Instance, error)
}

// Handler answers the calendar methods.
type Handler struct {
	Reader Reader

	// Writer is where a CalendarEvent/set lands. Nil refuses every write: a read
	// surface that answered a write by doing nothing would tell a client its event
	// was saved.
	Writer Writer

	// AccountList is what Accounts() advertises, and the only accounts a call can
	// name. The handler is built per request from the accounts that request's
	// credential owns, so another user's calendar id reaches no reader.
	AccountList []jmapserver.Account
}

// Handle runs one calendar method call on the background context, because the
// library's Handler interface carries none (go-jmapserver@v0.1.4
// server.go:66-70). The /jmap/api/ route calls HandleContext instead.
func (h *Handler) Handle(method string, args json.RawMessage) (any, error) {
	return h.HandleContext(context.Background(), method, args)
}

// HandleContext runs one calendar method call on ctx, so the request's
// cancellation and its deadline reach the reader (#188).
func (h *Handler) HandleContext(ctx context.Context, method string, args json.RawMessage) (any, error) {
	account, number, err := h.resolveAccount(args)
	if err != nil {
		return nil, err
	}

	userID, err := h.Reader.UserOfAccount(ctx, number)
	if err != nil {
		return nil, &MethodError{Type: CodeAccountNotFound, Description: `No account "` + string(account.ID) + `" for this user.`, cause: err}
	}

	switch method {
	case "CalendarEvent/query":
		return h.query(ctx, userID, number, args)
	case "CalendarEvent/get":
		return h.get(ctx, userID, number, args)
	case "CalendarEvent/set":
		return h.set(ctx, userID, number, args)
	default:
		// The mail handler answers unknown methods itself; this one is only
		// reached for a CalendarEvent method, so an unknown one is a programming
		// error rather than a client error.
		return nil, &MethodError{Type: "unknownMethod", Description: "Unknown calendar method " + method + "."}
	}
}

// query answers CalendarEvent/query: the ids of the events with an instance in the
// window.
func (h *Handler) query(ctx context.Context, userID, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Filter struct {
			After      string          `json:"after"`
			Before     string          `json:"before"`
			InCalendar json.RawMessage `json:"inCalendar"`
			Title      string          `json:"title"`
			UID        string          `json:"uid"`
		} `json:"filter"`
		Position int `json:"position"`
		Limit    int `json:"limit"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: "filter must be an object."}
	}

	window, err := parseWindow(req.Filter.After, req.Filter.Before)
	if err != nil {
		return nil, err
	}
	calendarIDs, err := idSet(req.Filter.InCalendar)
	if err != nil {
		return nil, err
	}

	ids, err := h.Reader.Ids(ctx, cal.Query{
		UserID:      userID,
		CalendarIDs: calendarIDs,
		Window:      window,
		Title:       req.Filter.Title,
		UID:         req.Filter.UID,
	})
	if err != nil {
		return nil, unexpected("CalendarEvent/query", err)
	}

	total := len(ids)
	position := req.Position
	if position < 0 {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"position" must be zero or more.`}
	}
	if position > total {
		position = total
	}
	page := ids[position:]
	if req.Limit > 0 && req.Limit < len(page) {
		page = page[:req.Limit]
	}

	state, err := h.Reader.State(ctx, userID)
	if err != nil {
		return nil, unexpected("CalendarEvent/query", err)
	}

	response := map[string]any{
		"accountId":           strconv.Itoa(int(accountID)),
		"queryState":          state,
		"canCalculateChanges": false,
		"position":            position,
		"ids":                 idList(page),
		"total":               total,
	}
	return response, nil
}

// get answers CalendarEvent/get: the named events as JSCalendar objects, or their
// instances when the client asks for expansion inside a window.
func (h *Handler) get(ctx context.Context, userID, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		IDs               []string `json:"ids"`
		Properties        []string `json:"properties"`
		ExpandRecurrences *bool    `json:"expandRecurrences"`
		After             string   `json:"after"`
		Before            string   `json:"before"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"ids" is required for CalendarEvent/get.`}
	}
	if len(req.IDs) == 0 {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `A non-empty "ids" is required for CalendarEvent/get.`}
	}
	if len(req.IDs) > maxObjectsPerGet {
		return nil, &MethodError{Type: CodeRequestTooLarge, Description: "At most " + strconv.Itoa(maxObjectsPerGet) + " ids per CalendarEvent/get."}
	}

	expand := req.ExpandRecurrences != nil && *req.ExpandRecurrences
	var window cal.Window
	if expand {
		parsed, err := parseWindow(req.After, req.Before)
		if err != nil {
			return nil, err
		}
		window = parsed
	}

	ids := make([]int32, 0, len(req.IDs))
	notFound := make([]string, 0)
	for _, raw := range req.IDs {
		id, convErr := strconv.Atoi(raw)
		if convErr != nil {
			notFound = append(notFound, raw)
			continue
		}
		ids = append(ids, int32(id))
	}

	events, err := h.Reader.Get(ctx, userID, ids)
	if err != nil {
		return nil, unexpected("CalendarEvent/get", err)
	}

	list := make([]map[string]any, 0, len(events))
	if !expand {
		found := make(map[int32]bool, len(events))
		for _, e := range events {
			found[e.ID] = true
			list = append(list, selectProperties(e.JSCalendar(), req.Properties))
		}
		// An id that names no event of this account is notFound, which is what a
		// client reads to learn that the event it holds is gone (RFC 8620 §5.1).
		for _, id := range ids {
			if !found[id] {
				notFound = append(notFound, strconv.Itoa(int(id)))
			}
		}
	} else {
		instances, err := h.Reader.Instances(ctx, cal.Query{UserID: userID, Window: window, CalendarIDs: nil})
		if err != nil {
			return nil, unexpected("CalendarEvent/get", err)
		}
		wanted := make(map[int32]bool, len(ids))
		for _, id := range ids {
			wanted[id] = true
		}
		for _, item := range instances {
			if !wanted[item.Event.ID] {
				continue
			}
			list = append(list, selectProperties(item.Event.OccurrenceJSCalendar(item.Occurrence), req.Properties))
		}
	}

	// Every id that produced no object is reported, including an id that exists
	// but has no instance in the window: the client asked for instances.
	if expand {
		seen := make(map[string]bool, len(list))
		for _, obj := range list {
			if id, ok := obj["id"].(string); ok {
				seen[id] = true
			}
		}
		for _, raw := range req.IDs {
			if !seen[raw] && !contains(notFound, raw) {
				notFound = append(notFound, raw)
			}
		}
	}

	state, err := h.Reader.State(ctx, userID)
	if err != nil {
		return nil, unexpected("CalendarEvent/get", err)
	}

	return map[string]any{
		"accountId": strconv.Itoa(int(accountID)),
		"state":     state,
		"list":      list,
		"notFound":  notFound,
	}, nil
}

// resolveAccount reads "accountId" the way the mail handler does: the string is
// required, and an id this server does not serve is accountNotFound.
func (h *Handler) resolveAccount(args json.RawMessage) (jmapserver.Account, int32, error) {
	var envelope struct {
		AccountID json.RawMessage `json:"accountId"`
	}
	_ = json.Unmarshal(args, &envelope)

	var accountID string
	if len(envelope.AccountID) == 0 || json.Unmarshal(envelope.AccountID, &accountID) != nil || accountID == "" {
		return jmapserver.Account{}, 0, &MethodError{Type: CodeInvalidArguments, Description: `A string "accountId" is required.`}
	}

	for _, account := range h.AccountList {
		if string(account.ID) != accountID {
			continue
		}
		number, err := strconv.ParseInt(accountID, 10, 32)
		if err != nil {
			break
		}
		return account, int32(number), nil
	}

	return jmapserver.Account{}, 0, &MethodError{Type: CodeAccountNotFound, Description: `No account "` + accountID + `" for this user.`}
}

// parseWindow reads the two UTCDateTime bounds a calendar read carries.
func parseWindow(after, before string) (cal.Window, error) {
	if after == "" || before == "" {
		return cal.Window{}, &MethodError{
			Type:        CodeInvalidArguments,
			Description: `"after" and "before" are required: a calendar read is always a window.`,
		}
	}
	from, err := parseUTCDateTime(after)
	if err != nil {
		return cal.Window{}, &MethodError{Type: CodeInvalidArguments, Description: `"after" is not a UTCDateTime.`}
	}
	to, err := parseUTCDateTime(before)
	if err != nil {
		return cal.Window{}, &MethodError{Type: CodeInvalidArguments, Description: `"before" is not a UTCDateTime.`}
	}
	if !to.After(from) {
		return cal.Window{}, &MethodError{Type: CodeInvalidArguments, Description: `"before" must be after "after".`}
	}
	return cal.Window{From: from, To: to}, nil
}

// idSet reads a JMAP id set: an array of ids, or the "id:true" object shape.
func idSet(raw json.RawMessage) ([]int32, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var list []string
	if err := json.Unmarshal(raw, &list); err == nil {
		out := make([]int32, 0, len(list))
		for _, item := range list {
			if id, convErr := strconv.Atoi(item); convErr == nil {
				out = append(out, int32(id))
			}
		}
		return out, nil
	}
	var set map[string]bool
	if err := json.Unmarshal(raw, &set); err != nil {
		return nil, &MethodError{Type: CodeInvalidArguments, Description: `"inCalendar" must be an id set.`}
	}
	out := make([]int32, 0, len(set))
	for item, on := range set {
		if !on {
			continue
		}
		if id, convErr := strconv.Atoi(item); convErr == nil {
			out = append(out, int32(id))
		}
	}
	return out, nil
}

// selectProperties honours a "properties" list: the id always comes back, and the
// rest only when asked for.
func selectProperties(obj map[string]any, properties []string) map[string]any {
	if len(properties) == 0 {
		return obj
	}
	out := make(map[string]any, len(properties)+1)
	out["id"] = obj["id"]
	for _, name := range properties {
		if value, ok := obj[name]; ok {
			out[name] = value
		}
	}
	return out
}

func idList(ids []int32) []string {
	out := make([]string, 0, len(ids))
	for _, id := range ids {
		out = append(out, strconv.Itoa(int(id)))
	}
	return out
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

// parseUTCDateTime reads JSCalendar's UTCDateTime, the Z-suffixed form.
func parseUTCDateTime(value string) (time.Time, error) {
	return time.Parse("2006-01-02T15:04:05Z", value)
}

// unexpected turns a failure the client must not read into a serverFail.
func unexpected(method string, err error) error {
	return &MethodError{Type: CodeServerFail, Description: "The server could not answer " + method + ".", cause: err}
}
