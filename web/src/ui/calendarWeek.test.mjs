// The week grid's arithmetic: the days a week covers, where a vertical offset
// lands, and what a gesture sends.
//
//   node --test web/src/ui/calendarWeek.test.mjs
//
// The two numbers here are decisions, not tunables: a click makes 30 minutes and
// a drag snaps to 15 (#112). The test pins them by name so a later change has to
// argue with the decision rather than drift past it.
import assert from 'node:assert/strict'
import test from 'node:test'

import {
  HOUR_HEIGHT,
  SLOT_MINUTES,
  SNAP_MINUTES,
  allDayDays,
  durationOf,
  localClock,
  minuteAt,
  movePatch,
  movedWallClock,
  placeDay,
  resizePatch,
  slotDraft,
  snappedMinutes,
  undoPatch,
  weekDays,
} from './calendarWeek.ts'
import { payloadFromDraft } from './calendarEditor.ts'

/** One occurrence as GET /api/calendar/events answers it. */
function occurrence(overrides) {
  return {
    eventId: '9',
    calendarId: '3',
    title: 'Standup',
    color: '#2563eb',
    start: '2026-06-02T09:00:00Z',
    end: '2026-06-02T10:00:00Z',
    startDate: '2026-06-02',
    endDate: '2026-06-02',
    allDay: false,
    timeZone: 'UTC',
    ...overrides,
  }
}

test('a week is the seven days around its anchor, Monday first', () => {
  // 3 June 2026 is a Wednesday.
  assert.deepEqual(weekDays(new Date(2026, 5, 3)), [
    '2026-06-01',
    '2026-06-02',
    '2026-06-03',
    '2026-06-04',
    '2026-06-05',
    '2026-06-06',
    '2026-06-07',
  ])
  // A Monday is its own week's first day, not the one before it.
  assert.equal(weekDays(new Date(2026, 5, 1))[0], '2026-06-01')
  // A Sunday belongs to the week that started six days before it.
  assert.equal(weekDays(new Date(2026, 5, 7))[0], '2026-06-01')
})

test('a click lands on the quarter hour it pointed at, and makes 30 minutes', () => {
  assert.equal(SLOT_MINUTES, 30)
  assert.equal(SNAP_MINUTES, 15)
  assert.equal(HOUR_HEIGHT, 48)

  // The top of a row is that row's own quarter: snapping down keeps the block
  // under the pointer rather than below it.
  assert.equal(minuteAt(0), 0)
  assert.equal(minuteAt(10), 0)
  assert.equal(minuteAt(HOUR_HEIGHT), 60)
  assert.equal(minuteAt(HOUR_HEIGHT * 13.6), 13 * 60 + 30)
  assert.equal(minuteAt(-40), 0)
  assert.equal(minuteAt(HOUR_HEIGHT * 25), 24 * 60 - SNAP_MINUTES)

  const draft = slotDraft('2026-06-02', 13 * 60 + 30, 'Europe/Berlin', '3')
  assert.equal(draft.start, '2026-06-02T13:30')
  assert.equal(draft.end, '2026-06-02T14:00')
  assert.equal(draft.calendarId, '3')
  assert.equal(payloadFromDraft(draft, '3').duration, 'PT30M')

  // A slot at the very end of the day stays inside it.
  const last = slotDraft('2026-06-02', 24 * 60, 'UTC', '3')
  assert.equal(last.start, '2026-06-02T23:30')
  assert.equal(last.end, '2026-06-03T00:00')
})

test('a vertical drag counts whole snap steps', () => {
  assert.equal(snappedMinutes(0), 0)
  assert.equal(snappedMinutes(HOUR_HEIGHT / 4), 15)
  assert.equal(snappedMinutes(HOUR_HEIGHT / 2), 30)
  assert.equal(snappedMinutes(-HOUR_HEIGHT), -60)
  assert.equal(snappedMinutes(20), 30)
})

test("a day's blocks sit in lanes, and an unbroken run shares one lane count", () => {
  const placed = placeDay(
    [
      occurrence({ eventId: '1', start: '2026-06-02T09:00:00Z', end: '2026-06-02T10:00:00Z' }),
      occurrence({ eventId: '2', start: '2026-06-02T09:30:00Z', end: '2026-06-02T10:30:00Z' }),
      occurrence({ eventId: '3', start: '2026-06-02T10:00:00Z', end: '2026-06-02T11:00:00Z' }),
      // After the run is over: a lane of its own, one wide.
      occurrence({ eventId: '4', start: '2026-06-02T12:00:00Z', end: '2026-06-02T13:00:00Z' }),
      // Another day, so not in this column.
      occurrence({ eventId: '5', start: '2026-06-03T09:00:00Z', end: '2026-06-03T10:00:00Z' }),
      // All-day, which the band above the hours draws.
      occurrence({ eventId: '6', allDay: true, start: '2026-06-02T00:00:00Z', end: '2026-06-03T00:00:00Z' }),
    ],
    '2026-06-02',
    'UTC',
  )

  assert.deepEqual(
    placed.map((entry) => [entry.occurrence.eventId, entry.startMinute, entry.lane, entry.lanes]),
    [
      ['1', 9 * 60, 0, 2],
      ['2', 9 * 60 + 30, 1, 2],
      ['3', 10 * 60, 0, 2],
      ['4', 12 * 60, 0, 1],
    ],
  )
})

test('a drag moves the event in its own zone, not in the viewer’s', () => {
  // 09:00 in Tokyo, read by someone in Berlin: the stored wall clock is still the
  // one a drag has to shift.
  const placed = placeDay(
    [
      occurrence({
        start: '2026-06-02T00:00:00Z',
        end: '2026-06-02T00:30:00Z',
        timeZone: 'Asia/Tokyo',
        startDate: '2026-06-02',
        endDate: '2026-06-02',
      }),
    ],
    '2026-06-02',
    'Asia/Tokyo',
  )[0]

  assert.equal(localClock(placed.occurrence.start, 'Asia/Tokyo'), '2026-06-02T09:00')
  assert.deepEqual(movePatch(placed, 1, 90), { start: '2026-06-03T10:30:00' })
  // And the undo sends the wall clock it came from.
  assert.deepEqual(undoPatch(placed, 'move'), { start: '2026-06-02T09:00:00' })
})

test('a wall clock shifted by a gesture crosses midnight and months', () => {
  assert.equal(movedWallClock('2026-06-02T09:00', 1, 90), '2026-06-03T10:30:00')
  assert.equal(movedWallClock('2026-06-30T23:45', 1, 0), '2026-07-01T23:45:00')
  assert.equal(movedWallClock('2026-06-02T00:30', 0, -45), '2026-06-01T23:45:00')
})

test('an edge drag changes the length and nothing else', () => {
  const placed = placeDay([occurrence({})], '2026-06-02', 'UTC')[0]

  assert.deepEqual(resizePatch(placed, 30), { duration: 'PT1H30M' })
  assert.deepEqual(resizePatch(placed, -15), { duration: 'PT45M' })
  // Shortening past nothing stops at one snap step rather than at zero.
  assert.deepEqual(resizePatch(placed, -600), { duration: 'PT15M' })
  assert.deepEqual(undoPatch(placed, 'resize'), { duration: 'PT1H' })
})

test('an all-day event is not draggable, because a drag changes time and not kind', () => {
  const placed = placeDay([occurrence({ allDay: true })], '2026-06-02', 'UTC')
  assert.deepEqual(placed, [])

  const band = occurrence({ allDay: true, startDate: '2026-06-02', endDate: '2026-06-04' })
  assert.deepEqual(allDayDays(band, ['2026-06-01', '2026-06-02', '2026-06-03', '2026-06-04']), [
    '2026-06-02',
    '2026-06-03',
  ])
})

test('a length is written the way the server reads it', () => {
  assert.equal(durationOf(15), 'PT15M')
  assert.equal(durationOf(60), 'PT1H')
  assert.equal(durationOf(90), 'PT1H30M')
  assert.equal(durationOf(24 * 60), 'P1D')
  assert.equal(durationOf(25 * 60), 'P1DT1H')
})
