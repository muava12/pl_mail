// The month grid's own arithmetic, out of the component so it can be tested
// without a browser:
//
//   node --test web/src/ui/calendarLayout.test.mjs
//
// Two things here are the layout's whole job. A day cell draws its entries as
// rows, and **two meetings at the same hour are two lanes of one row**, not two
// rows: stacked, they read as one after the other, which is the one thing they are
// not. The rule is the reference's (src/Service/Calendar/DayGridLayout.php:36-48):
// everything in an unbroken run of overlapping entries shares one lane count, so
// the edges line up down the run.
import assert from 'node:assert/strict'
import test from 'node:test'

import { dayRows, dayKey, coveredDays, gridDates, monthKey } from './calendarLayout.ts'

/** One occurrence as the month route answers it. */
function occurrence(overrides) {
  return {
    eventId: '1',
    calendarId: '1',
    title: 'Meeting',
    color: '#2563eb',
    start: '2026-06-02T09:00:00Z',
    end: '2026-06-02T10:00:00Z',
    startDate: '2026-06-02',
    endDate: '2026-06-02',
    allDay: false,
    ...overrides,
  }
}

test('a day with nothing in it has no rows', () => {
  assert.deepEqual(dayRows([]), [])
})

test('two meetings at the same hour are two lanes of one row', () => {
  const rows = dayRows([
    occurrence({ eventId: '1', start: '2026-06-02T09:00:00Z', end: '2026-06-02T10:00:00Z' }),
    occurrence({ eventId: '2', title: 'Standup', start: '2026-06-02T09:30:00Z', end: '2026-06-02T10:30:00Z' }),
  ])

  assert.equal(rows.length, 1, 'the two belong to one row')
  assert.equal(rows[0].lanes, 2)
  assert.deepEqual(
    rows[0].entries.map((entry) => entry.eventId),
    ['1', '2'],
  )
})

test('meetings that follow one another are one lane each, in their own rows', () => {
  const rows = dayRows([
    occurrence({ eventId: '1', start: '2026-06-02T09:00:00Z', end: '2026-06-02T10:00:00Z' }),
    occurrence({ eventId: '2', start: '2026-06-02T10:00:00Z', end: '2026-06-02T11:00:00Z' }),
  ])

  assert.equal(rows.length, 2)
  assert.deepEqual(
    rows.map((row) => row.lanes),
    [1, 1],
  )
})

test('a third meeting beside two shares their lane count', () => {
  const rows = dayRows([
    occurrence({ eventId: '1', start: '2026-06-02T09:00:00Z', end: '2026-06-02T12:00:00Z' }),
    occurrence({ eventId: '2', start: '2026-06-02T09:30:00Z', end: '2026-06-02T10:00:00Z' }),
    occurrence({ eventId: '3', start: '2026-06-02T10:00:00Z', end: '2026-06-02T10:30:00Z' }),
  ])

  // The run is unbroken from 09:00 to 12:00, so all three share one count, and the
  // second and third reuse the lane the first is no longer in.
  assert.equal(rows.length, 1)
  assert.equal(rows[0].lanes, 2)
  assert.deepEqual(
    rows[0].entries.map((entry) => entry.eventId),
    ['1', '2', '3'],
  )
})

test('an all-day event spans the cell and keeps a row of its own', () => {
  const rows = dayRows([
    occurrence({ eventId: '1', allDay: true, startDate: '2026-06-02', endDate: '2026-06-03' }),
    occurrence({ eventId: '2', start: '2026-06-02T09:00:00Z', end: '2026-06-02T10:00:00Z' }),
    occurrence({ eventId: '3', start: '2026-06-02T09:30:00Z', end: '2026-06-02T10:30:00Z' }),
  ])

  assert.equal(rows.length, 2)
  assert.equal(rows[0].lanes, 1)
  assert.equal(rows[0].entries[0].eventId, '1')
  assert.equal(rows[1].lanes, 2)
})

test('every date an occurrence covers, across days', () => {
  const days = coveredDays(
    occurrence({ allDay: true, startDate: '2026-06-02', endDate: '2026-06-05' }),
  )
  assert.deepEqual(days, ['2026-06-02', '2026-06-03', '2026-06-04'])
})

test('a timed occurrence covers its one day', () => {
  assert.deepEqual(coveredDays(occurrence({})), ['2026-06-02'])
})

test('the grid starts on the Monday of the week and covers whole weeks', () => {
  // June 2026 starts on a Monday, so the grid is four weeks and no spill-in.
  const dates = gridDates(new Date(2026, 5, 1))
  assert.equal(dates.length, 35)
  assert.equal(dayKey(dates[0]), '2026-06-01')

  // August 2026 starts on a Saturday: five weeks, and the first cell is 27 July.
  const august = gridDates(new Date(2026, 7, 1))
  assert.equal(dayKey(august[0]), '2026-07-27')
  assert.equal(august.length, 42)
})

test('a month key is what the route asks for', () => {
  assert.equal(monthKey(new Date(2026, 5, 1)), '2026-06')
  assert.equal(dayKey(new Date(2026, 5, 2)), '2026-06-02')
})
