import { useCallback, useEffect, useMemo, useState } from 'react'

import { Icons } from './icons'
import { CalendarEditor } from './CalendarEditor'
import { draftFromEvent, draftFromOccurrence, newDraft, type EditorDraft } from './calendarEditor'
import {
  coveredDays,
  dayKey,
  dayRows,
  gridDates,
  formatTime,
  monthKey,
  viewerZone,
  type DayRow,
  type MonthCalendar,
  type MonthOccurrence,
} from './calendarLayout'

export type { MonthCalendar, MonthOccurrence } from './calendarLayout'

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

/** How many rows a cell draws before it says how many are left. */
const ROWS_PER_CELL = 3

// The month view: one query per month, drawn as a grid of days. It reads
// /api/calendar/events, which expands every rule server-side, so this component
// never repeats a recurrence and never computes a month boundary in UTC.
//
// Two meetings at the same hour are two lanes of one row rather than two rows of
// one list (calendarLayout.ts): stacked, they read as one after the other, which is
// the one thing they are not.
//
// A click on a day opens the editor on that day, and a click on a chip opens it on
// that event; both write through /api/calendar/events, which calls
// CalendarEvent/set inside the server.
export function CalendarMonth({ initial }: Props) {
  const [month, setMonth] = useState(() => {
    const base = initial ?? new Date()
    return new Date(base.getFullYear(), base.getMonth(), 1)
  })
  const [payload, setPayload] = useState<MonthPayload | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const [editor, setEditor] = useState<EditorDraft | null>(null)
  const [opening, setOpening] = useState(false)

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

  // Occurrences indexed by the days they cover, and arranged into rows with lanes:
  // a cell is one lookup, and overlapping entries never share a line.
  const byDay = useMemo(() => {
    const grouped = new Map<string, MonthOccurrence[]>()
    for (const occurrence of payload?.occurrences ?? []) {
      for (const day of coveredDays(occurrence)) {
        grouped.set(day, [...(grouped.get(day) ?? []), occurrence])
      }
    }
    const map = new Map<string, DayRow[]>()
    for (const [day, list] of grouped) {
      map.set(day, dayRows(list))
    }
    return map
  }, [payload])

  const cells = useMemo(() => gridDates(month), [month])
  const todayKey = dayKey(new Date())

  /** The calendar a new event lands on: the first one the legend draws. */
  const targetCalendar = useMemo(() => {
    const calendars = payload?.calendars ?? []
    return calendars.find((calendar) => calendar.visible) ?? calendars[0]
  }, [payload])

  const step = (months: number) => {
    setMonth((current) => new Date(current.getFullYear(), current.getMonth() + months, 1))
  }

  /** An empty day clicked: a new event, one hour long, in the picker's zone. */
  const selectDay = (day: string) => {
    if (targetCalendar === undefined) {
      setError('There is no calendar to write on yet.')
      return
    }
    setEditor(newDraft(day, zone, targetCalendar.id))
  }

  /** A chip clicked: the event as the server publishes it, then the editor. */
  const openEvent = useCallback(
    async (occurrence: MonthOccurrence) => {
      setOpening(true)
      setError(null)
      try {
        const response = await fetch(`/api/calendar/events/${occurrence.eventId}`)
        if (!response.ok) {
          const body = (await response.json().catch(() => null)) as { error?: string } | null
          throw new Error(body?.error ?? 'That event could not be opened.')
        }
        const event = (await response.json()) as Record<string, unknown>
        setEditor(draftFromEvent(event))
      } catch (cause) {
        // An event that cannot be read is not an event that cannot be edited: the
        // chip already says its title, its start and its end, so the form opens on
        // what the month drew.
        setEditor(draftFromOccurrence(occurrence, zone))
        if (cause instanceof Error) setError(cause.message)
      } finally {
        setOpening(false)
      }
    },
    [zone],
  )

  const label = month.toLocaleDateString(undefined, { month: 'long', year: 'numeric' })
  const occurrences = payload?.occurrences ?? []

  return (
    <section className={`cal-month${opening ? ' cal-month-busy' : ''}`} aria-label="Calendar month">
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
        <button
          className="icon-btn small"
          aria-label="New event"
          title="New event"
          onClick={() => selectDay(dayKey(new Date()))}
        >
          <Icons.Plus size={14} />
        </button>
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
          const rows = byDay.get(key) ?? []
          const shown = rows.slice(0, ROWS_PER_CELL)
          const hidden = rows
            .slice(ROWS_PER_CELL)
            .reduce((count, row) => count + row.entries.length, 0)

          return (
            <div
              key={key}
              className={`cal-cell${inMonth ? '' : ' cal-cell-outside'}${
                key === todayKey ? ' cal-cell-today' : ''
              }`}
              // The whole cell is the target for a new event, which is what makes
              // the empty space in a month grid do something.
              onClick={() => selectDay(key)}
            >
              <time className="cal-cell-num" dateTime={key}>
                {date.getDate()}
              </time>
              <ul className="cal-cell-events">
                {shown.map((row) => (
                  <li
                    key={row.entries.map((entry) => `${entry.eventId}-${entry.recurrenceId ?? entry.start}`).join('|')}
                    className="cal-row"
                    style={row.lanes > 1 ? { gridTemplateColumns: `repeat(${row.lanes}, minmax(0, 1fr))` } : undefined}
                    data-lanes={row.lanes}
                  >
                    {row.entries.map((occurrence) => (
                      <button
                        key={`${occurrence.eventId}-${occurrence.recurrenceId ?? occurrence.start}`}
                        type="button"
                        className="cal-event"
                        title={
                          occurrence.location
                            ? `${occurrence.title} · ${occurrence.location}`
                            : occurrence.title
                        }
                        onClick={(event) => {
                          // The cell's own click opens a new event; a chip opens this
                          // one instead.
                          event.stopPropagation()
                          void openEvent(occurrence)
                        }}
                      >
                        <span
                          className="cal-dot"
                          style={{ background: occurrence.color }}
                          aria-hidden="true"
                        />
                        <span className="cal-event-time">
                          {occurrence.allDay ? 'All day' : formatTime(occurrence.start)}
                        </span>
                        <span className="cal-event-title">{occurrence.title}</span>
                      </button>
                    ))}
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

      {editor ? (
        <CalendarEditor
          draft={editor}
          calendarId={targetCalendar?.id ?? ''}
          calendars={payload?.calendars ?? []}
          onClose={() => setEditor(null)}
          onChanged={() => load()}
        />
      ) : null}
    </section>
  )
}
