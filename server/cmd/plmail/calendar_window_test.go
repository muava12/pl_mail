package main

import (
	"net/url"
	"testing"
	"time"

	"github.com/muava12/pl_mail/server/internal/calendar"
)

// The calendar view answers two shapes of request, and the week grid is the one
// with a time axis: from/to name whole days, so the window it draws ends the day
// after the last one named.
func TestViewWindowReadsTheDaysAWeekGridAsksFor(t *testing.T) {
	viewer := calendar.LoadLocation("Europe/Berlin")

	window, err := viewWindow(url.Values{"from": {"2026-03-23"}, "to": {"2026-03-29"}, "tz": {"Europe/Berlin"}}, viewer)
	if err != nil {
		t.Fatalf("viewWindow: %v", err)
	}
	if got := window.From.Format(time.RFC3339); got != "2026-03-23T00:00:00+01:00" {
		t.Errorf("from = %s, want the Monday", got)
	}
	if got := window.Days(); got != 7 {
		t.Errorf("days = %d, want 7", got)
	}

	// A month still reads as a month when no days are named.
	month, err := viewWindow(url.Values{"month": {"2026-03"}, "tz": {"Europe/Berlin"}}, viewer)
	if err != nil {
		t.Fatalf("viewWindow: %v", err)
	}
	if got := month.Days(); got != 31 {
		t.Errorf("days = %d, want the month's 31", got)
	}
}

func TestViewWindowRefusesHalfASpan(t *testing.T) {
	if _, err := viewWindow(url.Values{"from": {"2026-03-23"}}, time.UTC); err == nil {
		t.Error("a from with no to was accepted")
	}
	if _, err := viewWindow(url.Values{"from": {"2026-03-30"}, "to": {"2026-03-23"}}, time.UTC); err == nil {
		t.Error("a span that ends before it starts was accepted")
	}
}
