// The copyable report, and the two rules that make it readable.
//
//   node --test web/src/admin/selfTest.test.mjs
//
// The block is what a person pastes into an issue, so a failed row has to carry
// the server's own words and the columns have to line up. A skip is not a fault:
// an account with no submission server must not read as a broken one.

import assert from 'node:assert/strict'
import test from 'node:test'

import { resultBlock, summary, verdict, when } from './selfTest.ts'

const report = {
  at: '2026-01-02T03:04:05Z',
  passed: 3,
  failed: 1,
  skipped: 0,
  checks: [
    { key: 'db', title: 'Database', status: 'pass', detail: '48 tables, extensions vector' },
    { key: 'imap:a@plmail.test', title: 'IMAP login a@plmail.test', status: 'fail', detail: 'login a: invalid credentials' },
    { key: 'queue', title: 'Send queue', status: 'pass', detail: 'Nothing is waiting.' },
    { key: 'push', title: 'Push clients', status: 'pass', detail: '1 client is connected to the event stream.' },
  ],
}

test('the block opens with the run and its counts', () => {
  const lines = resultBlock(report).split('\n')
  assert.equal(lines[0], 'plMail self test 2026-01-02T03:04:05Z')
  assert.equal(lines[1], 'One check failed. 3 passed, 1 failed')
  assert.equal(lines[2], '')
})

test('a failed row carries the error the server gave', () => {
  assert.ok(resultBlock(report).includes('fail  IMAP login a@plmail.test  login a: invalid credentials'))
})

test('the detail column starts at the same place on every row', () => {
  const rows = resultBlock(report).split('\n').slice(3).filter((line) => line.length > 0)
  const columns = rows.map((line) => line.indexOf(rowDetail(line)))
  assert.equal(new Set(columns).size, 1, `details start at ${columns.join(', ')}`)
})

/** rowDetail finds where the text after the title begins. */
function rowDetail(line) {
  const parts = line.split('  ')
  return parts[parts.length - 1]
}

test('a skip is named in the counts and is not a failure', () => {
  const withSkip = { ...report, checks: [...report.checks], failed: 0, skipped: 1 }
  assert.equal(summary(withSkip), '3 passed, 0 failed, 1 skipped')
  assert.equal(verdict(withSkip), 'Everything answered.')
})

test('the moment is shown in the reader clock, or not at all', () => {
  assert.equal(when(''), '')
  assert.equal(when('not a moment'), '')
  assert.ok(when('2026-01-02T03:04:05Z').length > 0)
})
