import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { Icons } from './icons'
import { CalendarEditor } from './CalendarEditor'
import { draftFromEvent, draftFromOccurrence, type EditorDraft } from './calendarEditor'
import { dayKey, formatTime, viewerZone, type MonthCalendar, type MonthOccurrence } from './calendarLayout'
import {
  HOUR_HEIGHT,
  allDayDays,
  blockKey,
  minuteAt,
  movePatch,
  placeDay,
  resizePatch,
  slotDraft,
  snappedMinutes,
  undoPatch,
  weekDays,
  type Placed,
} from './calendarWeek'

type WeekPayload = {
  calendars: MonthCalendar[]
  occurrences: MonthOccurrence[]
}

type Props = {
  /** A day in the first week drawn. Defaults to today's. */
  initial?: Date
}

const HOURS = Array.from({ length: 24 }, (_, hour) => hour)

/** How far the pointer has to travel before a press becomes a drag. */
const DRAG_THRESHOLD = 4

/** What a press on a block is doing: moving it, or changing its length. */
type Gesture = {
  placed: Placed
  kind: 'move' | 'resize'
  x: number
  y: number
  /** The width of one day column, which is what a horizontal drag divides by. */
  columnWidth: number
  deltaDays: number
  deltaMinutes: number
  moved: boolean
}

// The week grid: the calendar with a time axis, and the surface the write
// gestures live on (#216, #112).
//
// A click on an empty slot opens the editor on a 30 minute event at that slot. A
// drag on a block moves it. A drag on its bottom edge changes how long it lasts.
// Nothing is written while the pointer is down: the preview is drawn here and
// thrown away, and the write happens once on release, so a request that fails
// cannot leave a block standing where the database disagrees with it
// (docs/features/calendar.md, "Dragging and resizing").
//
// The month grid keeps its own click-to-create: it decides a day, and this
// decides a day and an hour.
export function CalendarWeek({ initial }: Props) {
  const [anchor, setAnchor] = useState<Date>(() => initial ?? new Date())
  const [payload, setPayload] = useState<WeekPayload | null>(null)
  const [error, setError] = useState<string | null>(null)
  const [loading, setLoading] = useState(false)
  const [editor, setEditor] = useState<EditorDraft | null>(null)
  const [preview, setPreview] = useState<{ key: string; deltaDays: number; deltaMinutes: number; columnWidth: number } | null>(null)
  const [undo, setUndo] = useState<{ label: string; patch: Record<string, unknown>; eventId: string } | null>(null)
  const gesture = useRef<Gesture | null>(null)
  /** Set when a gesture wrote something, so the release does not also open the form. */
  const suppressClick = useRef(false)

  const zone = useMemo(viewerZone, [])
  const days = useMemo(() => weekDays(anchor), [anchor])

  const load = useCallback(
    (signal?: AbortSignal) => {
      setLoading(true)
      setError(null)
      const query = `from=${days[0]}&to=${days[6]}&tz=${encodeURIComponent(zone)}`
      fetch(`/api/calendar/events?${query}`, signal ? { signal } : undefined)
        .then(async (response) => {
          if (!response.ok) {
            const body = (await response.json().catch(() => null)) as { error?: string } | null
            throw new Error(body?.error ?? `Request failed (${response.status})`)
          }
          return (await response.json()) as WeekPayload
        })
        .then((data) => {
          setPayload(data)
          setLoading(false)
        })
        .catch((cause: unknown) => {
          if (signal?.aborted) return
          setError(cause instanceof Error ? cause.message : 'Could not read the week')
          setLoading(false)
        })
    },
    [days, zone],
  )

  useEffect(() => {
    const controller = new AbortController()
    load(controller.signal)
    return () => controller.abort()
  }, [load])

  const occurrences = payload?.occurrences ?? []

  /** Every day's timed blocks, placed in lanes. */
  const placedByDay = useMemo(() => {
    const map = new Map<string, Placed[]>()
    for (const day of days) map.set(day, placeDay(occurrences, day, zone))
    return map
  }, [days, occurrences, zone])

  /** The all-day chips of every day, above the hours. */
  const allDayByDay = useMemo(() => {
    const map = new Map<string, MonthOccurrence[]>()
    for (const day of days) map.set(day, [])
    for (const occurrence of occurrences) {
      for (const day of allDayDays(occurrence, days)) {
        map.set(day, [...(map.get(day) ?? []), occurrence])
      }
    }
    return map
  }, [days, occurrences])

  const targetCalendar = useMemo(() => {
    const calendars = payload?.calendars ?? []
    return calendars.find((calendar) => calendar.visible) ?? calendars[0]
  }, [payload])

  const step = (weeks: number) => {
    setAnchor((current) => {
      const next = new Date(current.getFullYear(), current.getMonth(), current.getDate() + weeks * 7)
      return next
    })
  }

  /** An empty slot clicked: a new event, 30 minutes from the quarter it names. */
  const createAt = (event: React.MouseEvent<HTMLDivElement>, day: string) => {
    if (targetCalendar === undefined) {
      setError('There is no calendar to write on yet.')
      return
    }
    const box = event.currentTarget.getBoundingClientRect()
    setEditor(slotDraft(day, minuteAt(event.clientY - box.top), zone, targetCalendar.id))
  }

  /** The + in the head: today at the next full hour, or the week's first day. */
  const newEventToday = () => {
    if (targetCalendar === undefined) {
      setError('There is no calendar to write on yet.')
      return
    }
    const now = new Date()
    const day = days.includes(dayKey(now)) ? dayKey(now) : days[0] ?? ''
    const hour = Math.min(now.getHours() + 1, 23)
    setEditor(slotDraft(day, hour * 60, zone, targetCalendar.id))
  }

  /** A block clicked: the event as the server publishes it, then the editor. */
  const openEvent = useCallback(
    async (occurrence: MonthOccurrence) => {
      try {
        const response = await fetch(`/api/calendar/events/${occurrence.eventId}`)
        if (!response.ok) throw new Error('That event could not be opened.')
        setEditor(draftFromEvent((await response.json()) as Record<string, unknown>))
      } catch {
        // The block already carries its title and its times, so the form opens on
        // what the grid drew rather than refusing the edit.
        setEditor(draftFromOccurrence(occurrence, zone))
      }
    },
    [zone],
  )

  /** One patch, sent once, when the pointer is already up. */
  const write = useCallback(
    async (placed: Placed, patch: Record<string, unknown>, kind: 'move' | 'resize') => {
      setError(null)
      try {
        const response = await fetch(`/api/calendar/events/${placed.occurrence.eventId}`, {
          method: 'PUT',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(patch),
        })
        if (!response.ok) {
          const body = (await response.json().catch(() => null)) as { error?: string } | null
          setError(body?.error ?? 'That change did not reach the server, so nothing was written.')
          return
        }
        const back = undoPatch(placed, kind)
        setUndo(back === null ? null : { label: undoLabel(placed, kind), patch: back, eventId: placed.occurrence.eventId })
        load()
      } catch {
        setError('That change did not reach the server, so nothing was written.')
      }
    },
    [load],
  )

  const startGesture = (event: React.PointerEvent<HTMLElement>, placed: Placed, kind: 'move' | 'resize') => {
    if (event.button !== 0) return
    const column = event.currentTarget.closest('.cal-week-col') as HTMLElement | null
    gesture.current = {
      placed,
      kind,
      x: event.clientX,
      y: event.clientY,
      columnWidth: Math.max(column?.getBoundingClientRect().width ?? 1, 1),
      deltaDays: 0,
      deltaMinutes: 0,
      moved: false,
    }
    event.currentTarget.setPointerCapture(event.pointerId)
    event.stopPropagation()
  }

  const moveGesture = (event: React.PointerEvent<HTMLElement>) => {
    const current = gesture.current
    if (current === null) return
    const dx = event.clientX - current.x
    const dy = event.clientY - current.y
    current.moved = current.moved || Math.abs(dx) > DRAG_THRESHOLD || Math.abs(dy) > DRAG_THRESHOLD
    current.deltaDays = current.kind === 'move' ? Math.round(dx / current.columnWidth) : 0
    current.deltaMinutes = snappedMinutes(dy)
    setPreview({
      key: current.placed.key,
      deltaDays: current.deltaDays,
      deltaMinutes: current.deltaMinutes,
      columnWidth: current.columnWidth,
    })
  }

  const endGesture = () => {
    const current = gesture.current
    gesture.current = null
    setPreview(null)
    if (current === null) return
    // A press that did not travel is a click: it opens the form rather than
    // moving a meeting by nothing.
    if (!current.moved) return
    suppressClick.current = true
    const patch =
      current.kind === 'move'
        ? movePatch(current.placed, current.deltaDays, current.deltaMinutes)
        : resizePatch(current.placed, current.deltaMinutes)
    if (patch === null) return
    void write(current.placed, patch, current.kind)
  }

  const revert = async () => {
    if (undo === null) return
    const { patch, eventId } = undo
    setUndo(null)
    try {
      const response = await fetch(`/api/calendar/events/${eventId}`, {
        method: 'PUT',
        headers: { 'Content-Type': 'application/json' },
        body: JSON.stringify(patch),
      })
      if (!response.ok) throw new Error('the undo was refused')
      load()
    } catch {
      setError('That move could not be undone.')
      load()
    }
  }

  const first = days[0] ?? ''
  const last = days[6] ?? ''
  const label = `${shortDay(first)} – ${shortDay(last)}`
  const todayKey = dayKey(new Date())

  return (
    <section className="cal-week" aria-label="Calendar week">
      <div className="cal-month-head">
        <button className="icon-btn small" aria-label="Previous week" onClick={() => step(-1)}>
          <Icons.ChevronLeft size={14} />
        </button>
        <h2 className="cal-month-title">{label}</h2>
        <button className="icon-btn small" aria-label="Next week" onClick={() => step(1)}>
          <Icons.ChevronRight size={14} />
        </button>
        <button className="chip" onClick={() => setAnchor(new Date())}>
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
          onClick={newEventToday}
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

      {undo ? (
        <div className="cal-week-undo" role="status">
          <span>{undo.label}</span>
          <button className="link-btn" onClick={() => void revert()}>
            Undo
          </button>
        </div>
      ) : null}

      <div className="cal-week-days" aria-hidden="true">
        <span className="cal-week-gutter-head" />
        {days.map((day) => (
          <span key={day} className={`cal-week-day${day === todayKey ? ' cal-week-day-today' : ''}`}>
            <span className="cal-week-day-name">{shortWeekday(day)}</span>
            <span className="cal-week-day-num">{Number(day.slice(8, 10))}</span>
          </span>
        ))}
      </div>

      <div className="cal-week-band">
        <span className="cal-week-gutter-head">all-day</span>
        {days.map((day) => (
          <div key={day} className="cal-week-band-cell" data-day={day}>
            {(allDayByDay.get(day) ?? []).map((occurrence) => (
              <button
                key={blockKey(occurrence)}
                type="button"
                className="cal-event cal-event-allday"
                onClick={() => void openEvent(occurrence)}
              >
                <span className="cal-dot" style={{ background: occurrence.color }} aria-hidden="true" />
                <span className="cal-event-title">{occurrence.title}</span>
              </button>
            ))}
          </div>
        ))}
      </div>

      <div className="cal-week-body" style={{ height: `${24 * HOUR_HEIGHT}px` }}>
        <div className="cal-week-gutter">
          {HOURS.map((hour) => (
            <span key={hour} className="cal-week-hour" style={{ height: `${HOUR_HEIGHT}px` }}>
              {String(hour).padStart(2, '0')}:00
            </span>
          ))}
        </div>
        {days.map((day) => (
          <div
            key={day}
            className="cal-week-col"
            data-day={day}
            onClick={(event) => createAt(event, day)}
          >
            {HOURS.map((hour) => (
              <span key={hour} className="cal-week-line" style={{ top: `${hour * HOUR_HEIGHT}px` }} />
            ))}
            {(placedByDay.get(day) ?? []).map((placed) => {
              const moving = preview?.key === placed.key ? preview : null
              const laneWidth = 100 / placed.lanes
              const startMinute = placed.startMinute + (moving?.deltaMinutes ?? 0)
              const endMinute = placed.endMinute + (moving?.deltaMinutes ?? 0)
              const dayShift = moving ? moving.deltaDays * (moving.columnWidth ?? 0) : 0
              return (
                <div
                  key={placed.key}
                  className="cal-week-block"
                  role="button"
                  tabIndex={0}
                  aria-label={`${placed.occurrence.title}, ${formatTime(placed.occurrence.start)}`}
                  data-event={placed.occurrence.eventId}
                  data-start={clockOf(startMinute)}
                  data-end={clockOf(endMinute)}
                  style={{
                    top: `${(startMinute / 60) * HOUR_HEIGHT}px`,
                    height: `${Math.max(((endMinute - startMinute) / 60) * HOUR_HEIGHT, 18)}px`,
                    left: `${placed.lane * laneWidth}%`,
                    width: `${laneWidth}%`,
                    marginLeft: dayShift !== 0 ? `${dayShift}px` : undefined,
                    ['--cal-block' as string]: placed.occurrence.color,
                  } as React.CSSProperties}
                  onPointerDown={(event) => startGesture(event, placed, 'move')}
                  onPointerMove={moveGesture}
                  onPointerUp={endGesture}
                  onPointerCancel={endGesture}
                  onClick={(event) => {
                    event.stopPropagation()
                    if (suppressClick.current) {
                      suppressClick.current = false
                      return
                    }
                    void openEvent(placed.occurrence)
                  }}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' || event.key === ' ') {
                      event.preventDefault()
                      void openEvent(placed.occurrence)
                    }
                  }}
                >
                  <span className="cal-week-block-bar" style={{ background: placed.occurrence.color }} aria-hidden="true" />
                  <span className="cal-event-time">{clockOf(placed.startMinute)}</span>
                  <span className="cal-event-title">{placed.occurrence.title}</span>
                  {/* The bottom strip is the resize handle: a drag on it changes
                      how long the event lasts, and nothing else. */}
                  <span
                    className="cal-week-block-edge"
                    data-handle="resize"
                    aria-hidden="true"
                    onPointerDown={(event) => startGesture(event, placed, 'resize')}
                    onPointerMove={moveGesture}
                    onPointerUp={endGesture}
                    onPointerCancel={endGesture}
                    onClick={(event) => event.stopPropagation()}
                  />
                </div>
              )
            })}
          </div>
        ))}
      </div>

      {!loading && !error && occurrences.length === 0 ? (
        <p className="cal-empty">Nothing on the calendar this week.</p>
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

/** A minute of the day as the "HH:MM" a block draws. */
function clockOf(minute: number): string {
  const hours = Math.floor(minute / 60)
  const minutes = minute % 60
  return `${String(hours).padStart(2, '0')}:${String(minutes).padStart(2, '0')}`
}

/** A day key as the weekday the header shows. */
function shortWeekday(day: string): string {
  return new Date(`${day}T12:00:00`).toLocaleDateString(undefined, { weekday: 'short' })
}

/** A day key as a short date, for the week's own label. */
function shortDay(day: string): string {
  return new Date(`${day}T12:00:00`).toLocaleDateString(undefined, { day: 'numeric', month: 'short' })
}

/** What the undo bar says a gesture did. */
function undoLabel(placed: Placed, kind: 'move' | 'resize'): string {
  const title = placed.occurrence.title
  if (kind === 'resize') return `${title} is a different length now`
  return placed.occurrence.recurrenceId
    ? `Moved ${title} — every occurrence of the series`
    : `Moved ${title}`
}

