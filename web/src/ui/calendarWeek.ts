// The week grid's arithmetic: which days a week covers, where a time sits in a
// column, and the patch a drag or a resize sends.
//
// Out of the component for the reason calendarLayout.ts is: a gesture is a
// decision with a right answer, and the answer is worth a test that does not need
// a browser (calendarWeek.test.mjs). The component measures and draws; this
// decides what a measurement means.
//
// Nothing here writes while the pointer is down. A drag is a preview, computed
// from the block's own start, and the write happens once on release: a request
// that fails must not leave a block standing somewhere the database disagrees
// with (docs/features/calendar.md, "Dragging and resizing").

import { newDraftAt, type EditorDraft } from './calendarEditor.ts'
import { dayKey, type MonthOccurrence } from './calendarLayout.ts'

/** What a click on an empty slot makes: 30 minutes, as #112 decided. */
export const SLOT_MINUTES = 30

/** What a drag or a resize snaps to: 15 minutes, as #112 decided. */
export const SNAP_MINUTES = 15

/** How tall one hour of the grid is, in CSS pixels. */
export const HOUR_HEIGHT = 48

/** One timed occurrence, placed in one day's column. */
export type Placed = {
  /** Stable identity of the block: an occurrence of a rule has its own. */
  key: string
  occurrence: MonthOccurrence
  /** The day it is drawn in, as a day key. */
  day: string
  /** Minutes from that day's midnight, in the viewer's zone. */
  startMinute: number
  endMinute: number
  /** The column it occupies among the day's overlaps, and how many there are. */
  lane: number
  lanes: number
}

/** The block's identity: the event, plus which occurrence of a rule it is. */
export function blockKey(occurrence: MonthOccurrence): string {
  return `${occurrence.eventId}-${occurrence.recurrenceId ?? occurrence.start}`
}

/**
 * The seven day keys of the week an anchor falls in, Monday first.
 *
 * The grid is drawn on the viewer's calendar, not on UTC, so the week is built
 * from local date parts rather than from an instant.
 */
export function weekDays(anchor: Date): string[] {
  const monday = new Date(anchor.getFullYear(), anchor.getMonth(), anchor.getDate())
  monday.setDate(monday.getDate() - ((monday.getDay() + 6) % 7))
  return Array.from({ length: 7 }, (_, index) => {
    const date = new Date(monday)
    date.setDate(monday.getDate() + index)
    return dayKey(date)
  })
}

/** The minutes a wall clock "YYYY-MM-DDTHH:MM" names, from its own midnight. */
export function minutesOf(wallClock: string): number {
  const hours = Number(wallClock.slice(11, 13))
  const minutes = Number(wallClock.slice(14, 16))
  if (Number.isNaN(hours) || Number.isNaN(minutes)) return 0
  return Math.min(Math.max(hours * 60 + minutes, 0), 24 * 60)
}

/**
 * Where a vertical offset in a column lands, snapped down to the quarter hour.
 *
 * Snapping down rather than to the nearest quarter is what makes a click at the
 * top edge of a row mean that row: the block a person aims at is the one under
 * the pointer, not the one that starts below it.
 */
export function minuteAt(y: number, hourHeight = HOUR_HEIGHT): number {
  const minutes = (y / hourHeight) * 60
  const snapped = Math.floor(minutes / SNAP_MINUTES) * SNAP_MINUTES
  return Math.min(Math.max(snapped, 0), 24 * 60 - SNAP_MINUTES)
}

/** A vertical distance in pixels as a whole number of snapped minutes. */
export function snappedMinutes(dy: number, hourHeight = HOUR_HEIGHT): number {
  const minutes = (dy / hourHeight) * 60
  return Math.round(minutes / SNAP_MINUTES) * SNAP_MINUTES
}

/** A draft for a new event at a clicked slot: 30 minutes, starting there. */
export function slotDraft(day: string, minute: number, zone: string, calendarId: string): EditorDraft {
  const start = Math.min(minute, 24 * 60 - SLOT_MINUTES)
  return newDraftAt(clock(day, start), clock(day, start + SLOT_MINUTES), zone, calendarId)
}

/**
 * One day's timed occurrences, placed in that day's column with overlap lanes.
 *
 * A run of overlaps shares one lane count, so the blocks line up down the whole
 * run rather than being sized pair by pair: the same rule the month's cells use
 * (calendarLayout.dayRows).
 */
export function placeDay(occurrences: MonthOccurrence[], day: string, zone: string): Placed[] {
  const timed = occurrences
    .filter((occurrence) => !occurrence.allDay && localDay(occurrence.start, zone) === day)
    .map((occurrence) => {
      const startMinute = minutesOf(localClock(occurrence.start, zone))
      // An event that ends after midnight in this zone stops at the midnight
      // below it, so its block cannot run over the next day's column.
      const endMinute = localDay(occurrence.end, zone) === day ? minutesOf(localClock(occurrence.end, zone)) : 24 * 60
      return {
        key: blockKey(occurrence),
        occurrence,
        day,
        startMinute,
        endMinute: Math.max(endMinute, startMinute + SNAP_MINUTES),
        lane: 0,
        lanes: 1,
      }
    })
    .sort((a, b) => a.startMinute - b.startMinute || a.key.localeCompare(b.key))

  const placed: Placed[] = []
  let run: Placed[] = []
  let laneEnds: number[] = []
  let runEnd = Number.NEGATIVE_INFINITY

  const flush = () => {
    for (const entry of run) entry.lanes = laneEnds.length
    placed.push(...run)
    run = []
    laneEnds = []
    runEnd = Number.NEGATIVE_INFINITY
  }

  for (const entry of timed) {
    if (run.length > 0 && entry.startMinute >= runEnd) flush()
    const free = laneEnds.findIndex((end) => end <= entry.startMinute)
    if (free === -1) {
      laneEnds.push(entry.endMinute)
      entry.lane = laneEnds.length - 1
    } else {
      laneEnds[free] = Math.max(laneEnds[free] ?? entry.endMinute, entry.endMinute)
      entry.lane = free
    }
    run.push(entry)
    runEnd = Math.max(runEnd, entry.endMinute)
  }
  flush()

  return placed
}

/** The day keys an all-day occurrence covers, for the band above the hours. */
export function allDayDays(occurrence: MonthOccurrence, days: string[]): string[] {
  if (!occurrence.allDay) return []
  return days.filter((day) => day >= occurrence.startDate && day < occurrence.endDate)
}

/**
 * The wall clock a gesture moved a block to, in the event's own zone.
 *
 * A drag says "this meeting, two hours and a day later" — it does not re-book the
 * zone it happens in. So the stored wall clock shifts by the gesture's days and
 * minutes, and the event's own zone travels with it untouched.
 */
export function movedWallClock(start: string, deltaDays: number, deltaMinutes: number): string {
  const at = new Date(`${start}Z`)
  if (Number.isNaN(at.getTime())) return start
  at.setUTCMinutes(at.getUTCMinutes() + deltaDays * 24 * 60 + deltaMinutes)
  // The write path wants a JSCalendar LocalDateTime, "2006-01-02T15:04:05",
  // so the patch carries its seconds rather than a bare wall clock.
  return `${wallClockOf(at)}:00`
}

/** The patch a drag sends: the new start, in the event's own zone. */
export function movePatch(placed: Placed, deltaDays: number, deltaMinutes: number): { start: string } | null {
  const zone = placed.occurrence.timeZone
  if (placed.occurrence.allDay) return null
  const start = shiftedStart(placed, zone)
  if (start === null) return null
  return { start: movedWallClock(start, deltaDays, deltaMinutes) }
}

/**
 * The patch a resize sends: only the length, which is what a drag on the edge
 * changed. The start stays where the stored row has it.
 */
export function resizePatch(placed: Placed, deltaMinutes: number): { duration: string } | null {
  if (placed.occurrence.allDay) return null
  const length = placed.endMinute - placed.startMinute + deltaMinutes
  return { duration: durationOf(Math.max(length, SNAP_MINUTES)) }
}

/** The patch that puts a block back where a gesture found it. */
export function undoPatch(
  placed: Placed,
  kind: 'move' | 'resize',
): { start: string } | { duration: string } | null {
  if (placed.occurrence.allDay) return null
  if (kind === 'resize') return { duration: durationOf(placed.endMinute - placed.startMinute) }
  const start = shiftedStart(placed, placed.occurrence.timeZone)
  // A zero move, for the seconds the write path wants, and nothing else.
  return start === null ? null : { start: movedWallClock(start, 0, 0) }
}

/**
 * The event's own wall clock, which is the value the patch sends.
 *
 * Every occurrence carries its event's `timeZone`, so the stored `start` is read
 * back in that zone: a 09:00 meeting in Tokyo stays 09:00 when the person reading
 * it is in Berlin.
 */
function shiftedStart(placed: Placed, zone: string | undefined): string | null {
  const stored = localClock(placed.occurrence.start, zone ?? viewerZoneOf())
  return stored === '' ? null : stored
}

/** A wall clock "YYYY-MM-DDTHH:MM" at a minute of that day, rolling past it. */
function clock(day: string, minute: number): string {
  const at = new Date(`${day}T00:00:00Z`)
  at.setUTCMinutes(at.getUTCMinutes() + minute)
  return wallClockOf(at)
}

/** An RFC 8984 length for a number of minutes. The server reads these, so it is
 * always the same three fields in the same order. */
export function durationOf(minutes: number): string {
  const total = Math.max(0, Math.round(minutes))
  const days = Math.floor(total / (24 * 60))
  const hours = Math.floor((total % (24 * 60)) / 60)
  const rest = total % 60
  let out = 'P'
  if (days > 0) out += `${days}D`
  if (hours === 0 && rest === 0) return days > 0 ? out : 'PT0S'
  out += 'T'
  if (hours > 0) out += `${hours}H`
  if (rest > 0) out += `${rest}M`
  return out
}

/** An instant as the wall clock of one zone, without seconds. */
export function localClock(iso: string, zone: string): string {
  const at = new Date(iso)
  if (Number.isNaN(at.getTime())) return ''
  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone: zone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).formatToParts(at)
    const value = (type: string) => parts.find((part) => part.type === type)?.value ?? '00'
    const hour = value('hour') === '24' ? '00' : value('hour')
    return `${value('year')}-${value('month')}-${value('day')}T${hour}:${value('minute')}`
  } catch {
    return iso.slice(0, 16)
  }
}

/** The day an instant falls on, in one zone. */
export function localDay(iso: string, zone: string): string {
  return localClock(iso, zone).slice(0, 10)
}

/** The viewer's own zone, which is the clock the grid is drawn on. */
export function viewerZoneOf(): string {
  try {
    return Intl.DateTimeFormat().resolvedOptions().timeZone || 'UTC'
  } catch {
    return 'UTC'
  }
}

/** A Date as a "YYYY-MM-DDTHH:MM" wall clock. */
function wallClockOf(at: Date): string {
  const pad = (value: number) => String(value).padStart(2, '0')
  return `${at.getUTCFullYear()}-${pad(at.getUTCMonth() + 1)}-${pad(at.getUTCDate())}T${pad(
    at.getUTCHours(),
  )}:${pad(at.getUTCMinutes())}`
}
