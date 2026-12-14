package calendar

import (
	"testing"
	"time"
)

// day is a wall clock date and time, the shape every timestamp in this family
// takes.
func day(year int, month time.Month, date, hour, minute int) time.Time {
	return time.Date(year, month, date, hour, minute, 0, 0, time.UTC)
}

func window(t *testing.T, from, to time.Time) Window {
	t.Helper()
	return Window{From: from, To: to}
}

// event is a fixture in UTC: the wall clock and the instant are the same, so a
// failing assertion is about the rule and not about a zone.
func event(start time.Time, length time.Duration, rules ...RecurrenceRule) Event {
	return Event{
		ID:         1,
		CalendarID: 2,
		UID:        "fixture@plmail.test",
		StartsAt:   start,
		EndsAt:     start.Add(length),
		Recurring:  len(rules) > 0,
		Rules:      rules,
		Status:     "confirmed",
		Privacy:    "public",
		JS:         map[string]any{},
	}
}

func TestExpandSingleEventFallsInAndOutOfWindow(t *testing.T) {
	e := event(day(2026, time.March, 10, 9, 0), time.Hour)

	inside := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0))
	if len(inside) != 1 {
		t.Fatalf("one instance expected, got %d", len(inside))
	}
	if !inside[0].Start.Equal(e.StartsAt) {
		t.Errorf("start = %v, want %v", inside[0].Start, e.StartsAt)
	}

	outside := Expand(e, day(2026, time.April, 1, 0, 0), day(2026, time.May, 1, 0, 0))
	if len(outside) != 0 {
		t.Fatalf("no instance expected in April, got %d", len(outside))
	}
}

// The window is half-open: an event that ends exactly when the window opens is
// not drawn, and one that starts exactly when it closes is not either.
func TestExpandWindowEdgesAreHalfOpen(t *testing.T) {
	endsAtMidnight := event(day(2026, time.February, 28, 23, 0), time.Hour)
	if got := Expand(endsAtMidnight, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0)); len(got) != 0 {
		t.Errorf("event ending at the window edge was drawn: %v", got)
	}

	startsAtMidnight := event(day(2026, time.April, 1, 0, 0), time.Hour)
	if got := Expand(startsAtMidnight, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0)); len(got) != 0 {
		t.Errorf("event starting at the closing edge was drawn: %v", got)
	}

	// An event spanning the window start is drawn: it ends after the window opens.
	spanning := event(day(2026, time.February, 28, 22, 0), 4*time.Hour)
	if got := Expand(spanning, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0)); len(got) != 1 {
		t.Errorf("event overlapping the window start: got %d instances, want 1", len(got))
	}
}

func TestExpandWeeklyWithCount(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour, RecurrenceRule{Frequency: "weekly", Count: 3})
	got := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0))

	want := []time.Time{
		day(2026, time.March, 2, 9, 0),
		day(2026, time.March, 9, 9, 0),
		day(2026, time.March, 16, 9, 0),
	}
	if len(got) != len(want) {
		t.Fatalf("%d instances, want %d: %v", len(got), len(want), recurIDs(got))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i]) {
			t.Errorf("instance %d start = %v, want %v", i, got[i].Start, want[i])
		}
	}
}

// A count is a limit on the rule, not on the window: the third instance of a rule
// that started in January is still the third instance in March.
func TestExpandCountCountsFromTheStartNotTheWindow(t *testing.T) {
	e := event(day(2026, time.January, 5, 9, 0), time.Hour, RecurrenceRule{Frequency: "weekly", Count: 3})
	if got := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0)); len(got) != 0 {
		t.Fatalf("rule of 3 instances from January reached March: %v", recurIDs(got))
	}
}

func TestExpandMonthlyNthWeekday(t *testing.T) {
	// First Monday of every month, the shape a standup takes.
	e := event(day(2026, time.March, 2, 10, 0), 30*time.Minute, RecurrenceRule{
		Frequency: "monthly",
		ByDay:     []NDay{{Day: "mo", Offset: 1}},
	})
	got := Expand(e, day(2026, time.February, 1, 0, 0), day(2026, time.May, 1, 0, 0))

	want := []time.Time{
		day(2026, time.March, 2, 10, 0),
		day(2026, time.April, 6, 10, 0),
	}
	if len(got) != len(want) {
		t.Fatalf("%d instances, want %d: %v", len(got), len(want), recurIDs(got))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i]) {
			t.Errorf("instance %d start = %v, want %v", i, got[i].Start, want[i])
		}
	}
}

// A monthly rule on the 31st skips the months that have no 31st, and must not walk
// forever through them.
func TestExpandMonthlyShortMonths(t *testing.T) {
	e := event(day(2026, time.January, 31, 18, 0), time.Hour, RecurrenceRule{Frequency: "monthly", Count: 4})
	got := Expand(e, day(2026, time.January, 1, 0, 0), day(2027, time.January, 1, 0, 0))

	want := []time.Time{
		day(2026, time.January, 31, 18, 0),
		day(2026, time.March, 31, 18, 0),
		day(2026, time.May, 31, 18, 0),
		day(2026, time.July, 31, 18, 0),
	}
	if len(got) != len(want) {
		t.Fatalf("%d instances, want %d: %v", len(got), len(want), recurIDs(got))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i]) {
			t.Errorf("instance %d start = %v, want %v", i, got[i].Start, want[i])
		}
	}
}

func TestExpandYearlyBirthday(t *testing.T) {
	e := event(day(2026, time.November, 3, 8, 0), time.Hour, RecurrenceRule{
		Frequency:  "yearly",
		ByMonth:    []string{"11"},
		ByMonthDay: []int{3},
	})
	got := Expand(e, day(2026, time.January, 1, 0, 0), day(2028, time.January, 1, 0, 0))

	want := []time.Time{day(2026, time.November, 3, 8, 0), day(2027, time.November, 3, 8, 0)}
	if len(got) != len(want) {
		t.Fatalf("%d instances, want %d: %v", len(got), len(want), recurIDs(got))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i]) {
			t.Errorf("instance %d start = %v, want %v", i, got[i].Start, want[i])
		}
	}
}

// until stops the rule. The column's own recurrence_until does the same, which is
// the bound the sync slice writes when it truncates a rule.
func TestExpandUntilBounds(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour, RecurrenceRule{Frequency: "weekly", Until: "2026-03-16T09:00:00Z"})
	got := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0))
	if len(got) != 3 {
		t.Fatalf("%d instances, want 3: %v", len(got), recurIDs(got))
	}

	// The column is inclusive of the last instance's start, the way RRULE's UNTIL
	// is: a rule truncated at 09:00 still draws the 09:00 instance.
	truncated := day(2026, time.March, 9, 9, 0)
	e.RecurUntil = &truncated
	got = Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0))
	if len(got) != 2 {
		t.Fatalf("%d instances after the column's until, want 2: %v", len(got), recurIDs(got))
	}
}

// A moved instance keeps its recurrence id and reports its new time: that is what
// the recurrenceOverrides map is for.
func TestExpandAppliesMovedOverride(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour, RecurrenceRule{Frequency: "weekly", Count: 2})
	e.Overrides = map[string]map[string]any{
		"2026-03-09T09:00:00": {"start": "2026-03-10T14:00:00"},
	}

	got := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0))
	if len(got) != 2 {
		t.Fatalf("%d instances, want 2: %v", len(got), recurIDs(got))
	}
	if !got[1].RecurrenceID.Equal(day(2026, time.March, 9, 9, 0)) {
		t.Errorf("recurrence id = %v, want 2026-03-09 09:00", got[1].RecurrenceID)
	}
	if !got[1].Start.Equal(day(2026, time.March, 10, 14, 0)) {
		t.Errorf("moved start = %v, want 2026-03-10 14:00", got[1].Start)
	}
}

// A cancelled instance is reported, not silently dropped: JMAP clients show a
// cancelled occurrence struck through, and the month view filters it out itself.
func TestExpandReportsCancelledOverride(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour, RecurrenceRule{Frequency: "weekly", Count: 2})
	e.Overrides = map[string]map[string]any{
		"2026-03-09T09:00:00": {"status": "cancelled"},
	}
	got := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0))
	if len(got) != 2 {
		t.Fatalf("%d instances, want 2", len(got))
	}
	if !got[1].Cancelled {
		t.Errorf("second instance not marked cancelled")
	}
}

// The stored occurrence rows are the exceptions a rule cannot express. A row
// matched by recurrence_id replaces the generated instance's times.
func TestApplyRowsOverridesAndCancels(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour, RecurrenceRule{Frequency: "weekly", Count: 3})
	from, to := day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0)

	rows := []Occurrence{
		{EventID: 1, CalendarID: 2, RecurrenceID: day(2026, time.March, 9, 9, 0),
			Start: day(2026, time.March, 9, 11, 0), End: day(2026, time.March, 9, 12, 0), IsOverride: true},
		{EventID: 1, CalendarID: 2, RecurrenceID: day(2026, time.March, 16, 9, 0),
			Start: day(2026, time.March, 16, 9, 0), End: day(2026, time.March, 16, 10, 0), Cancelled: true},
	}

	got := ApplyRows(Expand(e, from, to), rows, e, from, to)
	if len(got) != 3 {
		t.Fatalf("%d instances, want 3: %v", len(got), recurIDs(got))
	}
	if !got[1].Start.Equal(day(2026, time.March, 9, 11, 0)) || !got[1].IsOverride {
		t.Errorf("override not applied: %v", got[1])
	}
	if !got[2].Cancelled {
		t.Errorf("cancellation not applied: %v", got[2])
	}
}

// A row the rule never generated still reaches the window when its override moves
// it there, and stays out when it does not.
func TestApplyRowsAddsMovedInstanceOnlyInsideWindow(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour, RecurrenceRule{Frequency: "weekly", Count: 1})
	from, to := day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0)

	rows := []Occurrence{
		{EventID: 1, CalendarID: 2, RecurrenceID: day(2026, time.March, 9, 9, 0),
			Start: day(2026, time.April, 15, 9, 0), End: day(2026, time.April, 15, 10, 0), IsOverride: true},
	}
	if got := ApplyRows(Expand(e, from, to), rows, e, from, to); len(got) != 1 {
		t.Fatalf("a row moved into April was drawn in March: %v", recurIDs(got))
	}

	rows[0].Start = day(2026, time.March, 20, 9, 0)
	rows[0].End = day(2026, time.March, 20, 10, 0)
	if got := ApplyRows(Expand(e, from, to), rows, e, from, to); len(got) != 2 {
		t.Fatalf("a row moved into the window was dropped: %v", recurIDs(got))
	}
}

// The wall clock stays put across a DST change: a 09:00 weekly standup is 09:00 in
// March and 09:00 in April, even though the zone's offset changes in between.
func TestExpandHoldsWallClockAcrossDST(t *testing.T) {
	// The column holds the instant, so a 09:00 Berlin start on 23 March (CET) is
	// 08:00 in UTC. The zone beside it is what makes it 09:00 on the wire.
	start := time.Date(2026, time.March, 23, 8, 0, 0, 0, time.UTC)
	e := event(start, time.Hour, RecurrenceRule{Frequency: "weekly", Count: 3})
	e.TimeZone = "Europe/Berlin"

	// The window is in Berlin's own frame, so the comparison exercises the zone.
	from := time.Date(2026, time.March, 1, 0, 0, 0, 0, LoadLocation("Europe/Berlin"))
	to := from.AddDate(0, 2, 0)
	got := Expand(e, from, to)
	if len(got) != 3 {
		t.Fatalf("%d instances, want 3: %v", len(got), recurIDs(got))
	}
	for _, item := range got {
		if item.Start.Hour() != 9 {
			t.Errorf("instance at %v, want 09:00 wall clock", item.Start)
		}
	}
	if got[0].Start.Format(dateFormat) != "2026-03-23" || got[1].Start.Format(dateFormat) != "2026-03-30" {
		t.Errorf("weekly step changed: %v, %v", got[0].Start, got[1].Start)
	}
}

// Several rules on one event are a union, and an instance both rules produce is
// reported once.
func TestExpandUnionsRules(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour,
		RecurrenceRule{Frequency: "weekly", Count: 2, ByDay: []NDay{{Day: "mo"}}},
		RecurrenceRule{Frequency: "weekly", Count: 2, ByDay: []NDay{{Day: "we"}}},
	)
	got := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.March, 20, 0, 0))
	want := []time.Time{
		day(2026, time.March, 2, 9, 0),
		day(2026, time.March, 4, 9, 0),
		day(2026, time.March, 9, 9, 0),
		day(2026, time.March, 11, 9, 0),
	}
	if len(got) != len(want) {
		t.Fatalf("%d instances, want %d: %v", len(got), len(want), recurIDs(got))
	}
	for i := range want {
		if !got[i].Start.Equal(want[i]) {
			t.Errorf("instance %d start = %v, want %v", i, got[i].Start, want[i])
		}
	}
}

// An unknown frequency must not become a repeating event, and must not hang.
func TestExpandUnknownFrequencyYieldsOneInstance(t *testing.T) {
	e := event(day(2026, time.March, 2, 9, 0), time.Hour, RecurrenceRule{Frequency: "fortnightly-ish"})
	got := Expand(e, day(2026, time.March, 1, 0, 0), day(2026, time.April, 1, 0, 0))
	if len(got) != 1 {
		t.Fatalf("%d instances, want 1: %v", len(got), recurIDs(got))
	}
}

func TestFormatDuration(t *testing.T) {
	cases := []struct {
		in     time.Duration
		allDay bool
		want   string
	}{
		{90 * time.Minute, false, "PT1H30M"},
		{time.Hour, false, "PT1H"},
		{45 * time.Second, false, "PT45S"},
		{0, false, "PT0S"},
		{48 * time.Hour, true, "P2D"},
	}
	for _, c := range cases {
		if got := formatDuration(c.in, c.allDay); got != c.want {
			t.Errorf("formatDuration(%v, %v) = %q, want %q", c.in, c.allDay, got, c.want)
		}
	}
}

func TestParseDuration(t *testing.T) {
	cases := []struct {
		in   string
		want time.Duration
	}{
		{"PT1H", time.Hour},
		{"PT1H30M", 90 * time.Minute},
		{"P1D", 24 * time.Hour},
		{"PT45S", 45 * time.Second},
	}
	for _, c := range cases {
		got, err := parseDuration(c.in)
		if err != nil {
			t.Fatalf("parseDuration(%q): %v", c.in, err)
		}
		if got != c.want {
			t.Errorf("parseDuration(%q) = %v, want %v", c.in, got, c.want)
		}
	}
	if _, err := parseDuration("1 hour"); err == nil {
		t.Error("an ISO 8601 parser accepted \"1 hour\"")
	}
}

func recurIDs(occ []Occurrence) []string {
	out := make([]string, 0, len(occ))
	for _, item := range occ {
		out = append(out, item.RecurrenceID.Format(localFormat))
	}
	return out
}
