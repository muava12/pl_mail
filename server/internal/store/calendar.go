package store

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
)

// The calendar family is read here, against the same frozen schema as every other
// table in this package: internal/calendar keeps the expansion, the JSCalendar
// wire format and the window arithmetic, and holds no SQL (#173).
//
// Two facts about these tables decide what a row looks like on the way out:
//
//   - Every timestamp column is "timestamp without time zone", a wall clock. The
//     zone that turns it into an instant is a column beside it, so a row carries
//     both and the caller decides what to compare.
//   - calendar_event.jscalendar holds the full JSCalendar object, and the typed
//     columns beside it are a projection of that object. The projection wins on
//     read, so the JSON travels as bytes and internal/calendar decodes what it
//     names.

// CalendarRow is one row of the frozen calendar table, as the month view needs it.
type CalendarRow struct {
	ID        int32
	Name      string
	Color     string
	TimeZone  string
	Visible   bool
	ReadOnly  bool
	SortOrder int
}

// CalendarEventRow is one calendar_event row, column for column.
type CalendarEventRow struct {
	ID         int32
	CalendarID int32
	UID        string
	Sequence   int
	// StartsAt and EndsAt are wall clock in TimeZone, not instants.
	StartsAt  time.Time
	EndsAt    time.Time
	TimeZone  string
	AllDay    bool
	Title     string
	Location  string
	Status    string
	Privacy   string
	Recurring bool
	// RecurUntil is the rule's end, wall clock like StartsAt. Nil means the rule
	// runs on.
	RecurUntil *time.Time
	// JSCalendar is the stored object. Empty means the column is NULL.
	JSCalendar []byte
	UpdatedAt  time.Time
}

// CalendarOccurrenceRow is one stored exception: an override of one instance or
// its cancellation. The expansion itself is never stored.
type CalendarOccurrenceRow struct {
	EventID      int32
	CalendarID   int32
	RecurrenceID time.Time
	Start        time.Time
	End          time.Time
	IsOverride   bool
	Cancelled    bool
}

// CalendarWindowQuery is one read of the calendar_event family.
//
// CalendarIDs nil means every calendar the user owns, which is what the JMAP
// filter's absent "inCalendar" means. Title and UID are the two text filters the
// month view and a JMAP client send. From and To are a prefilter: the caller
// widens them by its own slack, because a comparison in SQL would compare a wall
// clock with an instant.
type CalendarWindowQuery struct {
	UserID      int32
	CalendarIDs []int32
	From        time.Time
	To          time.Time
	Title       string
	UID         string
}

// UserOfAccount maps a JMAP account onto the owning user row. The calendar family
// is keyed by usr_id, the JMAP session by account id, and the whole read path
// needs both.
func (s *Store) UserOfAccount(ctx context.Context, accountID int32) (int32, error) {
	var userID int32
	err := s.pool.QueryRow(ctx, `SELECT usr_id FROM account WHERE id = $1`, accountID).Scan(&userID)
	if err != nil {
		return 0, fmt.Errorf("calendar: account %d: %w", accountID, err)
	}
	return userID, nil
}

// Calendars lists the calendars the month view can draw.
func (s *Store) Calendars(ctx context.Context, userID int32) ([]CalendarRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT id, name, color, COALESCE(time_zone, ''), is_visible, is_read_only, sort_order
		FROM calendar
		WHERE usr_id = $1
		ORDER BY sort_order, id`, userID)
	if err != nil {
		return nil, fmt.Errorf("calendar: list calendars: %w", err)
	}
	defer rows.Close()

	out := make([]CalendarRow, 0, 4)
	for rows.Next() {
		var c CalendarRow
		if err := rows.Scan(&c.ID, &c.Name, &c.Color, &c.TimeZone, &c.Visible, &c.ReadOnly, &c.SortOrder); err != nil {
			return nil, fmt.Errorf("calendar: scan calendar: %w", err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// CalendarState is the JMAP query state for the user's calendar: the last
// sequence the frozen calendar_change_log recorded. The port writes no change log
// of its own yet, so the state is 0 until the sync slice starts appending; 0 is a
// legal JMAP state, and cannotCalculateChanges is reported honestly beside it.
func (s *Store) CalendarState(ctx context.Context, userID int32) (int64, error) {
	var sequence int64
	err := s.pool.QueryRow(ctx,
		`SELECT COALESCE(max(sequence), 0) FROM calendar_change_log WHERE user_id = $1`, userID).Scan(&sequence)
	if err != nil {
		return 0, fmt.Errorf("calendar: state: %w", err)
	}
	return sequence, nil
}

// eventColumns is the projection the calendar read depends on. It is explicit so
// a column added to the frozen schema cannot silently change a scan.
const eventColumns = `e.id, e.calendar_id, e.uid, e.sequence, e.starts_at, e.ends_at,
	COALESCE(e.time_zone, ''), e.is_all_day, COALESCE(e.title, ''), COALESCE(e.location, ''),
	e.status, e.privacy, e.is_recurring, e.recurrence_until, e.jscalendar, e.updated_at`

// CalendarEventsInWindow reads the rows that could have an instance in the window.
//
// The SQL prefilter is loose on purpose: every timestamp in this family is a wall
// clock and the zone that turns it into an instant is a column beside it, so the
// query widens the bound the caller gives it by a day and the exact test happens
// in the expansion, where the zone is known. The index still does the work: it
// needs a range, not an exact edge.
func (s *Store) CalendarEventsInWindow(ctx context.Context, q CalendarWindowQuery) ([]CalendarEventRow, error) {
	rows, err := s.pool.Query(ctx, `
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
		ORDER BY e.starts_at, e.id`, q.UserID, q.CalendarIDs, q.From, q.To, q.Title, q.UID)
	if err != nil {
		return nil, fmt.Errorf("calendar: events in window: %w", err)
	}
	defer rows.Close()

	out := make([]CalendarEventRow, 0, 16)
	for rows.Next() {
		e, err := scanCalendarEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CalendarEventsByID reads named events. A JMAP CalendarEvent/get names ids, not a
// window, so the whole event is read and the caller decides how to expand it.
func (s *Store) CalendarEventsByID(ctx context.Context, userID int32, ids []int32) ([]CalendarEventRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT `+eventColumns+`
		FROM calendar_event e
		WHERE e.usr_id = $1 AND e.id = ANY($2)
		ORDER BY e.id`, userID, ids)
	if err != nil {
		return nil, fmt.Errorf("calendar: events by id: %w", err)
	}
	defer rows.Close()

	out := make([]CalendarEventRow, 0, len(ids))
	for rows.Next() {
		e, err := scanCalendarEvent(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

// CalendarOccurrences reads the exceptions stored for these events. The span
// column is generated and GiST-indexed, so the overlap test is the indexed one.
func (s *Store) CalendarOccurrences(ctx context.Context, eventIDs []int32, from, to time.Time) ([]CalendarOccurrenceRow, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT event_id, calendar_id, recurrence_id, starts_at, ends_at, is_override, cancelled
		FROM calendar_event_occurrence
		WHERE event_id = ANY($1) AND span && tsrange($2::timestamp, $3::timestamp, '[)')
		ORDER BY recurrence_id`, eventIDs, from, to)
	if err != nil {
		return nil, fmt.Errorf("calendar: occurrence rows: %w", err)
	}
	defer rows.Close()

	out := make([]CalendarOccurrenceRow, 0, 8)
	for rows.Next() {
		var occ CalendarOccurrenceRow
		if err := rows.Scan(&occ.EventID, &occ.CalendarID, &occ.RecurrenceID,
			&occ.Start, &occ.End, &occ.IsOverride, &occ.Cancelled); err != nil {
			return nil, fmt.Errorf("calendar: scan occurrence: %w", err)
		}
		out = append(out, occ)
	}
	return out, rows.Err()
}

// scanCalendarEvent reads one calendar_event row. A NULL jscalendar stays empty
// bytes: a row whose object is missing is still a row.
func scanCalendarEvent(src pgx.Rows) (CalendarEventRow, error) {
	var e CalendarEventRow
	err := src.Scan(&e.ID, &e.CalendarID, &e.UID, &e.Sequence, &e.StartsAt, &e.EndsAt,
		&e.TimeZone, &e.AllDay, &e.Title, &e.Location, &e.Status, &e.Privacy,
		&e.Recurring, &e.RecurUntil, &e.JSCalendar, &e.UpdatedAt)
	if err != nil {
		return CalendarEventRow{}, fmt.Errorf("calendar: scan event: %w", err)
	}
	return e, nil
}
