// Settings → Accounts password fields (#165).
//
// The defect: a saved incoming password showed "•••••••• (saved)" while a saved
// outgoing one showed only "Same as the incoming password", although the answer
// carries smtp.hasPassword. These cases pin the two placeholders down.
//
//   node --test web/src/settings/passwordMask.test.mjs
import assert from 'node:assert/strict'
import test from 'node:test'

import { outgoingPasswordHint, SAVED_MASK, savedPasswordHint } from './passwordMask.ts'

test('a stored incoming secret is masked, and a new account masks nothing', () => {
  assert.equal(savedPasswordHint(true), `${SAVED_MASK} (saved)`)
  assert.equal(savedPasswordHint(false), '')
})

test('a stored outgoing secret is masked the same way as the incoming one', () => {
  assert.equal(outgoingPasswordHint(true), savedPasswordHint(true))
  assert.match(outgoingPasswordHint(true), /^••+ \(saved\)$/)
})

test('the fallback sentence is only for an account with no outgoing secret of its own', () => {
  assert.equal(outgoingPasswordHint(false), 'Same as the incoming password')
  assert.notEqual(outgoingPasswordHint(true), 'Same as the incoming password')
})
