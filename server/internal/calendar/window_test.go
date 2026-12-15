package calendar

import (
	"testing"
	"time"
)

func TestMonthWindowIsLocalAndHalfOpen(t *testing.T) {
	berlin := LoadLocation("Europe/Berlin")
	w := MonthWindow(2026, time.March, berlin)

	if got := w.From.Format(time.RFC3339); got != "2026-03-01T00:00:00+01:00" {
		t.Errorf("from = %s, want 2026-03-01T00:00:00+01:00", got)
	}
	if got := w.To.Format(time.RFC3339); got != "2026-04-01T00:00:00+02:00" {
		t.Errorf("to = %s, want 2026-04-01T00:00:00+02:00", got)
	}
	// March has 31 days and a DST change: the window is 743 hours wide.
	if got := w.To.Sub(w.From).Hours(); got != 743 {
		t.Errorf("width = %v hours, want 743", got)
	}
	if got := w.Days(); got != 31 {
		t.Errorf("days = %d, want 31", got)
	}
}

// The window a client asks for in its own zone must not be the UTC month: the
// first hours of 1 March belong to March locally and to February in UTC.
func TestMonthWindowKeepsTheLocalMonth(t *testing.T) {
	berlin := LoadLocation("Europe/Berlin")
	w := MonthWindow(2026, time.March, berlin)

	// 1 March 00:30 Berlin is still 28 February in UTC, and is in the window.
	firstLocal := time.Date(2026, time.March, 1, 0, 30, 0, 0, berlin)
	if !w.Contains(firstLocal) {
		t.Errorf("%v is not in the March window", firstLocal)
	}
	utcMonth := MonthWindow(2026, time.March, time.UTC)
	if utcMonth.Contains(firstLocal) {
		t.Errorf("the UTC window drew a local 00:30 that belongs to the previous UTC day")
	}
	if !utcMonth.Contains(firstLocal.Add(time.Hour)) {
		t.Errorf("01:30 Berlin is 00:30 UTC and must be in the UTC March window")
	}
}

func TestWindowContainsEdges(t *testing.T) {
	w := MonthWindow(2026, time.March, time.UTC)
	if !w.Contains(w.From) {
		t.Error("the opening instant is not in the window")
	}
	if w.Contains(w.To) {
		t.Error("the closing instant is in the window; it is half-open")
	}
	if w.Contains(w.From.Add(-time.Second)) {
		t.Error("an instant before the window is in it")
	}
}

func TestWindowDaysCountsCalendarDays(t *testing.T) {
	cases := []struct {
		year  int
		month time.Month
		zone  string
		want  int
	}{
		{2026, time.February, "UTC", 28},
		{2026, time.March, "UTC", 31},
		{2026, time.March, "Europe/Berlin", 31},   // DST on 29 March
		{2026, time.October, "Europe/Berlin", 31}, // DST ends on 25 October
		{2028, time.February, "UTC", 29},
	}
	for _, c := range cases {
		if got := MonthWindow(c.year, c.month, LoadLocation(c.zone)).Days(); got != c.want {
			t.Errorf("%d %s in %s: %d days, want %d", c.year, c.month, c.zone, got, c.want)
		}
	}
}

func TestParseMonth(t *testing.T) {
	w, err := ParseMonth("2026-03", "")
	if err != nil {
		t.Fatalf("ParseMonth: %v", err)
	}
	if !w.From.Equal(time.Date(2026, time.March, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("from = %v, want 2026-03-01T00:00:00Z", w.From)
	}

	// An unknown zone falls back to UTC instead of failing the read.
	if _, err := ParseMonth("2026-03", "Mars/Olympus"); err != nil {
		t.Errorf("an unknown zone failed the parse: %v", err)
	}

	for _, bad := range []string{"", "2026-13", "03-2026", "2026/03", "march"} {
		if _, err := ParseMonth(bad, ""); err == nil {
			t.Errorf("ParseMonth(%q) was accepted", bad)
		}
	}
}

// A read that names a month in the client's zone finds an event that only just
// belongs to it, which is the case the window exists for.
func TestExpandFindsEventAtTheLocalMonthEdge(t *testing.T) {
	berlin := LoadLocation("Europe/Berlin")
	e := Event{
		ID: 1, CalendarID: 2, UID: "edge@plmail.test",
		StartsAt: time.Date(2026, time.March, 1, 1, 0, 0, 0, time.UTC),
		EndsAt:   time.Date(2026, time.March, 1, 2, 0, 0, 0, time.UTC),
		TimeZone: "Europe/Berlin",
		JS:       map[string]any{},
	}
	// 01:00 UTC is 02:00 Berlin on 1 March: inside the local March window.
	if got := Expand(e, MonthWindow(2026, time.March, berlin).From, MonthWindow(2026, time.March, berlin).To); len(got) != 1 {
		t.Fatalf("%d instances in the Berlin March window, want 1", len(got))
	}
	// The same event in a Honolulu March: 01:00 UTC on 1 March is 15:00 on
	// 28 February there, so it belongs to February.
	honolulu := LoadLocation("Pacific/Honolulu")
	if got := Expand(e, MonthWindow(2026, time.March, honolulu).From, MonthWindow(2026, time.March, honolulu).To); len(got) != 0 {
		t.Fatalf("%d instances in the Honolulu March window, want 0", len(got))
	}
}

// A week view asks for seven dates and means seven whole days, so the window ends
// the day after the last one drawn.
func TestSpanWindowCoversEveryDayItNames(t *testing.T) {
	berlin := LoadLocation("Europe/Berlin")
	window, err := ParseSpan("2026-03-23", "2026-03-29", "Europe/Berlin")
	if err != nil {
		t.Fatalf("ParseSpan: %v", err)
	}
	if got := window.From.Format(time.RFC3339); got != "2026-03-23T00:00:00+01:00" {
		t.Errorf("from = %s, want the Monday's midnight", got)
	}
	if got := window.To.Format(time.RFC3339); got != "2026-03-30T00:00:00+02:00" {
		t.Errorf("to = %s, want the Monday after the Sunday", got)
	}
	// That week carries the spring change, so it is 167 hours and still 7 days.
	if got := window.To.Sub(window.From).Hours(); got != 167 {
		t.Errorf("width = %v hours, want 167", got)
	}
	if got := window.Days(); got != 7 {
		t.Errorf("days = %d, want 7", got)
	}
	// An event at 23:30 on the Sunday belongs to the week.
	if !window.Contains(time.Date(2026, time.March, 29, 23, 30, 0, 0, berlin)) {
		t.Error("a late event on the last day is not in the window")
	}
}

func TestParseSpanRefusesWhatItCannotRead(t *testing.T) {
	if _, err := ParseSpan("2026-03-29", "2026-03-23", "UTC"); err == nil {
		t.Error("a span that ends before it starts was accepted")
	}
	if _, err := ParseSpan("23.03.2026", "2026-03-23", "UTC"); err == nil {
		t.Error("a date in another notation was accepted")
	}
	if _, err := ParseSpan("2026-01-01", "2026-12-31", "UTC"); err == nil {
		t.Error("a year-long span was accepted")
	}
}
