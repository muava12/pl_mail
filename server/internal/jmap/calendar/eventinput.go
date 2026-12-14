package calendar

import (
	"encoding/json"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	cal "github.com/muava12/pl_mail/server/internal/calendar"
	"github.com/muava12/pl_mail/server/internal/store"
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

// The properties this server can store: a create and a patch may name these and
// nothing else (JmapEventWriter::WRITABLE, plus the two names the JMAP draft is
// written in beside the reference's own, and the alarms the editor exposes).
var writable = map[string]bool{
	"@type":           true,
	"calendarIds":     true,
	"uid":             true,
	"title":           true,
	"description":     true,
	"start":           true,
	"duration":        true,
	"timeZone":        true,
	"showWithoutTime": true,
	"locations":       true,
	"status":          true,
	"recurrenceRule":  true, // the draft's one rule
	"recurrenceRules": true, // the reference's list of one
	"alerts":          true,
	"color":           true,
}

// serverSet is what the server itself publishes. A client echoes it back without
// meaning anything by it, so it is taken off rather than refused
// (IetfCalendarShape::SERVER_SET).
var serverSet = map[string]bool{
	"id":                     true,
	"created":                true,
	"updated":                true,
	"sequence":               true,
	"isDraft":                true,
	"isOrigin":               true,
	"utcStart":               true,
	"utcEnd":                 true,
	"baseEventId":            true,
	"blobId":                 true,
	"prodId":                 true,
	"isRecurring":            true,
	"kind":                   true,
	"source":                 true,
	"recurrenceId":           true,
	"recurrenceIdTimeZone":   true,
	"plmail.org:isRecurring": true,
}

// unstoredDefaults is what a property means when it is missing. A value equal to
// it says nothing, so it is dropped; any other value is refused by name, because
// there is nowhere to put it and a client cannot discover what it lost
// (IetfCalendarShape::UNSTORED_DEFAULTS).
var unstoredDefaults = map[string]any{
	"privacy":                 "public",
	"freeBusyStatus":          "busy",
	"useDefaultAlerts":        false,
	"priority":                float64(0),
	"excludedRecurrenceRules": nil,
	"participants":            nil,
	"keywords":                nil,
	"virtualLocations":        nil,
	"links":                   nil,
	"categories":              nil,
	"relatedTo":               nil,
	"localizations":           nil,
	"replyTo":                 nil,
	"locale":                  nil,
	"mayInviteSelf":           false,
	"mayInviteOthers":         false,
	"hideAttendees":           false,
	"method":                  nil,
	"recurrenceOverrides":     nil,
}

// statuses is the EventStatus the reference stores (EventStatus.php:17-19).
var statuses = map[string]bool{"confirmed": true, "tentative": true, "cancelled": true}

// alertActions is what an alarm can do (AlertAction.php:24-25). There is no audio
// or procedure case, deliberately: nothing here would play or run one.
var alertActions = map[string]bool{"display": true, "email": true}

// maxAlerts is how many alarms one event may carry (AlertReader::MAX_ALERTS).
const maxAlerts = 10

// maxDuration bounds one event's length. RFC 8984 has no ceiling, and a duration
// the expansion cannot draw as one row is a client error, not a calendar entry
// forty years long.
const maxDuration = 366 * 24 * time.Hour

// JSCalendar's LocalDateTime and LocalDate (RFC 8984 §1.4.4), and the UTC form a
// duration's `until` may arrive in.
const (
	localDateTime = "2006-01-02T15:04:05"
	localDate     = "2006-01-02"
	utcDateTime   = "2006-01-02T15:04:05Z"
)

// setRefusal is one id refused, in the SetError shape a JMAP /set answer carries:
// the type a client switches on, the sentence it shows, and the properties to send
// again (RFC 8621 §5.3, and MethodException's own shape in the reference).
type setRefusal struct {
	Type        string
	Description string
	Properties  []string
}

func (e *setRefusal) Error() string { return e.Description }

func (e *setRefusal) setError() map[string]any {
	out := map[string]any{"type": e.Type, "description": e.Description}
	if len(e.Properties) > 0 {
		out["properties"] = e.Properties
	}
	return out
}

// oneProperty is the common refusal: one property, one sentence.
func oneProperty(name, description string) *setRefusal {
	refusal := &setRefusal{Type: "invalidProperties", Description: description}
	if name != "" {
		refusal.Properties = []string{name}
	}
	return refusal
}

// notFound and forbidden are the two refusals that are about the row rather than
// about a property.
func notFound(description string) *setRefusal {
	return &setRefusal{Type: "notFound", Description: description}
}

func forbidden(description string) *setRefusal {
	return &setRefusal{Type: "forbidden", Description: description}
}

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

// checkVocabulary refuses what this server cannot store: a property with no column
// and no way to survive the next save, and a patch path that names a place inside
// one (JmapEventWriter::assertVocabulary).
func checkVocabulary(fields map[string]json.RawMessage) error {
	unknown := make([]string, 0)
	paths := make([]string, 0)

	for name, raw := range fields {
		if strings.Contains(name, "/") {
			paths = append(paths, strings.SplitN(name, "/", 2)[0])
			continue
		}
		if serverSet[name] {
			continue
		}
		if fallback, ok := unstoredDefaults[name]; ok && !saysSomething(raw, fallback) {
			continue
		}
		if !writable[name] {
			unknown = append(unknown, name)
		}
	}

	if len(paths) > 0 {
		sort.Strings(paths)
		return &setRefusal{
			Type:        "invalidProperties",
			Description: `Patch paths are not supported; send the whole "` + paths[0] + `" property.`,
			Properties:  paths,
		}
	}
	if len(unknown) > 0 {
		sort.Strings(unknown)
		return &setRefusal{
			Type:        "invalidProperties",
			Description: "Not settable on a CalendarEvent: " + strings.Join(unknown, ", ") + ".",
			Properties:  unknown,
		}
	}
	return nil
}

// saysSomething reports whether a value differs from what the property means when
// it is absent. A client that echoes the default is not asking for anything, and
// REFUSING it would reject every read-modify-write a draft client makes.
func saysSomething(raw json.RawMessage, fallback any) bool {
	if len(raw) == 0 {
		return false
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return true
	}
	if value == nil {
		return fallback != nil
	}
	// An empty map or list says nothing when the property means "none" when it is
	// absent, which is what the reference's `[] !== $value` test is for.
	switch empty := value.(type) {
	case map[string]any:
		if len(empty) == 0 && fallback == nil {
			return false
		}
	case []any:
		if len(empty) == 0 && fallback == nil {
			return false
		}
	}
	switch want := fallback.(type) {
	case string:
		got, ok := value.(string)
		return !ok || got != want
	case bool:
		got, ok := value.(bool)
		return !ok || got != want
	case float64:
		got, ok := value.(float64)
		return !ok || got != want
	case nil:
		return true
	}
	return true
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

// durationOf reads JSCalendar's duration (RFC 8984 §1.4.6): days and a time, no
// months and no years, because neither is a fixed number of seconds.
func durationOf(raw json.RawMessage) (*time.Duration, error) {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return nil, oneProperty("duration", `"duration" must be an ISO 8601 duration.`)
	}
	length, err := parseISODuration(value)
	if err != nil {
		return nil, oneProperty("duration", `"`+value+`" is not an ISO 8601 duration.`)
	}
	return &length, nil
}

// parseISODuration reads PnW, PnD and the time part PTnHnMnS. A sign is refused:
// a duration is never negative, and an end before a start is a different mistake
// with a different sentence.
func parseISODuration(value string) (time.Duration, error) {
	if !strings.HasPrefix(value, "P") || len(value) < 2 {
		return 0, errNotDuration
	}
	rest := value[1:]
	var total time.Duration
	var number int
	seen := false
	inTime := false

	for _, r := range rest {
		switch {
		case r >= '0' && r <= '9':
			number = number*10 + int(r-'0')
			seen = true
		case r == 'T':
			if inTime {
				return 0, errNotDuration
			}
			inTime = true
			number = 0
			seen = false
		case r == 'W' && !inTime:
			total += time.Duration(number) * 7 * 24 * time.Hour
			number, seen = 0, false
		case r == 'D' && !inTime:
			total += time.Duration(number) * 24 * time.Hour
			number, seen = 0, false
		case r == 'H' && inTime:
			total += time.Duration(number) * time.Hour
			number, seen = 0, false
		case r == 'M' && inTime:
			total += time.Duration(number) * time.Minute
			number, seen = 0, false
		case r == 'S' && inTime:
			total += time.Duration(number) * time.Second
			number, seen = 0, false
		default:
			return 0, errNotDuration
		}
	}
	if seen {
		return 0, errNotDuration
	}
	if total > maxDuration {
		return 0, errNotDuration
	}
	return total, nil
}

// errNotDuration is what parseISODuration answers, so a caller's own sentence can
// name the value it refused.
var errNotDuration = errors.New("not an ISO 8601 duration")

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

// parseSignedISODuration reads an alarm's offset, which may lead the event (a
// negative duration) rather than follow it.
func parseSignedISODuration(value string) (time.Duration, error) {
	if strings.HasPrefix(value, "-") {
		length, err := parseISODuration(value[1:])
		return -length, err
	}
	return parseISODuration(value)
}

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

// isoDuration writes an RFC 8984 duration from a length, the way
// CalendarEventWriter::isoDuration does: days for an all-day event, hours and
// minutes otherwise.
func isoDuration(d time.Duration, allDay bool) string {
	if d < 0 {
		d = 0
	}
	total := int(d / time.Second)
	days, hours, minutes, seconds := total/86400, (total%86400)/3600, (total%3600)/60, total%60

	out := "P"
	if allDay {
		return out + strconv.Itoa(days) + "D"
	}
	if days > 0 {
		out += strconv.Itoa(days) + "D"
	}
	if hours == 0 && minutes == 0 && seconds == 0 {
		if days > 0 {
			return out
		}
		return "PT0S"
	}
	out += "T"
	if hours > 0 {
		out += strconv.Itoa(hours) + "H"
	}
	if minutes > 0 {
		out += strconv.Itoa(minutes) + "M"
	}
	if seconds > 0 {
		out += strconv.Itoa(seconds) + "S"
	}
	return out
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
