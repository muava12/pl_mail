package calendar

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
)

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
