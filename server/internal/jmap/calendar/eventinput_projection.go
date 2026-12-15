package calendar

import (
	cal "github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/store"
	"time"
)

// The keys a write decides for itself. Everything else in a stored object — a
// keyword, a participant list, a rule this server keeps verbatim — is carried
// across an edit untouched (CalendarEventWriter::DERIVED_KEYS).
var derivedKeys = map[string]bool{
	"@type": true, "uid": true, "title": true, "start": true, "duration": true,
	"status": true, "privacy": true, "timeZone": true, "showWithoutTime": true,
	"description": true, "locations": true, "recurrenceRules": true,
	"recurrenceOverrides": true, "participants": true, "alerts": true, "color": true,
}

// canonicalEvent builds the object a row is stored with, from the columns it
// projects: the same object the reference writes (CalendarEventWriter::toJsCalendar),
// so an event written here reads the same there.
//
// base is the stored object an edit is made to, and contributes everything this
// write does not decide. nil for a create.
func canonicalEvent(in store.CalendarEventWrite, wall time.Time, rule map[string]any,
	alerts map[string]any, description string, color string, base map[string]any) map[string]any {

	object := make(map[string]any, len(base)+12)
	for key, value := range base {
		if !derivedKeys[key] {
			object[key] = value
		}
	}

	object["@type"] = "Event"
	object["uid"] = in.UID
	object["title"] = in.Title
	object["status"] = in.Status
	object["privacy"] = in.Privacy

	if in.AllDay {
		object["start"] = wall.Format(localDate)
		object["showWithoutTime"] = true
		delete(object, "timeZone")
	} else {
		object["start"] = wall.Format(localDateTime)
		if in.TimeZone != "" {
			object["timeZone"] = in.TimeZone
		} else {
			delete(object, "timeZone")
		}
	}
	object["duration"] = isoDuration(in.EndsAt.Sub(in.StartsAt), in.AllDay)

	if description != "" {
		object["description"] = description
	} else {
		delete(object, "description")
	}
	if in.Location != "" {
		object["locations"] = map[string]any{
			"1": map[string]any{"@type": "Location", "name": in.Location},
		}
	} else {
		delete(object, "locations")
	}
	if rule != nil {
		object["recurrenceRules"] = []any{rule}
	} else {
		delete(object, "recurrenceRules")
	}
	if len(alerts) > 0 {
		object["alerts"] = alerts
	} else {
		delete(object, "alerts")
	}
	if color != "" {
		object["color"] = color
	} else {
		delete(object, "color")
	}
	return object
}

// newUID mints the identity every other calendar matches this event on. The domain
// is a literal for the reason CalendarEventWriter::newUid gives: a uid must not
// change when the install moves to another hostname.
func newUID(seed string) string {
	return seed + "@plmail"
}

// wallClockOf reads the wall clock an event is stored as, in its own zone. The
// columns hold the instant, so this is the inverse of that conversion and the only
// place it happens on the way in.
func wallClockOf(e cal.Event) (time.Time, string) {
	zone := e.TimeZone
	return e.StartsAt.In(cal.LoadLocation(zone)), zone
}
