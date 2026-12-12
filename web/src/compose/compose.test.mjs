// The composer's pure helpers, tested here because they decide what the window
// shows rather than what it fetches: the size chip on an attachment, and the
// address line a seeded reply is written into.
//
//   node --test web/src/compose/compose.test.mjs
import assert from 'node:assert/strict'
import test from 'node:test'

import { formatRecipients, formatSize, parseRecipients, savePayload } from './format.ts'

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

// A reply names the message it answers, and the server stores that seed as the
// draft's thread chain, which is what puts In-Reply-To and References on the
// message the queue sends (#97).
test('a reply carries the seed message id into the draft', () => {
  const payload = savePayload({
    messageId: '42',
    to: 'Priya Raman <priya@example.test>',
    cc: '',
    subject: 'Re: Quarterly numbers',
    body: 'Here they are.',
  })

  assert.equal(payload.messageId, '42')
  assert.deepEqual(payload.to, [{ name: 'Priya Raman', email: 'priya@example.test' }])
  assert.deepEqual(payload.cc, [])
  assert.equal(payload.subject, 'Re: Quarterly numbers')
})

// A message written from scratch and a forward answer nothing. No key at all is
// what the server reads as "no parent", so both columns stay null.
test('a new message and a forward carry no seed message id', () => {
  const blank = savePayload({
    messageId: '',
    to: 'ops@example.test',
    cc: '',
    subject: 'Quarterly numbers',
    body: 'Hi.',
  })
  assert.equal('messageId' in blank, false)

  const forward = savePayload({
    messageId: '',
    to: 'ops@example.test',
    cc: '',
    subject: 'Fwd: Quarterly numbers',
    body: 'See below.',
  })
  assert.equal('messageId' in forward, false)
})

