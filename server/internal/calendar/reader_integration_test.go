//go:build integration

package calendar

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/muava12/pl_mail/server/internal/store"
	"github.com/muava12/pl_mail/server/internal/testdb"
)

// The unit tests above prove the expansion and the window arithmetic. This file
// proves the half they cannot: the SQL against the frozen tables. A wrong join, a
// prefilter that misses a recurring master, or a span test on the wrong column
// only fails here.
//
// Run it with server/scripts/check.sh, which starts a database of its own and
// names it for this package (#178).

// openTestStore is the read path these tests prove: internal/store against the
// frozen tables, with its own pool for the fixtures. A run with no database
// skips the test before it gets here (internal/testdb), so an open that fails is
// a failure.
func openTestStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(context.Background(), testdb.DSN(t))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(st.Close)
	return st
}

// fixture is one user, one account and one calendar in the frozen schema. Cleanup
// deletes the user, which cascades through the family.
func fixture(t *testing.T, pool *pgxpool.Pool) (userID, accountID, calendarID int32) {
	t.Helper()
	ctx := context.Background()
	email := fmt.Sprintf("calendar-test-%d@plmail.test", time.Now().UnixNano())

	if err := pool.QueryRow(ctx, `
		INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
		VALUES ($1, '["ROLE_USER"]'::json, 'x', 'Calendar', 'Test', now(), now())
		RETURNING id`, email).Scan(&userID); err != nil {
		t.Fatalf("insert user: %v", err)
	}
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM "user" WHERE id = $1`, userID)
	})

	if err := pool.QueryRow(ctx, `
		INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
		                     graph_delta_links, incoming_protocol)
		VALUES ($1, 'password', now(), now(), $2, true, '{}', 'imap')
		RETURNING id`, email, userID).Scan(&accountID); err != nil {
		t.Fatalf("insert account: %v", err)
	}

	if err := pool.QueryRow(ctx, `
		INSERT INTO calendar (name, color, time_zone, role, is_visible, created_at, updated_at, usr_id)
		VALUES ('Work', '#2563eb', 'Europe/Berlin', 'custom', true, now(), now(), $1)
		RETURNING id`, userID).Scan(&calendarID); err != nil {
		t.Fatalf("insert calendar: %v", err)
	}
	return userID, accountID, calendarID
}

type seedEvent struct {
	uid        string
	title      string
	start      time.Time
	end        time.Time
	zone       string
	allDay     bool
	recurring  bool
	until      *time.Time
	jscalendar string
}

func insertEvent(t *testing.T, pool *pgxpool.Pool, userID, calendarID int32, seed seedEvent) int32 {
	t.Helper()
	var id int32
	err := pool.QueryRow(context.Background(), `
		INSERT INTO calendar_event (uid, starts_at, ends_at, time_zone, is_all_day, title,
		                            status, privacy, is_recurring, recurrence_until, jscalendar,
		                            created_at, updated_at, calendar_id, usr_id)
		VALUES ($1, $2, $3, $4, $5, $6, 'confirmed', 'public', $7, $8, $9::jsonb,
		        now(), now(), $10, $11)
		RETURNING id`,
		seed.uid, seed.start, seed.end, seed.zone, seed.allDay, seed.title,
		seed.recurring, seed.until, seed.jscalendar, calendarID, userID).Scan(&id)
	if err != nil {
		t.Fatalf("insert event %s: %v", seed.uid, err)
	}
	return id
}

func TestWindowReadAnswersFromTheFrozenTables(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	pool := st.DB()

	userID, accountID, calendarID := fixture(t, pool)
	reader := NewReader(st)

	// The account-to-user hop the JMAP methods depend on.
	gotUser, err := reader.UserOfAccount(ctx, accountID)
	if err != nil || gotUser != userID {
		t.Fatalf("UserOfAccount = %d, %v; want %d", gotUser, err, userID)
	}

	calendars, err := reader.Calendars(ctx, userID)
	if err != nil || len(calendars) != 1 || calendars[0].Color != "#2563eb" {
		t.Fatalf("Calendars = %+v, %v", calendars, err)
	}

	// One plain event inside March, one in April, one all-day, one weekly series
	// whose master starts in January.
	inside := insertEvent(t, pool, userID, calendarID, seedEvent{
		uid: "inside@plmail.test", title: "Kickoff",
		start: time.Date(2026, time.March, 10, 9, 0, 0, 0, time.UTC),
		end:   time.Date(2026, time.March, 10, 10, 0, 0, 0, time.UTC),
		zone:  "Europe/Berlin", jscalendar: `{}`,
	})
	outside := insertEvent(t, pool, userID, calendarID, seedEvent{
		uid: "outside@plmail.test", title: "Later",
		start: time.Date(2026, time.April, 10, 9, 0, 0, 0, time.UTC),
		end:   time.Date(2026, time.April, 10, 10, 0, 0, 0, time.UTC),
		zone:  "Europe/Berlin", jscalendar: `{}`,
	})
	allDay := insertEvent(t, pool, userID, calendarID, seedEvent{
		uid: "allday@plmail.test", title: "Holiday",
		start:  time.Date(2026, time.March, 20, 0, 0, 0, 0, time.UTC),
		end:    time.Date(2026, time.March, 21, 0, 0, 0, 0, time.UTC),
		allDay: true, jscalendar: `{"showWithoutTime":true}`,
	})
	series := insertEvent(t, pool, userID, calendarID, seedEvent{
		uid: "series@plmail.test", title: "Standup",
		start: time.Date(2026, time.January, 5, 9, 0, 0, 0, time.UTC),
		end:   time.Date(2026, time.January, 5, 9, 30, 0, 0, time.UTC),
		zone:  "Europe/Berlin", recurring: true,
		jscalendar: `{"recurrenceRules":[{"@type":"RecurrenceRule","frequency":"weekly"}]}`,
	})

	window := Window{
		From: time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC),
	}

	instances, err := reader.Instances(ctx, Query{UserID: userID, Window: window})
	if err != nil {
		t.Fatalf("Instances: %v", err)
	}

	// The plain March event once, the all-day one once, and the series on every
	// Monday in March. April's event must not appear, and January's masters must
	// not appear as themselves.
	perEvent := map[int32]int{}
	for _, item := range instances {
		perEvent[item.Event.ID]++
	}
	if perEvent[inside] != 1 {
		t.Errorf("the March event appears %d times, want 1", perEvent[inside])
	}
	if perEvent[outside] != 0 {
		t.Errorf("the April event appears %d times inside March", perEvent[outside])
	}
	if perEvent[allDay] != 1 {
		t.Errorf("the all-day event appears %d times, want 1", perEvent[allDay])
	}
	// January 5 is a Monday, so March has the 2nd, 9th, 16th, 23rd and 30th.
	if perEvent[series] != 5 {
		t.Errorf("the weekly series appears %d times in March, want 5", perEvent[series])
	}

	// The ids a JMAP query answers are the events with an instance, deduplicated
	// and ordered by their first instance.
	ids, err := reader.Ids(ctx, Query{UserID: userID, Window: window})
	if err != nil {
		t.Fatalf("Ids: %v", err)
	}
	want := []int32{series, inside, allDay}
	if len(ids) != len(want) {
		t.Fatalf("Ids = %v, want %v", ids, want)
	}
	for i := range want {
		if ids[i] != want[i] {
			t.Fatalf("Ids = %v, want %v", ids, want)
		}
	}

	// A title filter narrows the same read.
	byTitle, err := reader.Ids(ctx, Query{UserID: userID, Window: window, Title: "stand"})
	if err != nil {
		t.Fatalf("Ids with a title filter: %v", err)
	}
	if len(byTitle) != 1 || byTitle[0] != series {
		t.Errorf("title filter ids = %v, want [%d]", byTitle, series)
	}
}

// The occurrence table holds the exceptions. A row there moves or cancels one
// instance and must not duplicate the expansion.
func TestStoredOccurrenceRowsOverrideTheExpansion(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	pool := st.DB()

	userID, _, calendarID := fixture(t, pool)
	reader := NewReader(st)

	// The column holds the instant and the zone beside it: 09:00 in Berlin on
	// 2 March is 08:00 UTC. The override rows hold instants for the same reason
	// (RecurrenceMaterialiser.php:289-290 stores the recurrence id in UTC).
	start := time.Date(2026, time.March, 2, 8, 0, 0, 0, time.UTC)
	series := insertEvent(t, pool, userID, calendarID, seedEvent{
		uid: "exceptions@plmail.test", title: "Review",
		start: start, end: start.Add(time.Hour), zone: "Europe/Berlin",
		recurring:  true,
		jscalendar: `{"recurrenceRules":[{"@type":"RecurrenceRule","frequency":"weekly","count":3}]}`,
	})

	// Instance 2 moved to 11:00, instance 3 cancelled.
	if _, err := pool.Exec(ctx, `
		INSERT INTO calendar_event_occurrence
		    (recurrence_id, starts_at, ends_at, is_override, cancelled, event_id, calendar_id, usr_id)
		VALUES ($1, $2, $3, true, false, $4, $5, $6)`,
		start.AddDate(0, 0, 7), start.AddDate(0, 0, 7).Add(2*time.Hour),
		start.AddDate(0, 0, 7).Add(3*time.Hour), series, calendarID, userID); err != nil {
		t.Fatalf("insert override row: %v", err)
	}
	if _, err := pool.Exec(ctx, `
		INSERT INTO calendar_event_occurrence
		    (recurrence_id, starts_at, ends_at, is_override, cancelled, event_id, calendar_id, usr_id)
		VALUES ($1, $2, $3, false, true, $4, $5, $6)`,
		start.AddDate(0, 0, 14), start.AddDate(0, 0, 14), start.AddDate(0, 0, 14).Add(time.Hour),
		series, calendarID, userID); err != nil {
		t.Fatalf("insert cancellation row: %v", err)
	}

	window := Window{
		From: time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC),
		To:   time.Date(2026, time.April, 1, 0, 0, 0, 0, time.UTC),
	}
	instances, err := reader.Instances(ctx, Query{UserID: userID, Window: window})
	if err != nil {
		t.Fatalf("Instances: %v", err)
	}

	// Three instances, minus the cancelled one: the month draws two.
	if len(instances) != 2 {
		t.Fatalf("%d instances, want 2: %+v", len(instances), instances)
	}
	// The row stores instants, so the moved instance reads 11:00 in its zone (10:00
	// UTC, +1 for CET).
	if got := instances[1].Occurrence.Start.Format(localFormat); got != "2026-03-09T11:00:00" {
		t.Errorf("the moved instance starts at %s, want the override's 11:00", got)
	}
	if !instances[1].Occurrence.IsOverride {
		t.Errorf("the moved instance is not marked as an override")
	}

	// Get reads the master with its rule, whether or not it has instances.
	events, err := reader.Get(ctx, userID, []int32{series})
	if err != nil || len(events) != 1 {
		t.Fatalf("Get = %+v, %v", events, err)
	}
	if len(events[0].Rules) != 1 || events[0].Rules[0].Frequency != "weekly" {
		t.Errorf("the rule did not survive the read: %+v", events[0].Rules)
	}
	obj := events[0].JSCalendar()
	if obj["uid"] != "exceptions@plmail.test" || obj["title"] != "Review" {
		t.Errorf("JSCalendar object = %+v", obj)
	}
	if obj["start"] != "2026-03-02T09:00:00" {
		t.Errorf("start = %v, want the LocalDateTime 2026-03-02T09:00:00", obj["start"])
	}
}

// A state is required on every calendar response. The port writes no change log
// yet, so the honest state is the empty one.
func TestStateIsTheEmptyChangeLog(t *testing.T) {
	ctx := context.Background()
	st := openTestStore(t)
	pool := st.DB()

	userID, _, _ := fixture(t, pool)
	state, err := NewReader(st).State(ctx, userID)
	if err != nil {
		t.Fatalf("State: %v", err)
	}
	if state != "0" {
		t.Errorf("state = %q, want \"0\"", state)
	}
}

// Main states once per package whether this run has a database, instead of every
// test in it failing with a dial error (#178).
func TestMain(m *testing.M) { os.Exit(testdb.Main(m)) }
