// The sidebar's Starred and Sent rows (#165).
//
// The bug these cases pin down: Sidebar.tsx linked to /starred and /sent while
// App.tsx had no route for either, so both drew the wildcard's
// "Nothing at this address." What is tested is the data the routes are drawn
// from, and the folder lookup each screen needs.
//
//   node --test web/src/ui/mailboxScreen.test.mjs
import assert from 'node:assert/strict'
import test from 'node:test'

import { MAILBOX_SCREENS, mailboxForRole, screenAt } from './mailboxScreen.ts'

// The folders Mailbox/get answers for an account whose provider sets special-use
// flags: the role spells Sent with a capital S.
const withRoles = [
  { id: '1', name: 'INBOX', role: 'Inbox', total: 12, unread: 3 },
  { id: '2', name: 'Sent', role: 'Sent', total: 4, unread: 0 },
  { id: '3', name: 'Work', total: 2, unread: 2 },
]

test('each fixed row draws a screen of its own', () => {
  assert.deepEqual(
    MAILBOX_SCREENS.map((screen) => screen.path),
    ['/starred', '/sent'],
  )
  assert.equal(screenAt('/starred')?.label, 'Starred')
  assert.equal(screenAt('/sent')?.label, 'Sent')
  // The wildcard route's sentence is the one the defect showed. Neither screen
  // may fall back to it.
  for (const screen of MAILBOX_SCREENS) {
    assert.notEqual(screenAt(screen.path)?.empty, 'Nothing at this address.')
    assert.match(screen.empty, /\S/)
  }
})

test('an address with no screen is not one of them', () => {
  assert.equal(screenAt('/drafts'), undefined)
  assert.equal(screenAt('/'), undefined)
})

test('Starred is the flag and no folder, Sent is the role', () => {
  assert.equal(screenAt('/starred')?.starred, true)
  assert.equal(screenAt('/starred')?.role, undefined)
  assert.equal(screenAt('/sent')?.role, 'sent')
  assert.equal(screenAt('/sent')?.starred, undefined)
})

test('the Sent folder is found by its role, whatever case the server spells it in', () => {
  assert.equal(mailboxForRole(withRoles, 'sent')?.id, '2')
  assert.equal(mailboxForRole(withRoles, 'SENT')?.id, '2')
})

test('the Sent folder is found by its name when the server sets no role', () => {
  const nameOnly = [
    { id: '1', name: 'INBOX', total: 1, unread: 1 },
    { id: '7', name: 'Sent Items', total: 0, unread: 0 },
  ]
  assert.equal(mailboxForRole(nameOnly, 'sent')?.id, '7')
})

test('an account with no Sent folder answers none, so the list shows its empty state', () => {
  const none = [{ id: '1', name: 'INBOX', total: 1, unread: 1 }]
  assert.equal(mailboxForRole(none, 'sent'), undefined)
  // A folder called Sent in another case is still that folder.
  assert.equal(mailboxForRole([{ id: '9', name: 'sent', total: 0, unread: 0 }], 'sent')?.id, '9')
  // Another role is never the Sent folder.
  assert.equal(mailboxForRole(withRoles, ''), undefined)
  assert.equal(mailboxForRole([{ id: '4', name: 'Sent', role: 'Drafts', total: 0, unread: 0 }], 'sent'), undefined)
})
