package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/muava12/pl_mail/server/internal/auth"
	"github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/contacts"
)

// The browser's read routes that are not the mail list: the composer's address
// autocomplete and the calendar's month view. Both take a session cookie, never an
// account parameter, and both read the same frozen tables the JMAP methods read.

// handleContactAutocomplete answers GET /api/contacts/autocomplete?q=…
//
// The rows are the addresses the CardDAV importer wrote, ranked in the package
// that owns the ordering rule. The owner comes from the session cookie and not
// from a query parameter: an address book belongs to one person, and a route that
// took an id would let any signed-in person read another's contacts.
func handleContactAutocomplete(reader *contacts.Reader, user auth.User) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		suggestions, err := reader.Suggest(ctx, user.ID, r.URL.Query().Get("q"))
		if err != nil {
			log.Printf("contacts autocomplete: %v", err)
			writeJSON(w, http.StatusServiceUnavailable,
				map[string]string{"error": "The address book is not answering."})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"suggestions": suggestions})
	}
}

// monthOccurrence is one instance as the month grid draws it. Start and End are
// instants; StartDate is the date of the cell the instance sits in, read in the
// viewer's zone, so the grid never has to re-derive a date from an instant.
type monthOccurrence struct {
	EventID      string `json:"eventId"`
	CalendarID   string `json:"calendarId"`
	Title        string `json:"title"`
	Location     string `json:"location,omitempty"`
	Color        string `json:"color"`
	Start        string `json:"start"`
	End          string `json:"end"`
	StartDate    string `json:"startDate"`
	EndDate      string `json:"endDate"`
	AllDay       bool   `json:"allDay"`
	TimeZone     string `json:"timeZone,omitempty"`
	RecurrenceID string `json:"recurrenceId,omitempty"`
}

// monthCalendar is one calendar row the month view can draw.
type monthCalendar struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Color   string `json:"color"`
	Visible bool   `json:"visible"`
}

// handleCalendarMonth answers GET /api/calendar/events with the occurrences of a
// window: ?month=YYYY-MM for the month grid, or ?from=YYYY-MM-DD&to=YYYY-MM-DD
// (both ends drawn) for the week grid. Every rule is expanded server-side.
//
// It exists because the browser holds no app password: the JMAP surface is for
// clients that authenticate, and this view route reads the same frozen tables
// through the same package. It answers one account: the one the session's user
// owns, which the route resolves before it calls this.
func handleCalendarMonth(reader *calendar.Reader, accountID int32) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		zone := r.URL.Query().Get("tz")
		viewer := calendar.LoadLocation(zone)

		window, err := viewWindow(r.URL.Query(), viewer)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": err.Error()})
			return
		}

		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()

		userID, err := reader.UserOfAccount(ctx, accountID)
		if err != nil {
			writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "no account to read a calendar for"})
			return
		}

		calendars, err := reader.Calendars(ctx, userID)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "calendar list unreadable"})
			return
		}

		colors := make(map[int32]string, len(calendars))
		visible := make([]int32, 0, len(calendars))
		list := make([]monthCalendar, 0, len(calendars))
		for _, c := range calendars {
			colors[c.ID] = c.Color
			if c.Visible {
				visible = append(visible, c.ID)
			}
			list = append(list, monthCalendar{
				ID:      strconv.Itoa(int(c.ID)),
				Name:    c.Name,
				Color:   c.Color,
				Visible: c.Visible,
			})
		}

		instances, err := reader.Instances(ctx, calendar.Query{
			UserID:      userID,
			CalendarIDs: visible,
			Window:      window,
		})
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "calendar events unreadable"})
			return
		}

		occurrences := make([]monthOccurrence, 0, len(instances))
		for _, item := range instances {
			start := item.Event.Instant(item.Occurrence.Start)
			end := item.Event.Instant(item.Occurrence.End)

			// An all-day event has no instant: its dates are the wall clock its row
			// stores, and reading them in the viewer's zone would move the event a
			// day for anyone west of the calendar.
			startDate, endDate := start.In(viewer).Format("2006-01-02"), end.In(viewer).Format("2006-01-02")
			if item.Event.AllDay {
				startDate = item.Occurrence.Start.Format("2006-01-02")
				endDate = item.Occurrence.End.Format("2006-01-02")
			}

			occurrences = append(occurrences, monthOccurrence{
				EventID:      strconv.Itoa(int(item.Event.ID)),
				CalendarID:   strconv.Itoa(int(item.Event.CalendarID)),
				Title:        item.Event.Title,
				Location:     item.Event.Location,
				Color:        colors[item.Event.CalendarID],
				Start:        start.UTC().Format(time.RFC3339),
				End:          end.UTC().Format(time.RFC3339),
				StartDate:    startDate,
				EndDate:      endDate,
				AllDay:       item.Event.AllDay,
				TimeZone:     item.Event.TimeZone,
				RecurrenceID: item.Occurrence.RecurrenceID.Format("2006-01-02T15:04:05"),
			})
		}

		writeJSON(w, http.StatusOK, map[string]any{
			"month":       window.From.In(viewer).Format("2006-01"),
			"window":      map[string]string{"from": window.From.UTC().Format(time.RFC3339), "to": window.To.UTC().Format(time.RFC3339)},
			"calendars":   list,
			"occurrences": occurrences,
		})
	}
}

// viewWindow is the window a calendar view asked for: a month, or the run of days
// a week grid holds. `from`/`to` win, because a week is not a calendar month.
func viewWindow(query url.Values, viewer *time.Location) (calendar.Window, error) {
	if from, to := query.Get("from"), query.Get("to"); from != "" || to != "" {
		if from == "" || to == "" {
			return calendar.Window{}, fmt.Errorf("calendar: from and to go together")
		}
		return calendar.ParseSpan(from, to, query.Get("tz"))
	}
	month := query.Get("month")
	if month == "" {
		month = time.Now().In(viewer).Format("2006-01")
	}
	return calendar.ParseMonth(month, query.Get("tz"))
}
