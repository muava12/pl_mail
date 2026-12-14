package calendar

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	cal "github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/store"
)

// CalendarEvent/set: create, update and destroy an event (#119).
//
// It is the write half of this package, and it exists because the reference has
// one: CalendarEventSetMethod.php answers the same method with the same answer
// shape, and a calendar client that writes to plMail writes through it. What the
// reference decides in two classes (the protocol in the method, the vocabulary in
// JmapEventWriter) is decided here in two files: this one is the envelope and the
// per-id answers, eventinput.go is what a JSCalendar object means.
//
// Three things are deliberately the same as the reference's:
//
//   - A create, an update and a destroy each answer per id, so one bad id does not
//     lose the four good ones beside it.
//   - A refusal names what to change. `invalidProperties` carries the property
//     names, because "cannot be stored" with no noun is a sentence a client cannot
//     act on.
//   - `ifInState` is honoured rather than accepted and ignored. The calendar state
//     is the change log's last sequence, which every write here appends to, so a
//     client that read at one state and writes expecting it to still hold is told
//     `stateMismatch` instead of overwriting what it never saw.
//
// What this does NOT do, and says so rather than pretending: a single instance of
// a series cannot be written. Moving or cancelling one is a `recurrenceOverrides`
// patch keyed on the instance, and the frozen table for those
// (calendar_event_occurrence) is written by nobody in this port yet, so a patch
// that names one is refused by name.

// Writer is the write side of the calendar family, as internal/store answers it.
type Writer interface {
	CalendarByID(ctx context.Context, userID, calendarID int32) (store.CalendarRow, error)
	CreateCalendarEvent(ctx context.Context, in store.CalendarEventWrite) (int32, error)
	UpdateCalendarEvent(ctx context.Context, eventID int32, in store.CalendarEventWrite) error
	DeleteCalendarEvent(ctx context.Context, userID, eventID int32) error
}

// set answers CalendarEvent/set.
func (h *Handler) set(ctx context.Context, userID, accountID int32, args json.RawMessage) (any, error) {
	var req struct {
		Create    map[string]json.RawMessage `json:"create"`
		Update    map[string]json.RawMessage `json:"update"`
		Destroy   []string                   `json:"destroy"`
		IfInState string                     `json:"ifInState"`
	}
	if err := json.Unmarshal(args, &req); err != nil {
		return nil, &MethodError{
			Type:        CodeInvalidArguments,
			Description: "create and update must be objects, and destroy a list of ids.",
		}
	}
	if h.Writer == nil {
		return nil, &MethodError{Type: CodeServerFail, Description: "The server cannot write to a calendar."}
	}

	// Read before anything is applied: this is both the promise ifInState is
	// checked against and the oldState the answer carries, so the two describe one
	// moment (CalendarEventSetMethod.php:71-79).
	oldState, err := h.Reader.State(ctx, userID)
	if err != nil {
		return nil, unexpected("CalendarEvent/set", err)
	}
	if req.IfInState != "" && req.IfInState != oldState {
		return nil, &MethodError{
			Type:        "stateMismatch",
			Description: "The calendars have changed since that state.",
		}
	}

	created := map[string]any{}
	notCreated := map[string]any{}
	updated := map[string]any{}
	notUpdated := map[string]any{}
	destroyed := make([]string, 0, len(req.Destroy))
	notDestroyed := map[string]any{}

	for _, tempID := range sortedIDs(req.Create) {
		values, refused := parseEventValue(req.Create[tempID])
		if refused != nil {
			notCreated[tempID] = refusalOf(refused).setError()
			continue
		}
		in, refused := h.storedValue(ctx, userID, values, nil)
		if refused != nil {
			notCreated[tempID] = refusalOf(refused).setError()
			continue
		}
		id, err := h.Writer.CreateCalendarEvent(ctx, in)
		if err != nil {
			notCreated[tempID] = storeRefusal(err, in.CalendarID).setError()
			continue
		}
		created[tempID] = map[string]any{
			"id":          strconv.Itoa(int(id)),
			"uid":         in.UID,
			"calendarIds": map[string]bool{strconv.Itoa(int(in.CalendarID)): true},
			"sequence":    in.Sequence,
		}
	}

	for _, rawID := range sortedIDs(req.Update) {
		values, refused := parseEventValue(req.Update[rawID])
		if refused != nil {
			notUpdated[rawID] = refusalOf(refused).setError()
			continue
		}
		// The uid is the event's identity: RFC 5546 already decided what it is, and
		// a server that reissued it would break every reply sent about the meeting
		// (JmapEventWriter.php:198-200).
		if values.uid != nil {
			notUpdated[rawID] = oneProperty("uid", `The uid is the event's identity and cannot be changed.`).setError()
			continue
		}
		number, convErr := strconv.Atoi(rawID)
		if convErr != nil {
			notUpdated[rawID] = notFound("No such CalendarEvent.").setError()
			continue
		}
		base, err := h.eventByID(ctx, userID, int32(number))
		if err != nil {
			notUpdated[rawID] = storeRefusal(err, 0).setError()
			continue
		}
		in, refused := h.storedValue(ctx, userID, values, &base)
		if refused != nil {
			notUpdated[rawID] = refusalOf(refused).setError()
			continue
		}
		if err := h.Writer.UpdateCalendarEvent(ctx, int32(number), in); err != nil {
			notUpdated[rawID] = storeRefusal(err, in.CalendarID).setError()
			continue
		}
		// null: the answer carries no server-set property a client could not
		// already know, which is what the reference answers too.
		updated[rawID] = nil
	}

	for _, rawID := range req.Destroy {
		number, convErr := strconv.Atoi(rawID)
		if convErr != nil {
			notDestroyed[rawID] = notFound("No such CalendarEvent.").setError()
			continue
		}
		// A read-only calendar refuses to give an event up as firmly as it refuses
		// to take one.
		base, err := h.eventByID(ctx, userID, int32(number))
		if err != nil {
			notDestroyed[rawID] = storeRefusal(err, 0).setError()
			continue
		}
		if calendar, err := h.Writer.CalendarByID(ctx, userID, base.CalendarID); err != nil {
			notDestroyed[rawID] = storeRefusal(err, base.CalendarID).setError()
			continue
		} else if calendar.ReadOnly {
			notDestroyed[rawID] = readOnlyRefusal(calendar).setError()
			continue
		}
		if err := h.Writer.DeleteCalendarEvent(ctx, userID, int32(number)); err != nil {
			notDestroyed[rawID] = storeRefusal(err, base.CalendarID).setError()
			continue
		}
		destroyed = append(destroyed, rawID)
	}

	newState, err := h.Reader.State(ctx, userID)
	if err != nil {
		return nil, unexpected("CalendarEvent/set", err)
	}

	return map[string]any{
		"accountId":    strconv.Itoa(int(accountID)),
		"oldState":     oldState,
		"newState":     newState,
		"created":      created,
		"notCreated":   notCreated,
		"updated":      updated,
		"notUpdated":   notUpdated,
		"destroyed":    destroyed,
		"notDestroyed": notDestroyed,
	}, nil
}

// storedValue resolves one create or patch into the values a row is written from.
// base is the event an update is made to, and nil for a create; the same code
// answers both, which is what keeps a create and an update from disagreeing about
// what, say, an absent duration means.
func (h *Handler) storedValue(ctx context.Context, userID int32, v *eventValues, base *cal.Event) (store.CalendarEventWrite, error) {
	in := store.CalendarEventWrite{UserID: userID}

	// The calendar the write lands on: the one the patch names, or, on an update,
	// the one the event is in now.
	calendarID := int32(0)
	switch {
	case v.hasCalendar:
		calendarID = v.calendarID
	case base != nil:
		calendarID = base.CalendarID
	default:
		return in, oneProperty("calendarIds", `A "calendarIds" naming one calendar is required.`)
	}
	calendar, err := h.Writer.CalendarByID(ctx, userID, calendarID)
	if errors.Is(err, store.ErrCalendarNotFound) {
		return in, notFound(`No calendar "` + strconv.Itoa(int(calendarID)) + `".`)
	}
	if err != nil {
		return in, err
	}
	if calendar.ReadOnly {
		return in, readOnlyRefusal(calendar)
	}
	in.CalendarID = calendarID

	// An all-day event is floating: the same wall-clock day everywhere, no zone at
	// all, which is what the reference means by "local midnight with a null
	// timeZone" (CalendarController.php:410-418).
	allDay := v.allDay != nil && *v.allDay
	if v.allDay == nil && base != nil {
		allDay = base.AllDay
	}
	in.AllDay = allDay

	zoneName := calendar.TimeZone
	if base != nil {
		zoneName = base.TimeZone
	}
	if v.zone.named {
		if v.zone.floating {
			zoneName = ""
		} else {
			zoneName = v.zone.name
		}
	}
	if allDay {
		zoneName = ""
	}
	in.TimeZone = zoneName
	zone := cal.LoadLocation(zoneName)

	// The wall clock the event is written as: what the patch named, or what is
	// stored, read back in the event's own zone.
	var wall time.Time
	switch {
	case v.start != nil:
		if !allDay && v.start.dateOnly {
			return in, oneProperty("start",
				`A timed event needs a LocalDateTime (2006-01-02T15:04:05); a LocalDate is an all-day start.`)
		}
		wall = v.start.wall
		if allDay {
			wall = time.Date(wall.Year(), wall.Month(), wall.Day(), 0, 0, 0, 0, time.UTC)
		}
	case base != nil:
		wall = base.StartsAt.In(zone)
	default:
		return in, oneProperty("start", `"start" is required for a new event.`)
	}

	// The length: what the patch named, or what is stored, or the reference's own
	// default (JmapEventWriter.php:78-81).
	length := time.Duration(0)
	switch {
	case v.length != nil:
		length = *v.length
	case base != nil:
		length = base.Duration()
	case allDay:
		length = 24 * time.Hour
	default:
		length = time.Hour
	}
	if allDay {
		// A whole number of days, and at least one: an all-day event that ends
		// where it starts is a row no view can draw (CalendarController.php:496-500).
		days := int(length / (24 * time.Hour))
		if length%(24*time.Hour) != 0 {
			days++
		}
		if days < 1 {
			days = 1
		}
		length = time.Duration(days) * 24 * time.Hour
	}

	// The columns hold the instant in UTC and the zone beside it; an all-day event
	// floats, so its instant is the local midnight itself.
	if allDay {
		in.StartsAt = time.Date(wall.Year(), wall.Month(), wall.Day(), 0, 0, 0, 0, time.UTC)
	} else {
		in.StartsAt = time.Date(wall.Year(), wall.Month(), wall.Day(),
			wall.Hour(), wall.Minute(), wall.Second(), 0, zone).UTC()
	}
	in.EndsAt = in.StartsAt.Add(length)

	// Everything below is a value the patch named, or the stored one, or the
	// reference's default.
	title := ""
	location := ""
	description := ""
	status := "confirmed"
	privacy := "public"
	color := ""
	sequence := 0
	uid := ""
	var rule map[string]any
	var alerts map[string]any

	if base != nil {
		title, location, status, privacy = base.Title, base.Location, base.Status, base.Privacy
		sequence, uid = base.Sequence, base.UID
		description, _ = base.JS["description"].(string)
		color, _ = base.JS["color"].(string)
		rule = storedRule(base)
		alerts = storedAlerts(base)
	}
	if v.title != nil {
		title = *v.title
	}
	if strings.TrimSpace(title) == "" {
		return in, oneProperty("title", `"title" must be a non-empty string.`)
	}
	if v.hasLocs && v.loc != nil {
		location = *v.loc
	}
	if v.descr != nil {
		description = *v.descr
	}
	if v.status != nil {
		status = *v.status
	}
	if v.color != nil {
		color = *v.color
	}
	if v.rules.named {
		rule = v.rules.rule
	}
	if v.alerts.named {
		alerts = v.alerts.value
	}
	switch {
	case v.uid != nil && base == nil:
		uid = *v.uid
	case uid == "":
		uid = mintedUID()
	}

	in.UID = uid
	in.Sequence = sequence
	in.Title = title
	in.Location = location
	in.Status = status
	in.Privacy = privacy
	in.Recurring = rule != nil
	in.RecurUntil, err = untilOf(rule)
	if err != nil {
		return in, err
	}

	var stored map[string]any
	if base != nil {
		stored = base.JS
	}
	object := canonicalEvent(in, wall, rule, alerts, description, color, stored)
	encoded, err := store.EncodeJSCalendar(object)
	if err != nil {
		return in, err
	}
	in.JSCalendar = encoded
	return in, nil
}

// eventByID reads one event of this user, and answers notFound for an id that is
// not theirs: only one of notFound and forbidden keeps a stranger from learning
// that the id exists.
func (h *Handler) eventByID(ctx context.Context, userID, id int32) (cal.Event, error) {
	events, err := h.Reader.Get(ctx, userID, []int32{id})
	if err != nil {
		return cal.Event{}, err
	}
	if len(events) == 0 {
		return cal.Event{}, store.ErrEventNotFound
	}
	return events[0], nil
}

// refusalOf keeps a refusal a refusal. An error this package did not raise is a
// serverFail, for the reason unexpected() gives.
func refusalOf(err error) *setRefusal {
	var refusal *setRefusal
	if errors.As(err, &refusal) {
		return refusal
	}
	return &setRefusal{Type: CodeServerFail, Description: "The server could not write this event."}
}

// storeRefusal turns a store refusal into the SetError a client reads.
func storeRefusal(err error, calendarID int32) *setRefusal {
	switch {
	case errors.Is(err, store.ErrCalendarNotFound):
		return notFound(`No calendar "` + strconv.Itoa(int(calendarID)) + `".`)
	case errors.Is(err, store.ErrCalendarReadOnly):
		return &setRefusal{
			Type:        "forbidden",
			Description: `Calendar "` + strconv.Itoa(int(calendarID)) + `" is read-only; it mirrors somewhere that does not accept writes.`,
		}
	case errors.Is(err, store.ErrEventNotFound):
		return notFound("No such CalendarEvent.")
	case errors.Is(err, store.ErrEventUID):
		return oneProperty("uid", "This calendar already holds an event with that uid.")
	}
	return refusalOf(err)
}

// readOnlyRefusal is the sentence a mirror answers a write with. It is refused
// here rather than accepted and pushed, because a client told "updated" would see
// the next pull silently revert it (JmapEventWriter.php:307-317).
func readOnlyRefusal(calendar store.CalendarRow) *setRefusal {
	return &setRefusal{
		Type:        "forbidden",
		Description: `Calendar "` + strconv.Itoa(int(calendar.ID)) + `" is read-only; it mirrors somewhere that does not accept writes.`,
	}
}

// storedRule is the one recurrence rule an event already carries, in the shape the
// stored object holds it (RFC 8984 files the rules in a list).
func storedRule(e *cal.Event) map[string]any {
	if e.JS == nil {
		return nil
	}
	list, ok := e.JS["recurrenceRules"].([]any)
	if !ok || len(list) == 0 {
		return nil
	}
	rule, _ := list[0].(map[string]any)
	return rule
}

// storedAlerts is the alarm map an event already carries.
func storedAlerts(e *cal.Event) map[string]any {
	if e.JS == nil {
		return nil
	}
	alerts, ok := e.JS["alerts"].(map[string]any)
	if !ok {
		return nil
	}
	return alerts
}

// untilOf reads the rule's end, which the frozen schema projects into a column
// beside the rule. An `until` this server cannot read is refused rather than
// stored: a rule with an end nobody can compute expands forever.
func untilOf(rule map[string]any) (*time.Time, error) {
	if rule == nil {
		return nil, nil
	}
	raw, ok := rule["until"].(string)
	if !ok || raw == "" {
		return nil, nil
	}
	for _, layout := range []string{utcDateTime, localDateTime} {
		if at, err := time.Parse(layout, raw); err == nil {
			return &at, nil
		}
	}
	return nil, oneProperty("recurrenceRules",
		`A rule's "until" must be a LocalDateTime (2006-01-02T15:04:05) or a UTCDateTime.`)
}

// mintedUID is the identity every other calendar matches this event on: 32 hex
// characters and the literal domain, the same shape CalendarEventWriter::newUid
// mints, so an event made here and one made there are indistinguishable.
func mintedUID() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		// crypto/rand does not fail on a working system; a fallback that could
		// collide is worse than one that is unique by the clock.
		return strconv.FormatInt(time.Now().UnixNano(), 16) + newUID("")
	}
	return newUID(hex.EncodeToString(buf))
}

// sortedIDs orders the ids of a create or an update map, so one call answers its
// ids in a stable order rather than in map order.
func sortedIDs[T any](m map[string]T) []string {
	out := make([]string, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}
