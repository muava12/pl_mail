// The month grid's own arithmetic: which days a month covers, which day an
// occurrence belongs to, and how a day's entries are laid out in a cell.
//
// Out of the component rather than inside it because a month grid is date
// arithmetic and interval arithmetic, and both are worth a test that does not need
// a browser (calendarLayout.test.mjs). The server has already expanded every
// recurrence rule and placed each occurrence in the viewer's zone, so nothing here
// derives a date from an instant.

// One occurrence as GET /api/calendar/events answers it.
export type MonthOccurrence = {
  eventId: string
  calendarId: string
  title: string
  location?: string
  color: string
  start: string
  end: string
  startDate: string
  endDate: string
  allDay: boolean
  timeZone?: string
  recurrenceId?: string
}

export type MonthCalendar = {
  id: string
  name: string
  color: string
  visible: boolean
}

/**
 * One row of a day cell: the entries that share the row, and how many lanes the
 * row is drawn in. An entry sits in the lane at its own index, so two meetings at
 * the same hour are two columns rather than two lines of a list.
 */
export type DayRow = {
  lanes: number
  entries: MonthOccurrence[]
}

/** Every date an all-day or multi-day occurrence covers, as day keys. */
export function coveredDays(occurrence: MonthOccurrence): string[] {
  const days: string[] = []
  if (!occurrence.allDay && occurrence.startDate === occurrence.endDate) {
    return [occurrence.startDate]
  }
  const start = new Date(`${occurrence.startDate}T12:00:00`)
  // An all-day event's endDate is the day after it ends, the way a half-open
  // range reads, so the last covered day is the day before it.
  const lastCovered = new Date(`${occurrence.endDate}T12:00:00`)
  lastCovered.setDate(lastCovered.getDate() - 1)
  for (
    let cursor = new Date(start);
    cursor <= lastCovered;
    cursor.setDate(cursor.getDate() + 1)
  ) {
    days.push(dayKey(cursor))
  }
  return days.length > 0 ? days : [occurrence.startDate]
}

/** The entries of one day, arranged as rows, with overlapping ones as lanes. */
export function dayRows(occurrences: MonthOccurrence[]): DayRow[] {
  // All-day bars are full-width rows of their own, above the hours: they say the
  // day is taken, not when.
  const spanning = occurrences.filter((occurrence) => isSpanning(occurrence))
  const timed = occurrences
    .filter((occurrence) => !isSpanning(occurrence))
    .sort((a, b) => ms(a.start) - ms(b.start) || a.eventId.localeCompare(b.eventId))

  const rows: DayRow[] = spanning.map((occurrence) => ({ lanes: 1, entries: [occurrence] }))

  // An unbroken run of overlaps shares one lane count, so the columns line up down
  // the whole run rather than being sized pair by pair
  // (src/Service/Calendar/DayGridLayout.php:36-48).
  let run: MonthOccurrence[] = []
  let laneEnds: number[] = []
  let runEnd = Number.NEGATIVE_INFINITY

  const flush = () => {
    if (run.length === 0) return
    rows.push({ lanes: laneEnds.length, entries: run })
    run = []
    laneEnds = []
    runEnd = Number.NEGATIVE_INFINITY
  }

  for (const occurrence of timed) {
    const start = ms(occurrence.start)
    const end = Math.max(ms(occurrence.end), start)
    if (run.length > 0 && start >= runEnd) flush()

    // The lowest lane whose last entry has ended: an interval graph's greedy
    // colouring, which is the smallest number of lanes that keeps them apart.
    const free = laneEnds.findIndex((laneEnd) => laneEnd <= start)
    if (free === -1) {
      laneEnds.push(end)
    } else {
      laneEnds[free] = Math.max(laneEnds[free] ?? end, end)
    }
    run.push(occurrence)
    runEnd = Math.max(runEnd, end)
  }
  flush()

  return rows
}

/** An occurrence that takes the whole day or several: it is a bar, not a block. */
function isSpanning(occurrence: MonthOccurrence): boolean {
  if (occurrence.allDay) return true
  return occurrence.startDate !== occurrence.endDate
}

/** The instant an RFC 3339 string names, in milliseconds. */
function ms(value: string): number {
  return new Date(value).getTime()
}

export function monthKey(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}`
}

export function dayKey(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(
    date.getDate(),
  ).padStart(2, '0')}`
}

/** The cells of a month grid that starts on Monday and covers whole weeks. */
export function gridDates(month: Date): Date[] {
  const first = new Date(month.getFullYear(), month.getMonth(), 1)
  const offset = (first.getDay() + 6) % 7 // Monday is 0
  const days = new Date(month.getFullYear(), month.getMonth() + 1, 0).getDate()
  const cells = Math.ceil((offset + days) / 7) * 7
  const start = new Date(first)
  start.setDate(start.getDate() - offset)

  return Array.from({ length: cells }, (_, index) => {
    const date = new Date(start)
    date.setDate(start.getDate() + index)
    return date
  })
}

/** The viewer's zone, sent to the server so the month it draws is their month. */
export function viewerZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

export function formatTime(iso: string): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
}
