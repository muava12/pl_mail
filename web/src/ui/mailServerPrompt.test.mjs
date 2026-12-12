// The inbox prompt's rule (#83).
//
//   node --test web/src/ui/mailServerPrompt.test.mjs
//
// An account with no IMAP host must show the prompt with a link to the settings
// screen, and an account with a host must never show it: a prompt over a mailbox
// that imports fine is the bug this test exists for.
import assert from 'node:assert/strict'
import test from 'node:test'

import { MAIL_SERVER_PROMPT, MAIL_SERVER_ROUTE, needsMailServer } from './mailServerPrompt.ts'

const saved = { host: 'mail.inbox.lt', port: 993, username: 'mauikut@inbox.lt', hasPassword: true }

test('an account with no host asks for one', () => {
  assert.equal(needsMailServer({ ...saved, host: '' }), true)
  assert.equal(needsMailServer({ ...saved, host: '   ' }), true)
  assert.equal(needsMailServer(null), true)
  assert.equal(needsMailServer(undefined), true)
})

test('an account with a host draws its list', () => {
  assert.equal(needsMailServer(saved), false)
})

test('the prompt says where to go', () => {
  assert.equal(MAIL_SERVER_PROMPT.includes('IMAP host'), true)
  assert.equal(MAIL_SERVER_ROUTE, '/settings/imap')
})
