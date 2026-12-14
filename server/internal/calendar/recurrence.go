package calendar

import (
	"fmt"
	"sort"
	"strings"
	"time"
)

// RecurrenceRule is one JSCalendar recurrenceRules entry (RFC 8984 §4.3.3). The
// field names are the wire names, so a rule read from the stored object writes
// back out unchanged.
//
// Supported: frequency, interval, count, until, byDay (with nthOfPeriod),
// byMonthDay, byMonth.
// Not supported, and deliberately ignored rather than guessed at: bySetPosition,
// byYearDay, byWeekNo, byHour, byMinute, bySecond, byMonthWeek and byeaster. A
// rule using one of those expands to its base frequency, which is the rule's
// shape minus the part this server cannot compute.
type RecurrenceRule struct {
	Type       string   `json:"@type,omitempty"`
	Frequency  string   `json:"frequency"`
	Interval   int      `json:"interval,omitempty"`
	Count      int      `json:"count,omitempty"`
	Until      string   `json:"until,omitempty"`
	ByDay      []NDay   `json:"byDay,omitempty"`
	ByMonthDay []int    `json:"byMonthDay,omitempty"`
	ByMonth    []string `json:"byMonth,omitempty"`
}

// NDay is one byDay entry: a weekday, and for a monthly or yearly rule the
// instance of it inside the period (RFC 8984 §4.3.3.10, nthOfPeriod).
type NDay struct {
	Type   string `json:"@type,omitempty"`
	Day    string `json:"day"`
	Offset int    `json:"nthOfPeriod,omitempty"`
}

// maxGenerated bounds one event's expansion. A daily rule over a 31-day window
// needs 31 candidates; a horizon-spanning rule with no count and no until needs a
// stop somewhere, and a calendar row is not worth an unbounded loop.
const maxGenerated = 5000

// maxPeriods bounds the empty periods a rule may walk through. A monthly rule on
// byMonthDay 31 hits seven empty months a year, so the walk has to be allowed to
// skip; it must not be allowed to skip forever.
const maxPeriods = 20000

// overrideSlack is how far beyond the window the generator keeps candidate
// instances. An override in calendar_event_occurrence can move an instance by
// hours; a day covers the shifts a calendar UI produces without letting the
// expansion run a whole extra month.
const overrideSlack = 24 * time.Hour

// Expand returns e's occurrences that overlap the window [from, to). from and to
// are instants; the times inside the returned occurrences are wall clock in e's
// zone, which is the identity of an instance everywhere else in this family.
//
// A non-recurring event yields its single instance, so callers never branch.
func Expand(e Event, from, to time.Time) []Occurrence {
	length := e.Duration()
	if length < 0 {
		length = 0
	}

	// The columns hold the instant; every time this function produces is a wall
	// clock in the event's zone, which is what a recurrence rule steps through and
	// what the month draws (Event.WallStart).
	wallStart := e.WallStart()

	if !e.Recurring || len(e.Rules) == 0 {
		end := wallStart.Add(length)
		if !overlaps(e.Instant(wallStart), e.Instant(end), from, to) {
			return nil
		}
		return []Occurrence{{
			EventID:      e.ID,
			CalendarID:   e.CalendarID,
			RecurrenceID: wallStart,
			Start:        wallStart,
			End:          end,
		}}
	}

	seen := make(map[string]bool)
	out := make([]Occurrence, 0, 8)
	stopAt := to.Add(overrideSlack)
	if e.RecurUntil != nil && e.RecurUntil.Before(stopAt) {
		stopAt = *e.RecurUntil
	}

	for _, rule := range e.Rules {
		// A rule's own until is a UTCDateTime while the instances are wall clock;
		// the comparison below is the same conflation the column family makes. It
		// loosens the bound by one zone offset, never tightens it, because the
		// wall clock of a positive-offset zone reads later than its instant.
		ruleStop := stopAt
		if rule.Until != "" {
			if until, err := parseWall(rule.Until); err == nil && until.Before(ruleStop) {
				ruleStop = until.Add(overrideSlack)
			}
		}

		rule.each(wallStart, ruleStop, func(wall time.Time) bool {
			id := wall.Format(localFormat)
			if seen[id] {
				return true
			}
			seen[id] = true

			start, end, cancelled := e.applyOverride(wall, length)
			if !overlaps(e.Instant(start), e.Instant(end), from, to) {
				return true
			}
			out = append(out, Occurrence{
				EventID:      e.ID,
				CalendarID:   e.CalendarID,
				RecurrenceID: wall,
				Start:        start,
				End:          end,
				Cancelled:    cancelled,
			})
			return true
		})
	}

	SortOccurrences(out)
	return out
}

// applyOverride reads this instance's patch out of recurrenceOverrides. RFC 8984
// keys the map by the instance's recurrence id, so a moved instance keeps its
// identity and reports its new times.
func (e Event) applyOverride(wall time.Time, length time.Duration) (time.Time, time.Time, bool) {
	start, end := wall, wall.Add(length)
	patch, ok := e.Overrides[wall.Format(localFormat)]
	if !ok {
		return start, end, false
	}

	if raw, ok := patch["start"].(string); ok {
		if moved, err := parseWall(raw); err == nil {
			start = moved
			end = moved.Add(length)
		}
	}
	if raw, ok := patch["duration"].(string); ok {
		if moved, err := parseDuration(raw); err == nil {
			end = start.Add(moved)
		}
	}
	if status, ok := patch["status"].(string); ok && status == "cancelled" {
		return start, end, true
	}
	return start, end, false
}

// SortOccurrences orders instances the way a month or a list draws them: by
// start, then by the event id so two events at the same minute keep a stable
// order across requests.
func SortOccurrences(occ []Occurrence) {
	sort.SliceStable(occ, func(i, j int) bool {
		if !occ[i].Start.Equal(occ[j].Start) {
			return occ[i].Start.Before(occ[j].Start)
		}
		if occ[i].EventID != occ[j].EventID {
			return occ[i].EventID < occ[j].EventID
		}
		return occ[i].RecurrenceID.Before(occ[j].RecurrenceID)
	})
}

// ApplyRows merges the exceptions stored in calendar_event_occurrence into an
// expansion.
//
// The frozen table holds what a rule cannot express: one instance moved, or one
// instance cancelled. A row's recurrence_id is an INSTANT, like every timestamp in
// this family (RecurrenceMaterialiser.php:289-290 stores it in UTC), so it is read
// back in the event's zone and matched against the wall clock the expansion
// generated: same instant, so the match is an identity and not a guess.
// A row the expansion did not reach is kept only when it is an override that
// still lands inside the window: an instance moved out of the rule's own shape is
// still on the user's month.
func ApplyRows(occ []Occurrence, rows []Occurrence, e Event, from, to time.Time) []Occurrence {
	index := make(map[string]int, len(occ))
	for i, item := range occ {
		index[item.RecurrenceID.Format(localFormat)] = i
	}

	zone := e.Zone()
	for _, row := range rows {
		key := row.RecurrenceID.In(zone).Format(localFormat)
		if i, ok := index[key]; ok {
			occ[i].Cancelled = row.Cancelled
			occ[i].IsOverride = row.IsOverride
			if row.IsOverride {
				occ[i].Start = row.Start.In(zone)
				occ[i].End = row.End.In(zone)
			}
			continue
		}
		if !row.IsOverride || row.Cancelled {
			continue
		}
		if !overlaps(row.Start, row.End, from, to) {
			continue
		}
		row.Start, row.End = row.Start.In(zone), row.End.In(zone)
		occ = append(occ, row)
	}

	SortOccurrences(occ)
	return occ
}

// overlaps is the window test: an instance is in the month when it ends after the
// window opens and starts before it closes. A half-open window, so an event that
// ends exactly at midnight is not drawn twice.
func overlaps(start, end, from, to time.Time) bool {
	return end.After(from) && start.Before(to)
}

// each walks the rule from start, emitting wall-clock instances in order, and
// stops once a candidate passes stopAt. It is the only place a frequency is
// interpreted.
func (r RecurrenceRule) each(start, stopAt time.Time, emit func(time.Time) bool) {
	freq := strings.ToLower(r.Frequency)
	interval := r.Interval
	if interval <= 0 {
		interval = 1
	}

	budget := r.Count
	if budget <= 0 || budget > maxGenerated {
		budget = maxGenerated
	}

	emitted := 0
	for period := 0; period < maxPeriods; period++ {
		base := advance(start, freq, interval, period)
		if base.IsZero() {
			return
		}
		if !stopAt.IsZero() && base.After(stopAt.AddDate(1, 0, 0)) {
			return
		}

		candidates := r.candidatesIn(freq, base, start)
		for _, candidate := range candidates {
			if candidate.Before(start) {
				continue
			}
			if !stopAt.IsZero() && candidate.After(stopAt) {
				return
			}
			if emitted >= budget {
				return
			}
			emitted++
			if !emit(candidate) {
				return
			}
		}

		// A rule whose every period is empty (31 February, an impossible weekday)
		// would otherwise walk the full period budget on every request.
		if len(candidates) == 0 && period > 400 {
			return
		}
	}
}

// advance moves the rule's origin to the first moment of its period-th period.
func advance(start time.Time, freq string, interval, period int) time.Time {
	switch freq {
	case "secondly":
		return start.Add(time.Duration(period*interval) * time.Second)
	case "minutely":
		return start.Add(time.Duration(period*interval) * time.Minute)
	case "hourly":
		return start.Add(time.Duration(period*interval) * time.Hour)
	case "daily":
		return start.AddDate(0, 0, period*interval)
	case "weekly":
		return start.AddDate(0, 0, 7*period*interval)
	case "monthly":
		first := time.Date(start.Year(), start.Month(), 1, start.Hour(), start.Minute(), start.Second(), 0, start.Location())
		return first.AddDate(0, period*interval, 0)
	case "yearly":
		first := time.Date(start.Year(), time.January, 1, start.Hour(), start.Minute(), start.Second(), 0, start.Location())
		return first.AddDate(period*interval, 0, 0)
	default:
		// An unknown frequency expands to the origin alone. A rule this server
		// cannot read must not become a repeating event.
		if period > 0 {
			return time.Time{}
		}
		return start
	}
}

// candidatesIn lists the instances a single period contributes, in ascending
// order. A period with no match contributes none: that is how a monthly rule on
// the 31st skips a short month.
func (r RecurrenceRule) candidatesIn(freq string, base, origin time.Time) []time.Time {
	switch freq {
	case "secondly", "minutely", "hourly":
		return []time.Time{base}
	case "daily":
		if !r.matchesParts(base, origin) {
			return nil
		}
		return []time.Time{base}
	case "weekly":
		// With no byDay the rule means the event's own weekday every interval, so
		// the week contributes one candidate. With byDay it contributes the chosen
		// days of the week that starts on the event's weekday, not on Monday: an
		// interval of 2 must land on the event's week every other week.
		if len(r.ByDay) == 0 && len(r.ByMonthDay) == 0 && len(r.ByMonth) == 0 {
			return []time.Time{base}
		}
		weekStart := base
		out := make([]time.Time, 0, 7)
		for day := 0; day < 7; day++ {
			candidate := weekStart.AddDate(0, 0, day)
			if r.matchesParts(candidate, origin) {
				out = append(out, candidate)
			}
		}
		return out
	case "monthly":
		return r.daysInMonth(base, origin)
	case "yearly":
		months := r.monthsOf(base, origin)
		out := make([]time.Time, 0, len(months))
		for _, month := range months {
			out = append(out, r.daysInMonth(month, origin)...)
		}
		sort.Slice(out, func(i, j int) bool { return out[i].Before(out[j]) })
		return out
	default:
		return []time.Time{base}
	}
}

// monthsOf lists the first day of each month a yearly rule selects.
func (r RecurrenceRule) monthsOf(yearStart, origin time.Time) []time.Time {
	year := yearStart.Year()
	if len(r.ByMonth) == 0 {
		return []time.Time{time.Date(year, origin.Month(), 1, origin.Hour(), origin.Minute(), origin.Second(), 0, origin.Location())}
	}
	out := make([]time.Time, 0, len(r.ByMonth))
	for _, name := range r.ByMonth {
		month, ok := monthOf(name)
		if !ok {
			continue
		}
		out = append(out, time.Date(year, month, 1, origin.Hour(), origin.Minute(), origin.Second(), 0, origin.Location()))
	}
	return out
}

// daysInMonth lists the instances a monthly rule contributes in one month, with
// the origin's clock time.
func (r RecurrenceRule) daysInMonth(monthStart, origin time.Time) []time.Time {
	year, month := monthStart.Year(), monthStart.Month()
	clock := func(day int) time.Time {
		return time.Date(year, month, day, origin.Hour(), origin.Minute(), origin.Second(), 0, origin.Location())
	}
	days := daysIn(year, month)

	if len(r.ByMonthDay) > 0 {
		out := make([]time.Time, 0, len(r.ByMonthDay))
		for _, wanted := range r.ByMonthDay {
			day := wanted
			if day < 0 {
				day = days + 1 + day // -1 is the last day
			}
			if day < 1 || day > days {
				continue
			}
			candidate := clock(day)
			if !r.matchesByDay(candidate, year, month) {
				continue
			}
			out = append(out, candidate)
		}
		return out
	}

	if len(r.ByDay) > 0 {
		out := make([]time.Time, 0, len(r.ByDay))
		for _, entry := range r.ByDay {
			weekday, ok := weekdayOf(entry.Day)
			if !ok {
				continue
			}
			for _, day := range nthWeekdays(year, month, weekday, entry.Offset) {
				out = append(out, clock(day))
			}
		}
		return out
	}

	if origin.Day() > days {
		return nil
	}
	return []time.Time{clock(origin.Day())}
}

// matchesParts applies byMonth, byMonthDay and byDay to a candidate of a daily,
// weekly or yearly rule.
func (r RecurrenceRule) matchesParts(candidate, origin time.Time) bool {
	if len(r.ByMonth) > 0 {
		found := false
		for _, name := range r.ByMonth {
			if month, ok := monthOf(name); ok && month == candidate.Month() {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	if len(r.ByMonthDay) > 0 && !containsDay(r.ByMonthDay, candidate.Day(), daysIn(candidate.Year(), candidate.Month())) {
		return false
	}
	if len(r.ByDay) > 0 && !r.matchesByDay(candidate, 0, 0) {
		return false
	}
	return true
}

// matchesByDay is the byDay test with no period attached: used both for a filter
// on a dated candidate (year and month zero) and as the intersection test inside
// daysInMonth, where the period is the month.
func (r RecurrenceRule) matchesByDay(candidate time.Time, year int, month time.Month) bool {
	if len(r.ByDay) == 0 {
		return true
	}
	for _, entry := range r.ByDay {
		weekday, ok := weekdayOf(entry.Day)
		if !ok || candidate.Weekday() != weekday {
			continue
		}
		if entry.Offset == 0 || year == 0 {
			return true
		}
		for _, day := range nthWeekdays(year, month, weekday, entry.Offset) {
			if day == candidate.Day() {
				return true
			}
		}
		return false
	}
	return false
}

// nthWeekdays lists the day numbers of the offset-th weekday in a month. Offset 0
// means every one of them; a negative offset counts from the end, and the
// fifth Monday of a month that has four is simply absent.
func nthWeekdays(year int, month time.Month, weekday time.Weekday, offset int) []int {
	days := daysIn(year, month)
	all := make([]int, 0, 5)
	for day := 1; day <= days; day++ {
		if time.Date(year, month, day, 0, 0, 0, 0, time.UTC).Weekday() == weekday {
			all = append(all, day)
		}
	}
	switch {
	case offset == 0:
		return all
	case offset > 0:
		if offset > len(all) {
			return nil
		}
		return []int{all[offset-1]}
	default:
		index := len(all) + offset
		if index < 0 || index >= len(all) {
			return nil
		}
		return []int{all[index]}
	}
}

func daysIn(year int, month time.Month) int {
	return time.Date(year, month+1, 0, 0, 0, 0, 0, time.UTC).Day()
}

func containsDay(list []int, day, days int) bool {
	for _, wanted := range list {
		wantedDay := wanted
		if wantedDay < 0 {
			wantedDay = days + 1 + wantedDay
		}
		if wantedDay == day {
			return true
		}
	}
	return false
}

func weekdayOf(name string) (time.Weekday, bool) {
	switch strings.ToLower(name) {
	case "mo":
		return time.Monday, true
	case "tu":
		return time.Tuesday, true
	case "we":
		return time.Wednesday, true
	case "th":
		return time.Thursday, true
	case "fr":
		return time.Friday, true
	case "sa":
		return time.Saturday, true
	case "su":
		return time.Sunday, true
	default:
		return 0, false
	}
}

func monthOf(name string) (time.Month, bool) {
	names := map[string]time.Month{
		"1": time.January, "2": time.February, "3": time.March, "4": time.April,
		"5": time.May, "6": time.June, "7": time.July, "8": time.August,
		"9": time.September, "10": time.October, "11": time.November, "12": time.December,
	}
	month, ok := names[strings.TrimSpace(name)]
	return month, ok
}

// parseDuration reads the ISO 8601 duration JSCalendar writes. Only the day and
// the clock units are read: those are the two forms an event's duration takes.
func parseDuration(value string) (time.Duration, error) {
	if !strings.HasPrefix(value, "P") {
		return 0, fmt.Errorf("calendar: cannot read duration %q", value)
	}
	rest := value[1:]
	negative := false
	if strings.HasPrefix(rest, "-") {
		negative = true
		rest = rest[1:]
	}
	var total time.Duration
	var number int
	seenDigit := false
	for _, char := range rest {
		switch {
		case char >= '0' && char <= '9':
			number = number*10 + int(char-'0')
			seenDigit = true
		case char == 'T':
			seenDigit = false
		case char == 'W':
			total += time.Duration(number) * 7 * 24 * time.Hour
			number, seenDigit = 0, false
		case char == 'D':
			total += time.Duration(number) * 24 * time.Hour
			number, seenDigit = 0, false
		case char == 'H':
			total += time.Duration(number) * time.Hour
			number, seenDigit = 0, false
		case char == 'M':
			total += time.Duration(number) * time.Minute
			number, seenDigit = 0, false
		case char == 'S':
			total += time.Duration(number) * time.Second
			number, seenDigit = 0, false
		default:
			return 0, fmt.Errorf("calendar: cannot read duration %q", value)
		}
	}
	if seenDigit {
		return 0, fmt.Errorf("calendar: cannot read duration %q", value)
	}
	if negative {
		return -total, nil
	}
	return total, nil
}
