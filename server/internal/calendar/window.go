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
