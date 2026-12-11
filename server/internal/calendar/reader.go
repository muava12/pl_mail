package calendar

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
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

// Reader answers the calendar tables. It takes the pool rather than the store so
// the store package keeps owning one method per mailbox concern; the calendar
// family is read here, against the same frozen schema.
type Reader struct {
	pool *pgxpool.Pool
}

// NewReader wraps a pool.
func NewReader(pool *pgxpool.Pool) *Reader { return &Reader{pool: pool} }

// eventColumns is the projection the reader depends on. It is explicit so a
// column added to the frozen schema cannot silently change a scan.
const eventColumns = `e.id, e.calendar_id, e.uid, e.sequence, e.starts_at, e.ends_at,
	COALESCE(e.time_zone, ''), e.is_all_day, COALESCE(e.title, ''), COALESCE(e.location, ''),
	e.status, e.privacy, e.is_recurring, e.recurrence_until, e.jscalendar, e.updated_at`

// UserOfAccount maps a JMAP account onto the owning user row. The calendar family
// is keyed by usr_id, the JMAP session by account id, and the whole read path
// needs both.
func (r *Reader) UserOfAccount(ctx context.Context, accountID int32) (int32, error) {
	var userID int32
	err := r.pool.QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, accountID).Scan(&userID)
	if err != nil {
		return 0, fmt.Errorf("calendar: account %d: %w", accountID, err)
	}
	return userID, nil
}

// Calendars lists the calendars the month view can draw.
func (r *Reader) Calendars(ctx context.Context, userID int32) ([]Calendar, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT id, name, color, COALESCE(time_zone, ''), is_visible, is_read_only, sort_order
		FROM calendar
		WHERE usr_id = $1
		ORDER BY sort_order, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("calendar: list calendars: %w", err)
	}
	defer rows.Close()

	out := make([]Calendar, 0, 4)
	for rows.Next() {
		var c Calendar
		if err := rows.Scan(&c.ID, &c.Name, &c.Color, &c.TimeZone, &c.Visible, &c.ReadOnly, &c.SortOrder); err != nil {
			return nil, fmt.Errorf("calendar: scan calendar: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// State is the JMAP query state for the user's calendar: the last sequence the
// frozen calendar_change_log recorded. The port writes no change log of its own
// yet, so the state is 0 until the sync slice starts appending; 0 is a legal JMAP
// state, and cannotCalculateChanges is reported honestly beside it.
func (r *Reader) State(ctx context.Context, userID int32) (string, error) {
	var sequence int64
	err := r.pool.QueryRow(ctx, `SELECT COALESCE(max(sequence), 0) FROM calendar_change_log WHERE user_id = $1`, userID).Scan(&sequence)
	if err != nil {
		return "", fmt.Errorf("calendar: state: %w", err)
	}
	return strconv.FormatInt(sequence, 10), nil
}

// EventsInWindow reads the rows that could have an instance in the window.
//
// The SQL prefilter is loose on purpose: every timestamp in this family is a wall
// clock and the zone that turns it into an instant is a column beside it, so a
// comparison in SQL would compare a local time with an instant. The bound is
// widened by a day and the exact test happens in the expansion, where the zone is
// known. The index still does the work: it needs a range, not an exact edge.
func (r *Reader) EventsInWindow(ctx context.Context, q Query) ([]Event, error) {
	from := q.Window.From.Add(-overrideSlack)
	to := q.Window.To.Add(overrideSlack)

	rows, err := r.pool.Query(ctx, `
		SELECT `+eventColumns+`
		FROM calendar_event e
		WHERE e.usr_id = $1
		  AND ($2::int[] IS NULL OR e.calendar_id = ANY($2))
		  AND (
		        (e.ends_at > $3 AND e.starts_at < $4)
		     OR (e.is_recurring AND e.starts_at < $4
		         AND (e.recurrence_until IS NULL OR e.recurrence_until >= $3))
		      )
		  AND ($5 = '' OR strpos(lower(COALESCE(e.title, '')), lower($5)) > 0)
		  AND ($6 = '' OR e.uid = $6)
		ORDER BY e.starts_at, e.id`, q.UserID, q.CalendarIDs, from, to, q.Title, q.UID)
	if err != nil {
		return nil, fmt.Errorf("calendar: events in window: %w", err)
	}
	defer rows.Close()

	out := make([]Event, 0, 16)
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// eventsByID reads named events. A JMAP CalendarEvent/get names ids, not a
// window, so the whole event is read and the caller decides how to expand it.
func (r *Reader) eventsByID(ctx context.Context, userID int32, ids []int32) ([]Event, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT `+eventColumns+`
		FROM calendar_event e
		WHERE e.usr_id = $1 AND e.id = ANY($2)
		ORDER BY e.id`, userID, ids)
	if err != nil {
		return nil, fmt.Errorf("calendar: events by id: %w", err)
	}
	defer rows.Close()

	out := make([]Event, 0, len(ids))
	for rows.Next() {
		e, err := scanEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// Get answers CalendarEvent/get: the named events, in the order asked.
func (r *Reader) Get(ctx context.Context, userID int32, ids []int32) ([]Event, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	events, err := r.eventsByID(ctx, userID, ids)
	if err != nil {
		return nil, err
	}
	byID := make(map[int32]Event, len(events))
	for _, e := range events {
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
	rows, err := r.occurrenceRows(ctx, ids, q.Window)
	if err != nil {
		return nil, err
	}

	out := make([]Instance, 0, len(events))
	for _, e := range events {
		occ := Expand(e, q.Window.From, q.Window.To)
		occ = ApplyRows(occ, rows[e.ID], e, q.Window.From, q.Window.To)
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

// occurrenceRows reads the exceptions stored for these events. The span column is
// generated and GiST-indexed, so the overlap test is the indexed one.
func (r *Reader) occurrenceRows(ctx context.Context, eventIDs []int32, w Window) (map[int32][]Occurrence, error) {
	from := w.From.Add(-overrideSlack)
	to := w.To.Add(overrideSlack)

	rows, err := r.pool.Query(ctx, `
		SELECT event_id, calendar_id, recurrence_id, starts_at, ends_at, is_override, cancelled
		FROM calendar_event_occurrence
		WHERE event_id = ANY($1) AND span && tsrange($2::timestamp, $3::timestamp, '[)')
		ORDER BY recurrence_id`, eventIDs, from, to)
	if err != nil {
		return nil, fmt.Errorf("calendar: occurrence rows: %w", err)
	}
	defer rows.Close()

	out := make(map[int32][]Occurrence, len(eventIDs))
	for rows.Next() {
		var occ Occurrence
		if err := rows.Scan(&occ.EventID, &occ.CalendarID, &occ.RecurrenceID, &occ.Start, &occ.End, &occ.IsOverride, &occ.Cancelled); err != nil {
			return nil, fmt.Errorf("calendar: scan occurrence: %w", err)
		}
		out[occ.EventID] = append(out[occ.EventID], occ)
	}
	return out, rows.Err()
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

func scanEvent(src pgx.Rows) (Event, error) {
	var (
		e       Event
		zone    string
		until   *time.Time
		rawJS   []byte
		status  string
		privacy string
	)
	err := src.Scan(&e.ID, &e.CalendarID, &e.UID, &e.Sequence, &e.StartsAt, &e.EndsAt,
		&zone, &e.AllDay, &e.Title, &e.Location, &status, &privacy,
		&e.Recurring, &until, &rawJS, &e.UpdatedAt)
	if err != nil {
		return Event{}, fmt.Errorf("calendar: scan event: %w", err)
	}

	e.TimeZone = trimZone(zone)
	e.Status = status
	e.Privacy = privacy
	e.RecurUntil = until

	// A stored object that does not decode is not a reason to drop the row: the
	// typed projection is complete, and the user's event belongs on the month.
	if len(rawJS) > 0 {
		var decoded map[string]any
		if err := json.Unmarshal(rawJS, &decoded); err == nil {
			e.JS = decoded
		}
	}
	if e.JS == nil {
		e.JS = map[string]any{}
	}
	e.Rules = decodeRules(e.JS)
	e.Overrides = decodeOverrides(e.JS)
	return e, nil
}
