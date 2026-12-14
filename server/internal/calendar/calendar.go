// Package calendar reads the frozen calendar tables and speaks JSCalendar
// (RFC 8984) at its edge.
//
// Three facts about the frozen schema shape everything here:
//
//   - calendar_event.jscalendar holds the full JSCalendar object. The typed
//     columns beside it (starts_at, ends_at, title, time_zone, is_all_day,
//     is_recurring, recurrence_until) are a projection of that object, made so
//     the rows can be indexed. The projection wins on read: the columns are what
//     the query window is computed from, and a row whose JSON disagrees with its
//     columns would otherwise make the index lie.
//   - Every timestamp column in the family is "timestamp without time zone",
//     which is a wall clock, not an instant. The zone that turns it into an
//     instant lives beside it in time_zone. This package therefore expands
//     recurrences in wall clock (RFC 8984 §4.3.3 does the same: a weekly 09:00
//     stays 09:00 across a DST change) and converts to an instant only to test
//     the window.
//   - calendar_event_occurrence stores the exceptions, not the expansion. A row
//     there is either an override (is_override, moved times) or a cancellation
//     of one recurrence_id. The expansion itself is computed, never stored, so a
//     rule that changes does not leave stale instances behind.
package calendar

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	_ "time/tzdata" // the expansion needs a zone to turn a wall clock into an instant; a scratch container has no zoneinfo
)

// UTC is the JSCalendar wire format for an absolute time: always the Z suffix,
// never an offset (RFC 8984 §1.4.4).
const utcFormat = "2006-01-02T15:04:05Z"

// localFormat is JSCalendar's LocalDateTime: no zone, no offset (RFC 8984 §1.4.4).
const localFormat = "2006-01-02T15:04:05"

// dateFormat is JSCalendar's LocalDate, the start of an all-day event.
const dateFormat = "2006-01-02"

// Event is one calendar_event row, with the projection and the JSON object it
// was built from both available.
type Event struct {
	ID         int32
	CalendarID int32
	UID        string
	Sequence   int
	Title      string
	Location   string
	Status     string
	Privacy    string

	// StartsAt and EndsAt are wall clock in TimeZone, not instants. See the
	// package comment.
	StartsAt time.Time
	EndsAt   time.Time

	// TimeZone is the event's IANA zone. Empty means UTC, which is what the
	// column's NULL means: no zone was recorded, so the wall clock is UTC.
	TimeZone string

	// AllDay says the event has no clock time. JSCalendar calls this
	// showWithoutTime.
	AllDay bool

	Recurring bool
	// RecurUntil is the rule's end, wall clock like StartsAt.
	RecurUntil *time.Time

	// Rules is the JSCalendar recurrenceRules array, decoded. Empty on a
	// recurring row means the rule lives only in the JSON; the expansion then
	// falls back to the JSON value.
	Rules []RecurrenceRule

	// Overrides is the JSCalendar recurrenceOverrides map from the JSON object,
	// keyed by recurrence id. It is applied by the expansion together with the
	// occurrence rows.
	Overrides map[string]map[string]any

	// JS is the stored JSCalendar object, kept so a property this struct does
	// not name (description, locations, links, participants) still reaches the
	// client unchanged.
	JS map[string]any

	UpdatedAt time.Time
}

// Zone resolves the event's zone. A zone the system does not know falls back to
// UTC rather than failing the read: one bad time_zone must not hide a month.
func (e Event) Zone() *time.Location {
	return LoadLocation(e.TimeZone)
}

// LoadLocation resolves an IANA zone, treating "" and an unknown name as UTC.
func LoadLocation(name string) *time.Location {
	if name == "" {
		return time.UTC
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return time.UTC
	}
	return loc
}

// WallStart is the wall clock the stored instant reads as in the event's own zone.
//
// The columns hold the INSTANT and the zone beside it, which is what the reference
// stores (CalendarEvent.php:41-45): 09:00 in Berlin is 07:00 in the column, and the
// zone is what turns it back. An event with no zone is floating and reads as UTC,
// which is the same rule an all-day event's midnight follows.
func (e Event) WallStart() time.Time { return e.StartsAt.In(e.Zone()) }

// Instant reads a wall clock in the event's zone.
func (e Event) Instant(wall time.Time) time.Time {
	return time.Date(wall.Year(), wall.Month(), wall.Day(), wall.Hour(), wall.Minute(), wall.Second(), 0, e.Zone())
}

// Duration is the event's length. An all-day event is a whole number of days; a
// zero-length event is legal in JSCalendar and is left at zero.
func (e Event) Duration() time.Duration { return e.EndsAt.Sub(e.StartsAt) }

// Occurrence is one instance of an event.
//
// RecurrenceID is the wall clock the rule generated, which is the identity of
// the instance in both RFC 8984's recurrenceOverrides and the frozen
// calendar_event_occurrence table. Start and End are that instance's actual
// times, after any override.
type Occurrence struct {
	EventID      int32
	CalendarID   int32
	RecurrenceID time.Time
	Start        time.Time
	End          time.Time
	Cancelled    bool
	IsOverride   bool
}

// JSCalendar renders the event as a JSCalendar Event object, with the JMAP
// properties (id, calendarIds) that RFC 8984's JMAP binding adds.
func (e Event) JSCalendar() map[string]any {
	obj := make(map[string]any, len(e.JS)+12)
	for key, value := range e.JS {
		obj[key] = value
	}

	obj["@type"] = "Event"
	obj["id"] = strconv.Itoa(int(e.ID))
	obj["uid"] = e.UID
	obj["calendarIds"] = map[string]bool{strconv.Itoa(int(e.CalendarID)): true}
	obj["sequence"] = e.Sequence
	obj["updated"] = e.UpdatedAt.UTC().Format(utcFormat)

	// The projection wins over the JSON copy for every field it carries.
	if e.Title != "" {
		obj["title"] = e.Title
	} else {
		delete(obj, "title")
	}
	if e.Location != "" {
		obj["locations"] = map[string]any{
			"location-1": map[string]any{"@type": "Location", "name": e.Location},
		}
	}
	if e.Status != "" {
		obj["status"] = e.Status
	}
	if e.Privacy != "" {
		obj["privacy"] = e.Privacy
	}

	// The wire carries the wall clock the zone belongs to, never the instant: a
	// client that read 07:00 with a Europe/Berlin beside it would draw the meeting
	// two hours early.
	wall := e.WallStart()

	if e.AllDay {
		obj["start"] = wall.Format(dateFormat)
		obj["showWithoutTime"] = true
		obj["duration"] = formatDuration(e.Duration(), true)
		delete(obj, "timeZone")
	} else {
		obj["start"] = wall.Format(localFormat)
		obj["duration"] = formatDuration(e.Duration(), false)
		if e.TimeZone != "" {
			obj["timeZone"] = e.TimeZone
		} else {
			delete(obj, "timeZone")
		}
	}

	if len(e.Rules) > 0 {
		obj["recurrenceRules"] = e.Rules
	} else {
		delete(obj, "recurrenceRules")
	}
	if len(e.Overrides) > 0 {
		obj["recurrenceOverrides"] = e.Overrides
	} else {
		delete(obj, "recurrenceOverrides")
	}

	return obj
}

// OccurrenceJSCalendar renders one instance: the event object with this
// instance's times and the recurrence id that identifies it.
func (e Event) OccurrenceJSCalendar(occ Occurrence) map[string]any {
	obj := e.JSCalendar()
	obj["recurrenceId"] = occ.RecurrenceID.Format(localFormat)
	if e.AllDay {
		obj["start"] = occ.Start.Format(dateFormat)
		obj["duration"] = formatDuration(occ.End.Sub(occ.Start), true)
	} else {
		obj["start"] = occ.Start.Format(localFormat)
		obj["duration"] = formatDuration(occ.End.Sub(occ.Start), false)
	}
	// The expanded instance answers for itself: repeating the rule would invite a
	// client to expand it a second time.
	delete(obj, "recurrenceRules")
	delete(obj, "recurrenceOverrides")
	if occ.Cancelled {
		obj["status"] = "cancelled"
	}
	return obj
}

// formatDuration writes an RFC 8984 duration from a Go duration. All-day events
// count days (RFC 8984 §4.1.3 refuses clock units there), timed events count
// hours, minutes and seconds.
func formatDuration(d time.Duration, allDay bool) string {
	if allDay {
		days := int(d / (24 * time.Hour))
		if days < 0 {
			days = 0
		}
		return "P" + strconv.Itoa(days) + "D"
	}
	if d < 0 {
		d = 0
	}
	total := int(d / time.Second)
	hours, minutes, seconds := total/3600, (total%3600)/60, total%60
	out := "PT"
	if hours > 0 {
		out += strconv.Itoa(hours) + "H"
	}
	if minutes > 0 {
		out += strconv.Itoa(minutes) + "M"
	}
	if seconds > 0 || (hours == 0 && minutes == 0) {
		out += strconv.Itoa(seconds) + "S"
	}
	return out
}

// decodeRules reads the recurrenceRules array out of the stored object. A rule
// the decoder cannot read is dropped rather than guessed at: expanding a rule the
// server misread would invent instances on a user's calendar.
func decodeRules(js map[string]any) []RecurrenceRule {
	raw, ok := js["recurrenceRules"]
	if !ok {
		return nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	rules := make([]RecurrenceRule, 0, len(list))
	for _, item := range list {
		blob, err := json.Marshal(item)
		if err != nil {
			continue
		}
		var rule RecurrenceRule
		if err := json.Unmarshal(blob, &rule); err != nil || rule.Frequency == "" {
			continue
		}
		rules = append(rules, rule)
	}
	return rules
}

// decodeOverrides reads recurrenceOverrides. Only "@type" is stripped; every
// other key is passed through, because the client is the one that knows which
// patch fields it asked for.
func decodeOverrides(js map[string]any) map[string]map[string]any {
	raw, ok := js["recurrenceOverrides"]
	if !ok {
		return nil
	}
	map0, ok := raw.(map[string]any)
	if !ok {
		return nil
	}
	out := make(map[string]map[string]any, len(map0))
	for key, value := range map0 {
		patch, ok := value.(map[string]any)
		if !ok {
			continue
		}
		copied := make(map[string]any, len(patch))
		for k, v := range patch {
			if k == "@type" {
				continue
			}
			copied[k] = v
		}
		out[key] = copied
	}
	return out
}

// parseWall reads a wall clock string written either as a LocalDateTime or with
// a Z suffix. RFC 8984 writes LocalDateTime for a localized event, and this
// server writes a Z-suffixed instant nowhere in this family; both are accepted so
// a row from the PHP reference reads.
func parseWall(value string) (time.Time, error) {
	for _, layout := range []string{localFormat, utcFormat, "2006-01-02T15:04:05-07:00", dateFormat} {
		if t, err := time.Parse(layout, value); err == nil {
			return t, nil
		}
	}
	return time.Time{}, fmt.Errorf("calendar: cannot read %q as a date or local time", value)
}

// trimZone drops a leading "TZID=" that an older writer may have left in a
// time_zone column, so the value is always a bare IANA name.
func trimZone(name string) string {
	if after, found := strings.CutPrefix(name, "TZID="); found {
		return after
	}
	return name
}
