//go:build integration

package store

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"
)

// The calendar writes, against the frozen tables: what a row holds after one, what
// the change log records, and the three refusals a client can act on. The split
// between read and write is the same split the reads have (#173, #119).

// calendarZone is the zone the fixture calendar is in.
var calendarZone = time.FixedZone("Europe/Berlin", 2*60*60)

// writeEvent is one event as a test asks for it to be stored, in UTC like every
// column in this family.
func writeEvent(userID, calendarID int32, uid string, start time.Time) CalendarEventWrite {
	// The object carries the wall clock the zone belongs to, not the instant: the
	// same split the columns make, and the reason a row is written from both.
	local := start.In(calendarZone)
	object, _ := EncodeJSCalendar(map[string]any{
		"@type": "Event", "uid": uid, "title": "Kickoff",
		"start": local.Format("2006-01-02T15:04:05"), "duration": "PT1H",
		"timeZone": "Europe/Berlin",
	})
	return CalendarEventWrite{
		UserID: userID, CalendarID: calendarID, UID: uid,
		StartsAt: start, EndsAt: start.Add(time.Hour), TimeZone: "Europe/Berlin",
		Title: "Kickoff", Location: "Raum Elbe", Status: "confirmed", Privacy: "public",
		JSCalendar: object,
	}
}

func TestCalendarWritesLandInTheFrozenTables(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, _, calendarID := fixtureCalendar(t, s)

	// The calendar a write is scoped to answers for its owner, and for nobody else.
	row, err := s.CalendarByID(ctx, userID, calendarID)
	if err != nil || row.ID != calendarID || row.TimeZone != "Europe/Berlin" || row.ReadOnly {
		t.Fatalf("CalendarByID = %+v, %v; want the fixture calendar", row, err)
	}
	otherUser, _, _ := fixtureCalendar(t, s)
	if _, err := s.CalendarByID(ctx, otherUser, calendarID); !errors.Is(err, ErrCalendarNotFound) {
		t.Fatalf("another user read calendar %d: %v, want ErrCalendarNotFound", calendarID, err)
	}

	start := time.Date(2026, time.June, 2, 7, 0, 0, 0, time.UTC)
	id, err := s.CreateCalendarEvent(ctx, writeEvent(userID, calendarID, "kickoff@plmail.test", start))
	if err != nil {
		t.Fatalf("CreateCalendarEvent: %v", err)
	}

	// What went in is what comes back: the instant, the zone beside it, the title,
	// the place, and the object the columns project.
	events, err := s.CalendarEventsByID(ctx, userID, []int32{id})
	if err != nil || len(events) != 1 {
		t.Fatalf("CalendarEventsByID = %+v, %v", events, err)
	}
	got := events[0]
	if !got.StartsAt.Equal(start) || !got.EndsAt.Equal(start.Add(time.Hour)) {
		t.Errorf("times = %s..%s, want %s..%s", got.StartsAt, got.EndsAt, start, start.Add(time.Hour))
	}
	if got.TimeZone != "Europe/Berlin" || got.Title != "Kickoff" || got.Location != "Raum Elbe" {
		t.Errorf("row = %+v, want the values written", got)
	}
	var object map[string]any
	if err := json.Unmarshal(got.JSCalendar, &object); err != nil {
		t.Fatalf("stored object %s: %v", got.JSCalendar, err)
	}
	if object["start"] != "2026-06-02T09:00:00" {
		t.Errorf("stored start = %v, want the local wall clock the zone belongs to", object["start"])
	}

	// The change log moved, so the JMAP state a client reads is not a constant.
	state, err := s.CalendarState(ctx, userID)
	if err != nil || state == 0 {
		t.Fatalf("CalendarState = %d, %v; want a sequence the create appended", state, err)
	}

	// The uid is the event's identity inside one calendar, and the frozen schema
	// enforces it.
	if _, err := s.CreateCalendarEvent(ctx, writeEvent(userID, calendarID, "kickoff@plmail.test", start)); !errors.Is(err, ErrEventUID) {
		t.Fatalf("a second event with the same uid = %v, want ErrEventUID", err)
	}

	// An update rewrites the row and answers notFound for somebody else's id.
	moved := writeEvent(userID, calendarID, "kickoff@plmail.test", start.Add(2*time.Hour))
	moved.Title = "Quartalsplanung"
	moved.Status = "tentative"
	moved.Recurring = true
	until := time.Date(2026, time.July, 1, 0, 0, 0, 0, time.UTC)
	moved.RecurUntil = &until
	if err := s.UpdateCalendarEvent(ctx, id, moved); err != nil {
		t.Fatalf("UpdateCalendarEvent: %v", err)
	}
	events, err = s.CalendarEventsByID(ctx, userID, []int32{id})
	if err != nil || len(events) != 1 {
		t.Fatalf("after update: %+v, %v", events, err)
	}
	got = events[0]
	if got.Title != "Quartalsplanung" || got.Status != "tentative" || !got.Recurring ||
		got.RecurUntil == nil || !got.RecurUntil.Equal(until) {
		t.Errorf("row after update = %+v, want the patched values", got)
	}
	if !got.StartsAt.Equal(start.Add(2 * time.Hour)) {
		t.Errorf("starts_at = %s, want the patched instant", got.StartsAt)
	}

	other := writeEvent(otherUser, 0, "kickoff@plmail.test", start)
	if err := s.UpdateCalendarEvent(ctx, id, other); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("another user updated event %d: %v, want ErrEventNotFound", id, err)
	}
	if err := s.DeleteCalendarEvent(ctx, otherUser, id); !errors.Is(err, ErrEventNotFound) {
		t.Fatalf("another user destroyed event %d: %v, want ErrEventNotFound", id, err)
	}

	// A destroy removes the row and its stored exceptions with it.
	if _, err := s.pool.Exec(ctx, `
		INSERT INTO calendar_event_occurrence
		    (recurrence_id, starts_at, ends_at, is_override, cancelled, event_id, calendar_id, usr_id)
		VALUES ($1, $1, $2, false, true, $3, $4, $5)`,
		start.AddDate(0, 0, 7), start.AddDate(0, 0, 7).Add(time.Hour), id, calendarID, userID); err != nil {
		t.Fatalf("insert occurrence: %v", err)
	}
	if err := s.DeleteCalendarEvent(ctx, userID, id); err != nil {
		t.Fatalf("DeleteCalendarEvent: %v", err)
	}
	if events, err := s.CalendarEventsByID(ctx, userID, []int32{id}); err != nil || len(events) != 0 {
		t.Fatalf("the destroyed event still reads: %+v, %v", events, err)
	}
	if rows, err := s.CalendarOccurrences(ctx, []int32{id},
		time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC)); err != nil || len(rows) != 0 {
		t.Fatalf("the destroyed event kept its exceptions: %+v, %v", rows, err)
	}

	// Three writes, three change log rows, three kinds.
	var kinds []string
	rows, err := s.pool.Query(ctx,
		`SELECT change_kind FROM calendar_change_log WHERE user_id = $1 ORDER BY sequence`, userID)
	if err != nil {
		t.Fatalf("read change log: %v", err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			t.Fatalf("scan change log: %v", err)
		}
		kinds = append(kinds, kind)
	}
	if len(kinds) != 3 || kinds[0] != CalendarChangeCreated ||
		kinds[1] != CalendarChangeUpdated || kinds[2] != CalendarChangeDestroyed {
		t.Fatalf("change log = %v, want created, updated, destroyed", kinds)
	}
}

// An all-day event is floating: its column holds local midnight and the zone is
// NULL, which is what the reference means by a floating event.
func TestCalendarAllDayEventIsFloating(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, _, calendarID := fixtureCalendar(t, s)

	in := writeEvent(userID, calendarID, "holiday@plmail.test",
		time.Date(2026, time.June, 2, 0, 0, 0, 0, time.UTC))
	in.AllDay = true
	in.TimeZone = ""
	in.EndsAt = in.StartsAt.Add(24 * time.Hour)

	id, err := s.CreateCalendarEvent(ctx, in)
	if err != nil {
		t.Fatalf("CreateCalendarEvent: %v", err)
	}
	events, err := s.CalendarEventsByID(ctx, userID, []int32{id})
	if err != nil || len(events) != 1 {
		t.Fatalf("CalendarEventsByID = %+v, %v", events, err)
	}
	if !events[0].AllDay || events[0].TimeZone != "" {
		t.Fatalf("row = %+v, want an all-day event with no zone", events[0])
	}

	var zone *string
	if err := s.pool.QueryRow(ctx, `SELECT time_zone FROM calendar_event WHERE id = $1`, id).Scan(&zone); err != nil {
		t.Fatalf("read time_zone: %v", err)
	}
	if zone != nil {
		t.Fatalf("time_zone = %q, want NULL on a floating event", *zone)
	}
}
