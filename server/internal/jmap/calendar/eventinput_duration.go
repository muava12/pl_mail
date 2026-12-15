package calendar

import (
	"encoding/json"
	"errors"
	"strconv"
	"strings"
	"time"
)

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

// parseSignedISODuration reads an alarm's offset, which may lead the event (a
// negative duration) rather than follow it.
func parseSignedISODuration(value string) (time.Duration, error) {
	if strings.HasPrefix(value, "-") {
		length, err := parseISODuration(value[1:])
		return -length, err
	}
	return parseISODuration(value)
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
