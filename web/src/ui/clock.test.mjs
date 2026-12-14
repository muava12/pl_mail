// The topbar clock (#165).
//
// The defect: web/src/App.tsx painted the literal "8:53 am", so the chip read the
// same in every zone and never moved. These cases pin down the two things that
// were wrong — the words and the waiting — without a browser.
//
//   node --test web/src/ui/clock.test.mjs
import assert from 'node:assert/strict'
import test from 'node:test'

import { clockText, localeIs12Hour, msUntilNextMinute } from './clock.ts'

test('the reading is the moment in the reader’s zone, not a fixed string', () => {
  // 08:53 UTC is 08:53 in London and 16:53 in Makassar (+08, no DST).
  const morning = new Date('2026-02-03T08:53:00Z')
  assert.equal(clockText(morning, { timeZone: 'UTC', hour12: true }), '8:53 am')
  assert.equal(clockText(morning, { timeZone: 'Asia/Makassar', hour12: true }), '4:53 pm')
  assert.notEqual(
    clockText(morning, { timeZone: 'UTC', hour12: true }),
    clockText(morning, { timeZone: 'Asia/Makassar', hour12: true }),
  )
})

test('a 24-hour reader gets no meridiem, and the hour is padded', () => {
  const moment = new Date('2026-02-03T16:53:00Z')
  assert.equal(clockText(moment, { timeZone: 'UTC', hour12: false }), '16:53')
  assert.equal(clockText(moment, { timeZone: 'UTC', hour12: true }), '4:53 pm')
})

test('midnight and noon are 12, never 0', () => {
  assert.equal(clockText(new Date('2026-02-03T00:05:00Z'), { timeZone: 'UTC', hour12: true }), '12:05 am')
  assert.equal(clockText(new Date('2026-02-03T12:05:00Z'), { timeZone: 'UTC', hour12: true }), '12:05 pm')
  assert.equal(clockText(new Date('2026-02-03T00:05:00Z'), { timeZone: 'UTC', hour12: false }), '00:05')
})

test('the same instant reads differently from the literal the chip used to show', () => {
  // Whatever the moment, the chip is the time: the string it printed was one
  // moment in one zone, and it never changed.
  for (const iso of ['2026-02-03T08:54:00Z', '2026-02-03T21:07:00Z', '2026-07-01T03:00:00Z']) {
    const reading = clockText(new Date(iso), { timeZone: 'UTC', hour12: true })
    assert.match(reading, /^\d{1,2}:\d{2} (am|pm)$/)
    assert.equal(reading === '8:53 am', false, `${iso} read as the frozen string`)
  }
})

test('the hour cycle follows the reader’s locale when it is not given', () => {
  assert.equal(localeIs12Hour('en-US'), true)
  assert.equal(localeIs12Hour('en-GB'), false)
  // The explicit choice wins over the locale, both ways.
  const moment = new Date('2026-02-03T16:53:00Z')
  assert.equal(clockText(moment, { timeZone: 'UTC', locale: 'en-US', hour12: false }), '16:53')
  assert.equal(clockText(moment, { timeZone: 'UTC', locale: 'en-GB', hour12: true }), '4:53 pm')
})

test('the chip waits for the next minute boundary, plus a beat', () => {
  // A minute boundary exactly: one whole minute, plus the beat that keeps the
  // reading from being the minute before.
  assert.equal(msUntilNextMinute(0), 60_050)
  assert.equal(msUntilNextMinute(30_000), 30_050)
  // The last second of a minute waits a second, not a whole minute.
  assert.equal(msUntilNextMinute(59_500), 550)
  // Every wait lands just past a boundary, so no tick reads twice.
  for (const offset of [1, 999, 30_001, 59_999]) {
    assert.ok(msUntilNextMinute(offset) > 50)
    assert.ok(msUntilNextMinute(offset) <= 60_050)
  }
})
