package calendar

import (
	"context"
	"encoding/json"
	"sort"
	"strconv"
	"time"

	"github.com/muava12/pl_mail/server/internal/store"
)

// Calendar is one row of the frozen calendar table, as the month view needs it.
type Calendar struct {
	ID        int32
	Name      string
	Color     string
	TimeZone  string
	Visible   bool
	ReadOnly  bool
	SortOrder int
}

// Query is one read of the calendar_event family.
//
// CalendarIDs nil means every calendar the user owns, which is what the JMAP
// filter's absent "inCalendar" means. Title and UID are the two text filters the
// month view and a JMAP client send.
type Query struct {
	UserID      int32
	CalendarIDs []int32
	Window      Window
	Title       string
	UID         string
}

// Instance is one occurrence together with the event it came from: what a month
// grid draws, and what CalendarEvent/get answers.
type Instance struct {
	Event      Event
	Occurrence Occurrence
}

// Store is the persistence this package reads: the calendar family of the frozen
// schema, read by internal/store. It is an interface so that a test can drive the
// reader over a narrow fake, and so the package keeps no driver import.
type Store interface {
	UserOfAccount(ctx context.Context, accountID int32) (int32, error)
	Calendars(ctx context.Context, userID int32) ([]store.CalendarRow, error)
	CalendarState(ctx context.Context, userID int32) (int64, error)
	CalendarEventsInWindow(ctx context.Context, q store.CalendarWindowQuery) ([]store.CalendarEventRow, error)
	CalendarEventsByID(ctx context.Context, userID int32, ids []int32) ([]store.CalendarEventRow, error)
	CalendarOccurrences(ctx context.Context, eventIDs []int32, from, to time.Time) ([]store.CalendarOccurrenceRow, error)
}

// Reader answers the calendar tables. The read is the store's; what this type adds
// is the meaning: which rows the window can hold, how a recurrence expands, and
// what a row is as an Event.
type Reader struct {
	store Store
}

// NewReader wraps a store.
func NewReader(s Store) *Reader { return &Reader{store: s} }

// UserOfAccount maps a JMAP account onto the owning user row. The calendar family
// is keyed by usr_id, the JMAP session by account id, and the whole read path
// needs both.
func (r *Reader) UserOfAccount(ctx context.Context, accountID int32) (int32, error) {
	return r.store.UserOfAccount(ctx, accountID)
}

// Calendars lists the calendars the month view can draw.
func (r *Reader) Calendars(ctx context.Context, userID int32) ([]Calendar, error) {
	rows, err := r.store.Calendars(ctx, userID)
	if err != nil {
		return nil, err
	}
	out := make([]Calendar, 0, len(rows))
	for _, row := range rows {
		out = append(out, Calendar{
			ID:        row.ID,
			Name:      row.Name,
			Color:     row.Color,
			TimeZone:  row.TimeZone,
			Visible:   row.Visible,
			ReadOnly:  row.ReadOnly,
			SortOrder: row.SortOrder,
		})
	}
	return out, nil
}

// State is the JMAP query state for the user's calendar: the last sequence the
// frozen calendar_change_log recorded. The port writes no change log of its own
// yet, so the state is 0 until the sync slice starts appending; 0 is a legal JMAP
// state, and cannotCalculateChanges is reported honestly beside it.
func (r *Reader) State(ctx context.Context, userID int32) (string, error) {
	sequence, err := r.store.CalendarState(ctx, userID)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(sequence, 10), nil
}

// EventsInWindow reads the rows that could have an instance in the window.
//
// The bound is widened by a day here, and the exact test happens in the
// expansion, where the zone is known: every timestamp in this family is a wall
// clock, so a comparison in SQL would compare a local time with an instant. The
// store's query is the loose prefilter the index can answer.
func (r *Reader) EventsInWindow(ctx context.Context, q Query) ([]Event, error) {
	rows, err := r.store.CalendarEventsInWindow(ctx, store.CalendarWindowQuery{
		UserID:      q.UserID,
		CalendarIDs: q.CalendarIDs,
		From:        q.Window.From.Add(-overrideSlack),
		To:          q.Window.To.Add(overrideSlack),
		Title:       q.Title,
		UID:         q.UID,
	})
	if err != nil {
		return nil, err
	}
	out := make([]Event, 0, len(rows))
	for _, row := range rows {
		out = append(out, eventFromRow(row))
	}
	return out, nil
}

// Get answers CalendarEvent/get: the named events, in the order asked.
func (r *Reader) Get(ctx context.Context, userID int32, ids []int32) ([]Event, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := r.store.CalendarEventsByID(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int32]Event, len(rows))
	for _, row := range rows {
		e := eventFromRow(row)
		byID[e.ID] = e
	}
	out := make([]Event, 0, len(ids))
	for _, id := range ids {
		if e, ok := byID[id]; ok {
			out = append(out, e)
		}
	}
	return out, nil
}

// Instances expands the events in the window into the occurrences a month draws.
// Cancelled instances stay out: a client does not paint an event the user
// declined, and JMAP still reports it through Get with expandRecurrences false.
func (r *Reader) Instances(ctx context.Context, q Query) ([]Instance, error) {
	events, err := r.EventsInWindow(ctx, q)
	if err != nil {
		return nil, err
	}
	if len(events) == 0 {
		return nil, nil
	}

	ids := make([]int32, 0, len(events))
	for _, e := range events {
		ids = append(ids, e.ID)
	}
	byEvent, err := r.occurrenceRows(ctx, ids, q.Window)
	if err != nil {
		return nil, err
	}

	out := make([]Instance, 0, len(events))
	for _, e := range events {
		occ := Expand(e, q.Window.From, q.Window.To)
		occ = ApplyRows(occ, byEvent[e.ID], e, q.Window.From, q.Window.To)
		for _, item := range occ {
			if item.Cancelled {
				continue
			}
			out = append(out, Instance{Event: e, Occurrence: item})
		}
	}

	SortInstances(out)
	return out, nil
}

// Ids is CalendarEvent/query: the ids of the events that have at least one live
// instance in the window, in the order their first instance starts.
func (r *Reader) Ids(ctx context.Context, q Query) ([]int32, error) {
	instances, err := r.Instances(ctx, q)
	if err != nil {
		return nil, err
	}
	seen := make(map[int32]bool, len(instances))
	ids := make([]int32, 0, len(instances))
	for _, item := range instances {
		if seen[item.Event.ID] {
			continue
		}
		seen[item.Event.ID] = true
		ids = append(ids, item.Event.ID)
	}
	return ids, nil
}

// occurrenceRows reads the exceptions stored for these events, grouped by event.
func (r *Reader) occurrenceRows(ctx context.Context, eventIDs []int32, w Window) (map[int32][]Occurrence, error) {
	rows, err := r.store.CalendarOccurrences(ctx, eventIDs, w.From.Add(-overrideSlack), w.To.Add(overrideSlack))
	if err != nil {
		return nil, err
	}
	out := make(map[int32][]Occurrence, len(eventIDs))
	for _, row := range rows {
		out[row.EventID] = append(out[row.EventID], Occurrence{
			EventID:      row.EventID,
			CalendarID:   row.CalendarID,
			RecurrenceID: row.RecurrenceID,
			Start:        row.Start,
			End:          row.End,
			IsOverride:   row.IsOverride,
			Cancelled:    row.Cancelled,
		})
	}
	return out, nil
}

// SortInstances orders a month or a list: by the instance's start, then by event.
func SortInstances(list []Instance) {
	sort.SliceStable(list, func(i, j int) bool {
		a, b := list[i], list[j]
		if !a.Occurrence.Start.Equal(b.Occurrence.Start) {
			return a.Occurrence.Start.Before(b.Occurrence.Start)
		}
		if a.Event.ID != b.Event.ID {
			return a.Event.ID < b.Event.ID
		}
		return a.Occurrence.RecurrenceID.Before(b.Occurrence.RecurrenceID)
	})
}

// eventFromRow turns one stored row into the event a client reads.
//
// A stored object that does not decode is not a reason to drop the row: the typed
// projection is complete, and the user's event belongs on the month.
func eventFromRow(row store.CalendarEventRow) Event {
	e := Event{
		ID:         row.ID,
		CalendarID: row.CalendarID,
		UID:        row.UID,
		Sequence:   row.Sequence,
		StartsAt:   row.StartsAt,
		EndsAt:     row.EndsAt,
		TimeZone:   trimZone(row.TimeZone),
		AllDay:     row.AllDay,
		Title:      row.Title,
		Location:   row.Location,
		Status:     row.Status,
		Privacy:    row.Privacy,
		Recurring:  row.Recurring,
		RecurUntil: row.RecurUntil,
		UpdatedAt:  row.UpdatedAt,
	}

	if len(row.JSCalendar) > 0 {
		var decoded map[string]any
		if err := json.Unmarshal(row.JSCalendar, &decoded); err == nil {
			e.JS = decoded
		}
	}
	if e.JS == nil {
		e.JS = map[string]any{}
	}
	e.Rules = decodeRules(e.JS)
	e.Overrides = decodeOverrides(e.JS)
	return e
}
