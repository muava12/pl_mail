import { useCallback, useEffect, useMemo, useState } from 'react'
import { Icons } from './icons'

// One occurrence as GET /api/calendar/events answers it. The server has already
// expanded the event's recurrence rule and converted the times, so the grid places
// an occurrence by startDate and never re-derives a date from an instant.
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

type MonthPayload = {
  month: string
  calendars: MonthCalendar[]
  occurrences: MonthOccurrence[]
}

type Props = {
  /** First month to draw. Defaults to the current month. */
  initial?: Date
}

const WEEKDAYS = ['Mon', 'Tue', 'Wed', 'Thu', 'Fri', 'Sat', 'Sun']

// The viewer's zone, sent to the server so the month it draws is the month the
// user is looking at and not the UTC one.
function viewerZone(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

function monthKey(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}`
}

function dayKey(date: Date): string {
  return `${date.getFullYear()}-${String(date.getMonth() + 1).padStart(2, '0')}-${String(
    date.getDate(),
  ).padStart(2, '0')}`
}

/** Every date an all-day or multi-day occurrence covers, as day keys. */
function coveredDays(occurrence: MonthOccurrence): string[] {
  const days: string[] = []
  const start = new Date(`${occurrence.startDate}T12:00:00`)
  // An all-day event's endDate is the day after it ends, the way a half-open
  // range reads, so the last covered day is the day before.
  const lastCovered = new Date(`${occurrence.endDate}T12:00:00`)
  if (!occurrence.allDay && occurrence.startDate === occurrence.endDate) {
    return [occurrence.startDate]
  }
  lastCovered.setDate(lastCovered.getDate() - 1)
  for (let cursor = new Date(start); cursor <= lastCovered; cursor.setDate(cursor.getDate() + 1)) {
    days.push(dayKey(cursor))
  }
  return days.length > 0 ? days : [occurrence.startDate]
}

function formatTime(iso: string): string {
  const date = new Date(iso)
  if (Number.isNaN(date.getTime())) return ''
  return date.toLocaleTimeString(undefined, { hour: 'numeric', minute: '2-digit' })
}

/** The cells of a month grid that starts on Monday and covers whole weeks. */
function gridDates(month: Date): Date[] {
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

// The month view: one query per month, drawn as a grid of days. It reads
// /api/calendar/events, which expands every rule server-side, so this component
// never repeats a recurrence and never computes a month boundary in UTC.
export function CalendarMonth({ initial }: Props) {
  const [month, setMonth] = useState(() => {
    const base = initial ?? new Date()
    return new Date(base.getFullYear(), base.getMonth(), 1)
  })
  const [payload, setPayload] = useState<MonthPayload | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)

  const zone = useMemo(viewerZone, [])

  const load = useCallback(
    (signal?: AbortSignal) => {
      setLoading(true)
      setError(null)
      const query = `month=${monthKey(month)}&tz=${encodeURIComponent(zone)}`
      fetch(`/api/calendar/events?${query}`, signal ? { signal } : undefined)
        .then(async (response) => {
          if (!response.ok) {
            const body = (await response.json().catch(() => null)) as { error?: string } | null
            throw new Error(body?.error ?? `Request failed (${response.status})`)
          }
          return (await response.json()) as MonthPayload
        })
        .then((data) => {
          setPayload(data)
          setLoading(false)
        })
        .catch((cause: unknown) => {
          if (signal?.aborted) return
          setError(cause instanceof Error ? cause.message : 'Could not read the month')
          setLoading(false)
        })
    },
    [month, zone],
  )

  useEffect(() => {
    const controller = new AbortController()
    load(controller.signal)
    return () => controller.abort()
  }, [load])

  // Occurrences indexed by the days they cover, so a cell is one lookup.
  const byDay = useMemo(() => {
    const map = new Map<string, MonthOccurrence[]>()
    for (const occurrence of payload?.occurrences ?? []) {
      for (const day of coveredDays(occurrence)) {
        map.set(day, [...(map.get(day) ?? []), occurrence])
      }
    }
    for (const list of map.values()) {
      list.sort((a, b) => {
        if (a.allDay !== b.allDay) return a.allDay ? -1 : 1
        return a.start.localeCompare(b.start)
      })
    }
    return map
  }, [payload])

  const cells = useMemo(() => gridDates(month), [month])
  const todayKey = dayKey(new Date())

  const step = (months: number) => {
    setMonth((current) => new Date(current.getFullYear(), current.getMonth() + months, 1))
  }

  const label = month.toLocaleDateString(undefined, { month: 'long', year: 'numeric' })
  const occurrences = payload?.occurrences ?? []

  return (
    <section className="cal-month" aria-label="Calendar month">
      <div className="cal-month-head">
        <button className="icon-btn small" aria-label="Previous month" onClick={() => step(-1)}>
          <Icons.ChevronLeft size={14} />
        </button>
        <h2 className="cal-month-title">{label}</h2>
        <button className="icon-btn small" aria-label="Next month" onClick={() => step(1)}>
          <Icons.ChevronRight size={14} />
        </button>
        <button
          className="chip"
          onClick={() => {
            const now = new Date()
            setMonth(new Date(now.getFullYear(), now.getMonth(), 1))
          }}
        >
          Today
        </button>
        <div className="spacer" />
        {loading ? <span className="cal-status">Loading…</span> : null}
        {(payload?.calendars ?? [])
          .filter((calendar) => calendar.visible)
          .map((calendar) => (
            <span key={calendar.id} className="cal-legend">
              <span className="cal-dot" style={{ background: calendar.color }} aria-hidden="true" />
              {calendar.name}
            </span>
          ))}
      </div>

      {error ? (
        <div className="cal-error" role="alert">
          <p>{error}</p>
          <button className="link-btn" onClick={() => load()}>
            Try again
          </button>
        </div>
      ) : null}

      <div className="cal-weekdays" aria-hidden="true">
        {WEEKDAYS.map((name) => (
          <span key={name}>{name}</span>
        ))}
      </div>

      <div className="cal-grid">
        {cells.map((date) => {
          const key = dayKey(date)
          const inMonth = date.getMonth() === month.getMonth()
          const dayOccurrences = byDay.get(key) ?? []
          const shown = dayOccurrences.slice(0, 3)
          const hidden = dayOccurrences.length - shown.length

          return (
            <div
              key={key}
              className={`cal-cell${inMonth ? '' : ' cal-cell-outside'}${
                key === todayKey ? ' cal-cell-today' : ''
              }`}
            >
              <time className="cal-cell-num" dateTime={key}>
                {date.getDate()}
              </time>
              <ul className="cal-cell-events">
                {shown.map((occurrence) => (
                  <li
                    key={`${occurrence.eventId}-${occurrence.recurrenceId ?? occurrence.start}`}
                    className="cal-event"
                    title={occurrence.location ? `${occurrence.title} · ${occurrence.location}` : occurrence.title}
                  >
                    <span className="cal-dot" style={{ background: occurrence.color }} aria-hidden="true" />
                    <span className="cal-event-time">
                      {occurrence.allDay ? 'All day' : formatTime(occurrence.start)}
                    </span>
                    <span className="cal-event-title">{occurrence.title}</span>
                  </li>
                ))}
                {hidden > 0 ? <li className="cal-more">+{hidden} more</li> : null}
              </ul>
            </div>
          )
        })}
      </div>

      {!loading && !error && occurrences.length === 0 ? (
        <p className="cal-empty">Nothing on the calendar this month.</p>
      ) : null}
    </section>
  )
}
