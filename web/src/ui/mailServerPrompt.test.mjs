// The inbox prompt's rule (#83, #93).
//
//   node --test web/src/ui/mailServerPrompt.test.mjs
//
// An account with no IMAP host must show the prompt with a link to the accounts
// screen, and an account with a host must never show it: a prompt over a mailbox
// that imports fine is the bug this test exists for.
import assert from 'node:assert/strict'
import test from 'node:test'

import { MAIL_SERVER_PROMPT, MAIL_SERVER_ROUTE, needsMailServer } from './mailServerPrompt.ts'

const saved = {
  id: 1,
  label: 'Work',
  email: 'owner@plmail.test',
  primary: true,
  imap: { host: 'mail.inbox.lt', port: 993, username: 'owner@inbox.lt', hasPassword: true },
  smtp: { host: 'smtp.inbox.lt', port: 587, username: 'owner@inbox.lt', hasPassword: true },
}

test('an account with no host asks for one', () => {
  assert.equal(needsMailServer([{ ...saved, imap: { ...saved.imap, host: '' } }]), true)
  assert.equal(needsMailServer([{ ...saved, imap: { ...saved.imap, host: '   ' } }]), true)
  assert.equal(needsMailServer([]), true)
  assert.equal(needsMailServer(null), true)
  assert.equal(needsMailServer(undefined), true)
})

test('an account with a host draws its list', () => {
  assert.equal(needsMailServer([saved]), false)
})

test('the primary account is the one the inbox reads', () => {
  const second = { ...saved, id: 2, label: 'Second', primary: false, imap: { ...saved.imap, host: 'mail.second.test' } }
  assert.equal(needsMailServer([saved, second]), false)

  // A person with two accounts reads the primary one: a hostless second account
  // must not put the prompt over a mailbox that imports fine.
  const primaryHostless = [{ ...saved, imap: { ...saved.imap, host: '' } }, second]
  assert.equal(needsMailServer(primaryHostless), true)
})

test('the prompt says where to go', () => {
  assert.equal(MAIL_SERVER_PROMPT.includes('IMAP host'), true)
  assert.equal(MAIL_SERVER_ROUTE, '/settings/accounts')
})
