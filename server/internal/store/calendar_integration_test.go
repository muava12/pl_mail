//go:build integration

package store

import (
	"context"
	"testing"
	"time"
)

// The calendar reads live here now (#173), so they are proved here: the row
// mapping, the prefilter, and the exception rows. internal/calendar's own
// integration test proves what the expansion makes of these rows; this file
// proves what the statements return.

// fixtureCalendar is one user, one account and one calendar, all in the frozen
// schema. The account is what UserOfAccount hops from, the calendar is what the
// month view lists.
func fixtureCalendar(t *testing.T, s *Store) (userID, accountID, calendarID int32) {
	t.Helper()
	ctx := context.Background()
	email := fixtureEmail("calendar-store")

	if err := s.pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Calendar', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	cleanupUser(t, s, userID)

	if err := s.pool.QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}

	if err := s.pool.QueryRow(ctx, `
		INSERT INTO calendar (name, color, time_zone, role, is_visible, sort_order,
		                      created_at, updated_at, usr_id)
		VALUES ('Work', '#2563eb', 'Europe/Berlin', 'custom', true, 3, now(), now(), $1)
		RETURNING id`, userID).Scan(&calendarID); err != nil {
		t.Fatalf("insert calendar: %v", err)
	}
	return userID, accountID, calendarID
}

// storeEvent is one calendar_event row, as the fixture writes it.
type storeEvent struct {
	uid        string
	title      string
	start      time.Time
	end        time.Time
	recurring  bool
	jscalendar string
}

func insertStoreEvent(t *testing.T, s *Store, userID, calendarID int32, seed storeEvent) int32 {
	t.Helper()
	var id int32
	err := s.pool.QueryRow(context.Background(), `
		INSERT INTO calendar_event (uid, starts_at, ends_at, time_zone, is_all_day, title,
		                            status, privacy, is_recurring, jscalendar,
		                            created_at, updated_at, calendar_id, usr_id)
		VALUES ($1, $2, $3, 'Europe/Berlin', false, $4, 'confirmed', 'public', $5, $6::jsonb,
		        now(), now(), $7, $8)
		RETURNING id`,
		seed.uid, seed.start, seed.end, seed.title, seed.recurring, seed.jscalendar,
		calendarID, userID).Scan(&id)
	if err != nil {
		t.Fatalf("insert event %s: %v", seed.uid, err)
	}
	return id
}

func TestCalendarReadsAnswerFromTheFrozenTables(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, accountID, calendarID := fixtureCalendar(t, s)

	owner, err := s.UserOfAccount(ctx, accountID)
	if err != nil || owner != userID {
		t.Fatalf("UserOfAccount = %d, %v; want %d", owner, err, userID)
	}

	calendars, err := s.Calendars(ctx, userID)
	if err != nil {
		t.Fatalf("Calendars: %v", err)
	}
	if len(calendars) != 1 || calendars[0].ID != calendarID || calendars[0].Color != "#2563eb" ||
		calendars[0].TimeZone != "Europe/Berlin" || calendars[0].SortOrder != 3 || !calendars[0].Visible {
		t.Fatalf("Calendars = %+v, want the fixture row whole", calendars)
	}

	// The port writes no change log of its own, so the honest state is 0.
	if sequence, err := s.CalendarState(ctx, userID); err != nil || sequence != 0 {
		t.Fatalf("CalendarState = %d, %v; want 0", sequence, err)
	}

	inside := insertStoreEvent(t, s, userID, calendarID, storeEvent{
		uid: "inside@plmail.test", title: "Kickoff",
		start:      time.Date(2026, time.March, 10, 9, 0, 0, 0, time.UTC),
		end:        time.Date(2026, time.March, 10, 10, 0, 0, 0, time.UTC),
		jscalendar: `{"uid":"inside@plmail.test","title":"Kickoff"}`,
	})
	outside := insertStoreEvent(t, s, userID, calendarID, storeEvent{
		uid: "outside@plmail.test", title: "Later",
		start:      time.Date(2026, time.April, 10, 9, 0, 0, 0, time.UTC),
		end:        time.Date(2026, time.April, 10, 10, 0, 0, 0, time.UTC),
		jscalendar: `{}`,
	})

	window := func(title string) CalendarWindowQuery {
		return CalendarWindowQuery{
			UserID: userID,
			From:   time.Date(2026, time.February, 28, 0, 0, 0, 0, time.UTC),
			To:     time.Date(2026, time.April, 2, 0, 0, 0, 0, time.UTC),
			Title:  title,
		}
	}

	rows, err := s.CalendarEventsInWindow(ctx, window(""))
	if err != nil {
		t.Fatalf("CalendarEventsInWindow: %v", err)
	}
	if len(rows) != 1 || rows[0].ID != inside {
		t.Fatalf("window rows = %+v, want only the March event", rows)
	}
	// The row carries the instant and the zone beside it, which is what the
	// reference stores (CalendarEvent.php:41-45).
	if rows[0].TimeZone != "Europe/Berlin" || !rows[0].StartsAt.Equal(time.Date(2026, time.March, 10, 9, 0, 0, 0, time.UTC)) {
		t.Fatalf("row = %+v, want the stored wall clock and zone", rows[0])
	}
	if len(rows[0].JSCalendar) == 0 {
		t.Error("the stored object did not travel with the row")
	}

	// The prefilter takes a calendar subset, and an empty one is what "no calendar
	// selected" means to the month view.
	subset := window("")
	subset.CalendarIDs = []int32{calendarID}
	if rows, err := s.CalendarEventsInWindow(ctx, subset); err != nil || len(rows) != 1 {
		t.Fatalf("CalendarEventsInWindow over one calendar = %+v, %v; want the one row", rows, err)
	}
	subset.CalendarIDs = []int32{}
	if rows, err := s.CalendarEventsInWindow(ctx, subset); err != nil || len(rows) != 0 {
		t.Fatalf("CalendarEventsInWindow over no calendar = %+v, %v; want none", rows, err)
	}

	// A title filter narrows the same read, and the UID filter names one event.
	if rows, err := s.CalendarEventsInWindow(ctx, window("kick")); err != nil || len(rows) != 1 || rows[0].ID != inside {
		t.Fatalf("title filter = %+v, %v; want the March event", rows, err)
	}
	byUID := CalendarWindowQuery{
		UserID: userID,
		From:   time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC),
		To:     time.Date(2026, time.December, 31, 0, 0, 0, 0, time.UTC),
		UID:    "outside@plmail.test",
	}
	if rows, err := s.CalendarEventsInWindow(ctx, byUID); err != nil || len(rows) != 1 || rows[0].ID != outside {
		t.Fatalf("uid filter = %+v, %v; want the April event", rows, err)
	}

	// A JMAP get names ids, not a window, so a row outside the window still reads.
	named, err := s.CalendarEventsByID(ctx, userID, []int32{outside, inside})
	if err != nil {
		t.Fatalf("CalendarEventsByID: %v", err)
	}
	if len(named) != 2 || named[0].ID != inside || named[1].ID != outside {
		t.Fatalf("CalendarEventsByID = %+v, want both rows by id", named)
	}
	// Another user's id set reads nothing: the query is scoped to the owner.
	otherUser, _, _ := fixtureCalendar(t, s)
	if rows, err := s.CalendarEventsByID(ctx, otherUser, []int32{inside}); err != nil || len(rows) != 0 {
		t.Fatalf("another user read %+v, %v; want none", rows, err)
	}
}

func TestCalendarOccurrencesReadTheStoredExceptions(t *testing.T) {
	s := openTestStore(t)
	ctx := context.Background()
	userID, _, calendarID := fixtureCalendar(t, s)

	start := time.Date(2026, time.March, 2, 9, 0, 0, 0, time.UTC)
	series := insertStoreEvent(t, s, userID, calendarID, storeEvent{
		uid: "exceptions@plmail.test", title: "Review", start: start, end: start.Add(time.Hour),
		recurring: true, jscalendar: `{}`,
	})

	// One instance moved, one cancelled.
	moved, cancelled := start.AddDate(0, 0, 7), start.AddDate(0, 0, 14)
	for _, row := range []struct {
		recurrenceID time.Time
		from, to     time.Time
		override     bool
		cancelled    bool
	}{
		{moved, moved.Add(2 * time.Hour), moved.Add(3 * time.Hour), true, false},
		{cancelled, cancelled, cancelled.Add(time.Hour), false, true},
	} {
		if _, err := s.pool.Exec(ctx, `
			INSERT INTO calendar_event_occurrence
			    (recurrence_id, starts_at, ends_at, is_override, cancelled, event_id, calendar_id, usr_id)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)`,
			row.recurrenceID, row.from, row.to, row.override, row.cancelled,
			series, calendarID, userID); err != nil {
			t.Fatalf("insert occurrence: %v", err)
		}
	}

	from := time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)
	to := time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC)
	rows, err := s.CalendarOccurrences(ctx, []int32{series}, from, to)
	if err != nil {
		t.Fatalf("CalendarOccurrences: %v", err)
	}
	if len(rows) != 2 {
		t.Fatalf("%d occurrence rows, want 2: %+v", len(rows), rows)
	}
	// Ordered by recurrence id, so the moved instance comes first.
	if !rows[0].IsOverride || rows[0].Start.Equal(rows[0].End) || rows[0].EventID != series {
		t.Errorf("first row = %+v, want the override with its own times", rows[0])
	}
	if !rows[1].Cancelled || rows[1].IsOverride {
		t.Errorf("second row = %+v, want the cancellation", rows[1])
	}

	// A window that misses both rows answers nothing: the span test is the filter.
	rows, err = s.CalendarOccurrences(ctx, []int32{series},
		time.Date(2027, time.January, 1, 0, 0, 0, 0, time.UTC),
		time.Date(2027, time.February, 1, 0, 0, 0, 0, time.UTC))
	if err != nil || len(rows) != 0 {
		t.Fatalf("CalendarOccurrences outside the span = %+v, %v; want none", rows, err)
	}
}
