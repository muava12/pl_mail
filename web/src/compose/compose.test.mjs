// The composer's pure helpers, tested here because they decide what the window
// shows rather than what it fetches: the size chip on an attachment, and the
// address line a seeded reply is written into.
//
//   node --test web/src/compose/compose.test.mjs
import assert from 'node:assert/strict'
import test from 'node:test'

import { formatRecipients, formatSize, parseRecipients } from './format.ts'

test('a size the person can read', () => {
  assert.equal(formatSize(0), '0 B')
  assert.equal(formatSize(1023), '1023 B')
  assert.equal(formatSize(1024), '1 KB')
  assert.equal(formatSize(1536), '2 KB')
  assert.equal(formatSize(25 * 1024 * 1024), '25.0 MB')
})

test('a size that is not a number says nothing', () => {
  assert.equal(formatSize(Number.NaN), '')
  assert.equal(formatSize(-1), '')
})

// The reply the server seeds arrives as recipients, and the field shows them back
// as one line. A name must survive the round trip: an answer addressed to "Priya"
// and not "priya" is the same person, but the field is what the person reads.
test('a seeded reply reads back the way the field wrote it', () => {
  const seeded = [
    { name: 'Priya Raman', email: 'priya@example.test' },
    { name: '', email: 'ops@example.test' },
  ]

  const line = formatRecipients(seeded)
  assert.equal(line, 'Priya Raman <priya@example.test>, ops@example.test')
  assert.deepEqual(parseRecipients(line), seeded)
})

// A Cc list with nothing in it is one empty field, not one address with no
// address: it is sent to the server on every save.
test('an empty Cc line is no recipients', () => {
  assert.deepEqual(parseRecipients(''), [])
  assert.deepEqual(parseRecipients('  ,  '), [])
})

