package calendar

import (
	"encoding/json"
	"strings"
	"time"
)

// Reading a JSCalendar object off the wire and deciding what it says about an
// event: the vocabulary, the refusals, and the projection the columns carry.
//
// It follows JmapEventWriter (src/Jmap/Calendar/JmapEventWriter.php) and
// IetfCalendarShape (src/Jmap/Calendar/IetfCalendarShape.php), which are the two
// places the reference decides this, and the reason to follow them is that only
// one of the two shapes can be true: an event written here has to read the same in
// the PHP app, in CalDAV, and in the .ics export.
//
// Three rules it keeps from there:
//
//   - Unknown properties are refused, not dropped. A client whose `participants`
//     were silently discarded would believe it invited somebody.
//   - What the server itself published comes back on every write a client makes
//     after a read: `id`, `updated`, `sequence`, and the properties plMail does
//     not store whose value says nothing (`privacy":"public"`, `links:null`). Those
//     are taken off before the vocabulary is checked; anything else is refused by
//     name.
//   - A property is written whole or not at all. Patch paths (`locations/1/name`)
//     are refused, because the object is rebuilt from its values on every write and
//     a partial merge would disagree with the rebuild the first time a projection
//     changed.

// eventValues is everything a create or a patch said, as it was read. An absent
// property is nil or its `has` flag false, which is what lets one reading serve a
// create (absent means the default) and an update (absent means leave it alone).
type eventValues struct {
	hasCalendar bool
	calendarID  int32

	uid     *string
	title   *string
	descr   *string
	start   *startValue
	length  *time.Duration
	zone    zoneValue
	allDay  *bool
	hasLocs bool
	loc     *string
	status  *string
	rules   ruleValue
	alerts  alertValue
	color   *string
}

// parseEventValue reads one create or patch object into the values it states.
func parseEventValue(raw json.RawMessage) (*eventValues, error) {
	var fields map[string]json.RawMessage
	if len(raw) == 0 || json.Unmarshal(raw, &fields) != nil {
		return nil, oneProperty("", "Each create and each update must be an object.")
	}
	if err := checkVocabulary(fields); err != nil {
		return nil, err
	}

	v := &eventValues{}
	var err error

	if raw, ok := fields["@type"]; ok {
		var kind string
		if json.Unmarshal(raw, &kind) != nil || kind != "Event" {
			return nil, oneProperty("@type", `"@type" must be "Event".`)
		}
	}
	if raw, ok := fields["calendarIds"]; ok {
		if v.calendarID, err = calendarIDsOf(raw); err != nil {
			return nil, err
		}
		v.hasCalendar = true
	}
	if raw, ok := fields["uid"]; ok {
		if v.uid, err = requiredString(raw, "uid"); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["title"]; ok {
		if v.title, err = requiredString(raw, "title"); err != nil {
			return nil, err
		}
		if strings.TrimSpace(*v.title) == "" {
			return nil, oneProperty("title", `"title" must be a non-empty string.`)
		}
	}
	if raw, ok := fields["description"]; ok {
		if v.descr, err = textOrNull(raw, "description"); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["start"]; ok {
		if v.start, err = startOf(raw); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["duration"]; ok {
		if v.length, err = durationOf(raw); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["timeZone"]; ok {
		if v.zone, err = zoneOf(raw); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["showWithoutTime"]; ok {
		var allDay bool
		if json.Unmarshal(raw, &allDay) != nil {
			return nil, oneProperty("showWithoutTime", `"showWithoutTime" must be a boolean.`)
		}
		v.allDay = &allDay
	}
	if raw, ok := fields["locations"]; ok {
		if v.loc, err = locationsOf(raw); err != nil {
			return nil, err
		}
		v.hasLocs = true
	}
	if raw, ok := fields["status"]; ok {
		if v.status, err = statusOf(raw); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["recurrenceRules"]; ok {
		if v.rules, err = rulesOf(raw, "recurrenceRules"); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["recurrenceRule"]; ok {
		if v.rules, err = rulesOf(raw, "recurrenceRule"); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["alerts"]; ok {
		if v.alerts, err = alertsOf(raw); err != nil {
			return nil, err
		}
	}
	if raw, ok := fields["color"]; ok {
		if v.color, err = textOrNull(raw, "color"); err != nil {
			return nil, err
		}
	}
	return v, nil
}
