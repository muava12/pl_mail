package calendar

import (
	"fmt"
	"time"
)

// Window is a half-open span of instants, [From, To). Every query the month view
// makes is a window: JMAP's CalendarEvent/query filter carries the same two
// bounds as "after" and "before".
type Window struct {
	From time.Time
	To   time.Time
}

// MonthWindow is the window covering one month, read in loc. The month view draws
// a local month, so the server must build the window from the same zone the
// client is looking at; a UTC month would drop or add up to a day at the edges.
func MonthWindow(year int, month time.Month, loc *time.Location) Window {
	if loc == nil {
		loc = time.UTC
	}
	from := time.Date(year, month, 1, 0, 0, 0, 0, loc)
	return Window{From: from, To: from.AddDate(0, 1, 0)}
}

// ParseMonth reads the "YYYY-MM" a web request names, plus an optional IANA zone.
// An empty zone means UTC, which is also what an unknown zone falls back to.
func ParseMonth(value, zone string) (Window, error) {
	parsed, err := time.Parse("2006-01", value)
	if err != nil {
		return Window{}, fmt.Errorf("calendar: month must be YYYY-MM, got %q", value)
	}
	return MonthWindow(parsed.Year(), parsed.Month(), LoadLocation(zone)), nil
}

// Contains reports whether an instant falls inside the window the way a month
// grid reads it: an event at exactly midnight belongs to the month that starts
// there.
func (w Window) Contains(t time.Time) bool {
	return !t.Before(w.From) && t.Before(w.To)
}

// Days is the number of days the window covers, which is the number of cells a
// month grid needs. It counts calendar days, not hours: a month containing a DST
// change is still 31 days and only 743 hours.
func (w Window) Days() int {
	days := 0
	for cursor := w.From; cursor.Before(w.To); cursor = cursor.AddDate(0, 0, 1) {
		days++
	}
	return days
}

// SpanWindow is the window covering a week view's days, read in loc. Both ends
// are calendar dates and both are included: a week asks for Monday to Sunday and
// means seven days, so the end is the day after the last one drawn.
func SpanWindow(from, to time.Time, loc *time.Location) Window {
	if loc == nil {
		loc = time.UTC
	}
	start := time.Date(from.Year(), from.Month(), from.Day(), 0, 0, 0, 0, loc)
	end := time.Date(to.Year(), to.Month(), to.Day(), 0, 0, 0, 0, loc).AddDate(0, 0, 1)
	return Window{From: start, To: end}
}

// ParseSpan reads the two "YYYY-MM-DD" dates a week view names, plus an optional
// zone. The month route answers one month; this answers the days a grid holds,
// which is a week on the page and can be any run of days a pane draws.
func ParseSpan(from, to, zone string) (Window, error) {
	start, err := time.Parse("2006-01-02", from)
	if err != nil {
		return Window{}, fmt.Errorf("calendar: from must be YYYY-MM-DD, got %q", from)
	}
	end, err := time.Parse("2006-01-02", to)
	if err != nil {
		return Window{}, fmt.Errorf("calendar: to must be YYYY-MM-DD, got %q", to)
	}
	if end.Before(start) {
		return Window{}, fmt.Errorf("calendar: to comes before from (%s < %s)", to, from)
	}
	window := SpanWindow(start, end, LoadLocation(zone))
	// A grid that asked for a decade would read every rule this account owns, so
	// the span is bounded rather than trusted.
	if window.Days() > 62 {
		return Window{}, fmt.Errorf("calendar: a span covers at most 62 days, got %d", window.Days())
	}
	return window, nil
}
