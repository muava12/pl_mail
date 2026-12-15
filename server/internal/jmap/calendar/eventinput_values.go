package calendar

import (
	"encoding/json"
	"strconv"
	"strings"
	"time"
)

// startValue is JSCalendar's start: a LocalDateTime for a timed event, a LocalDate
// for an all-day one.
type startValue struct {
	wall     time.Time
	dateOnly bool
}

// zoneValue tells three states apart, which `?? null` would collapse: absent means
// "you decide", and null means floating (RFC 8984 §4.1.2). The difference is the
// whole reason an all-day event does not need a zone.
type zoneValue struct {
	named    bool
	floating bool
	name     string
}

// ruleValue is the recurrence rule: absent, cleared by an explicit null, or one
// rule (RFC 8984 §4.3.3; the frozen schema stores one, in the object's list).
type ruleValue struct {
	named bool
	rule  map[string]any
}

// alertValue is the alarm map (RFC 8984 §4.5.2): absent, cleared, or a map of
// Alert objects.
type alertValue struct {
	named bool
	value map[string]any
}

// calendarIDsOf reads the one calendar an event is in. The draft files an event by
// a map of calendars and the reference stores one, so a map naming two is refused
// rather than silently narrowed (IetfCalendarShape::write).
func calendarIDsOf(raw json.RawMessage) (int32, error) {
	var set map[string]bool
	if json.Unmarshal(raw, &set) != nil {
		return 0, oneProperty("calendarIds", `"calendarIds" must be a map of ids to true.`)
	}
	ids := make([]string, 0, len(set))
	for id, on := range set {
		if on {
			ids = append(ids, id)
		}
	}
	if len(ids) != 1 {
		return 0, oneProperty("calendarIds", `An event is in exactly one calendar here: "calendarIds" must name one.`)
	}
	number, err := strconv.Atoi(ids[0])
	if err != nil {
		return 0, oneProperty("calendarIds", `"calendarIds" is not an id.`)
	}
	return int32(number), nil
}

// requiredString reads a property that must be a non-empty string.
func requiredString(raw json.RawMessage, name string) (*string, error) {
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" {
		return nil, oneProperty(name, `"`+name+`" must be a non-empty string.`)
	}
	return &value, nil
}

// textOrNull reads a property that may be cleared: null and "" both mean the event
// has none (JmapEventWriter::stringOrNull).
func textOrNull(raw json.RawMessage, name string) (*string, error) {
	var value *string
	if json.Unmarshal(raw, &value) != nil {
		return nil, oneProperty(name, `"`+name+`" must be a string or null.`)
	}
	if value == nil {
		empty := ""
		return &empty, nil
	}
	return value, nil
}

// startOf reads JSCalendar's start: a LocalDateTime, or a LocalDate for an all-day
// event. A trailing Z or an offset is refused rather than reinterpreted: it says
// UTC while the zone beside it says Berlin, and guessing which one the client meant
// moves a meeting by hours in silence.
func startOf(raw json.RawMessage) (*startValue, error) {
	var value string
	if json.Unmarshal(raw, &value) != nil || value == "" {
		return nil, oneProperty("start", `"start" must be a JSCalendar LocalDateTime or LocalDate.`)
	}
	if len(value) == len(localDate) {
		wall, err := time.Parse(localDate, value)
		if err != nil {
			return nil, oneProperty("start", `"start" must be a JSCalendar LocalDate (2006-01-02).`)
		}
		return &startValue{wall: wall, dateOnly: true}, nil
	}
	wall, err := time.Parse(localDateTime, value)
	if err != nil {
		return nil, oneProperty("start",
			`"start" must be a JSCalendar LocalDateTime (2006-01-02T15:04:05), with no offset and no trailing Z.`)
	}
	return &startValue{wall: wall}, nil
}

// zoneOf tells an absent zone from a float one.
func zoneOf(raw json.RawMessage) (zoneValue, error) {
	var value *string
	if json.Unmarshal(raw, &value) != nil {
		return zoneValue{}, oneProperty("timeZone", `"timeZone" must be an IANA zone name or null.`)
	}
	if value == nil || *value == "" {
		return zoneValue{named: true, floating: true}, nil
	}
	if _, err := time.LoadLocation(*value); err != nil {
		return zoneValue{}, oneProperty("timeZone",
			`"timeZone" must be an IANA time zone; "`+*value+`" is not one.`)
	}
	return zoneValue{named: true, name: *value}, nil
}

// locationsOf reads the location. The frozen schema projects one name, so a second
// entry or a property beside the name would survive this write and vanish on the
// next one: refused rather than truncated (JmapEventWriter::location).
func locationsOf(raw json.RawMessage) (*string, error) {
	if string(raw) == "null" {
		empty := ""
		return &empty, nil
	}
	var entries map[string]map[string]any
	if json.Unmarshal(raw, &entries) != nil {
		return nil, oneProperty("locations", `"locations" must be a map of Location objects.`)
	}
	if len(entries) == 0 {
		empty := ""
		return &empty, nil
	}
	if len(entries) > 1 {
		return nil, oneProperty("locations",
			`"locations" holds more than one place; only one is stored, so send the one that matters.`)
	}
	for _, entry := range entries {
		for key := range entry {
			if key != "@type" && key != "name" {
				return nil, oneProperty("locations",
					`"locations" carries "`+key+`", which this server does not store and would lose on the next save.`)
			}
		}
		name, _ := entry["name"].(string)
		return &name, nil
	}
	empty := ""
	return &empty, nil
}

// statusOf reads the iCalendar status, which is one of three words.
func statusOf(raw json.RawMessage) (*string, error) {
	var value *string
	if json.Unmarshal(raw, &value) != nil {
		return nil, oneProperty("status", `"status" must be a string.`)
	}
	if value == nil {
		confirmed := "confirmed"
		return &confirmed, nil
	}
	if !statuses[*value] {
		return nil, oneProperty("status", `"status" must be one of: confirmed, tentative, cancelled.`)
	}
	return value, nil
}

// rulesOf reads the recurrence rule: one rule, or none.
func rulesOf(raw json.RawMessage, name string) (ruleValue, error) {
	if string(raw) == "null" {
		return ruleValue{named: true}, nil
	}

	var list []map[string]any
	if strings.HasSuffix(name, "s") {
		if json.Unmarshal(raw, &list) != nil {
			return ruleValue{}, oneProperty(name, `"`+name+`" must be an array of RecurrenceRule objects.`)
		}
	} else {
		var single map[string]any
		if json.Unmarshal(raw, &single) != nil {
			return ruleValue{}, oneProperty(name, `"`+name+`" must be a RecurrenceRule object or null.`)
		}
		list = []map[string]any{single}
	}

	if len(list) == 0 {
		return ruleValue{named: true}, nil
	}
	if len(list) > 1 {
		return ruleValue{}, oneProperty(name, `"`+name+`" holds more than one rule; only one is stored.`)
	}
	rule := list[0]
	frequency, _ := rule["frequency"].(string)
	if frequency == "" {
		return ruleValue{}, oneProperty(name, `"`+name+`" needs a rule with a "frequency".`)
	}
	return ruleValue{named: true, rule: rule}, nil
}

// alertsOf reads the alarms: a map of Alert objects, each with an action and a
// trigger this server can fire (EventAlert::toJsCalendar, AlertReader).
func alertsOf(raw json.RawMessage) (alertValue, error) {
	if string(raw) == "null" {
		return alertValue{named: true}, nil
	}
	var entries map[string]json.RawMessage
	if json.Unmarshal(raw, &entries) != nil {
		return alertValue{}, oneProperty("alerts", `"alerts" must be a map of Alert objects.`)
	}
	if len(entries) > maxAlerts {
		return alertValue{}, oneProperty("alerts", "At most "+strconv.Itoa(maxAlerts)+" alarms are kept.")
	}
	if len(entries) == 0 {
		return alertValue{named: true}, nil
	}

	for key, raw := range entries {
		var alert struct {
			Action  string `json:"action"`
			Trigger struct {
				Type       string `json:"@type"`
				Offset     string `json:"offset"`
				RelativeTo string `json:"relativeTo"`
				When       string `json:"when"`
			} `json:"trigger"`
		}
		if json.Unmarshal(raw, &alert) != nil {
			return alertValue{}, oneProperty("alerts", `"alerts" holds an entry at "`+key+`" that is not an Alert object.`)
		}
		if !alertActions[alert.Action] {
			return alertValue{}, oneProperty("alerts",
				`"alerts" holds an alarm whose "action" must be one of: display, email.`)
		}
		if alert.Trigger.When != "" {
			if _, err := time.Parse(utcDateTime, alert.Trigger.When); err != nil {
				return alertValue{}, oneProperty("alerts",
					`An AbsoluteTrigger needs "when" as a UTCDateTime (2006-01-02T15:04:05Z).`)
			}
			continue
		}
		if alert.Trigger.Offset == "" {
			return alertValue{}, oneProperty("alerts",
				`The alarm at "`+key+`" in "alerts" needs a trigger with an "offset" or a "when".`)
		}
		if _, err := parseSignedISODuration(alert.Trigger.Offset); err != nil {
			return alertValue{}, oneProperty("alerts",
				`"alerts" holds a trigger whose offset "`+alert.Trigger.Offset+`" is not an ISO 8601 duration.`)
		}
		if alert.Trigger.RelativeTo != "" && alert.Trigger.RelativeTo != "start" && alert.Trigger.RelativeTo != "end" {
			return alertValue{}, oneProperty("alerts", `"alerts" holds a "relativeTo" that must be "start" or "end".`)
		}
	}

	// The entries travel as they arrived, minus nothing: a key is what a delivery
	// record names, and re-keying one would fire it a second time.
	value := make(map[string]any, len(entries))
	for key, raw := range entries {
		var entry map[string]any
		_ = json.Unmarshal(raw, &entry)
		value[key] = entry
	}
	return alertValue{named: true, value: value}, nil
}
