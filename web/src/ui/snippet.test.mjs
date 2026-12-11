// The snippet conversion is the one piece of the search UI that reads bytes the
// server sends instead of the DOM, so it is tested here and not in a browser.
//
//   node --test web/src/ui/snippet.test.mjs
//
// Every case ends by checking that no sentinel survived the conversion: a raw
// \x02 on screen is the bug this test exists for.
import assert from 'node:assert/strict'
import test from 'node:test'

import { SNIPPET_MARK_CLOSE, SNIPPET_MARK_OPEN, snippetSegments } from './snippet.ts'

function plainTextOf(segments) {
  return segments.map((segment) => segment.text).join('')
}

test('a balanced pair becomes a marked segment', () => {
  const segments = snippetSegments(`Quarterly ${SNIPPET_MARK_OPEN}numbers${SNIPPET_MARK_CLOSE} attached`)

  assert.deepEqual(segments, [
    { text: 'Quarterly ', marked: false },
    { text: 'numbers', marked: true },
    { text: ' attached', marked: false },
  ])
  assert.equal(plainTextOf(segments), 'Quarterly numbers attached')
})

test('no sentinel reaches the text', () => {
  const segments = snippetSegments(
    `${SNIPPET_MARK_OPEN}quarterly${SNIPPET_MARK_CLOSE} plan, ${SNIPPET_MARK_OPEN}quarterly${SNIPPET_MARK_CLOSE} budget`,
  )

  assert.equal(plainTextOf(segments), 'quarterly plan, quarterly budget')
  for (const segment of segments) {
    assert.ok(!segment.text.includes(SNIPPET_MARK_OPEN), `open sentinel survived: ${JSON.stringify(segment.text)}`)
    assert.ok(!segment.text.includes(SNIPPET_MARK_CLOSE), `close sentinel survived: ${JSON.stringify(segment.text)}`)
  }
  assert.equal(segments.filter((segment) => segment.marked).length, 2)
})

test('an unmatched opening sentinel marks nothing and is dropped', () => {
  const segments = snippetSegments(`half a ${SNIPPET_MARK_OPEN}mark`)

  assert.deepEqual(segments, [{ text: 'half a mark', marked: false }])
})

test('an unmatched closing sentinel is dropped', () => {
  const segments = snippetSegments(`a mark${SNIPPET_MARK_CLOSE} with no open`)

  assert.deepEqual(segments, [{ text: 'a mark with no open', marked: false }])
})

test('a sentinel inside a pair cannot start a second mark', () => {
  const segments = snippetSegments(`${SNIPPET_MARK_OPEN}outer ${SNIPPET_MARK_OPEN}inner${SNIPPET_MARK_CLOSE}`)

  assert.deepEqual(segments, [{ text: 'outer inner', marked: true }])
})

test('text without a sentinel is one plain segment', () => {
  assert.deepEqual(snippetSegments('no highlight here'), [{ text: 'no highlight here', marked: false }])
})

test('an empty string produces no segments', () => {
  assert.deepEqual(snippetSegments(''), [])
})
