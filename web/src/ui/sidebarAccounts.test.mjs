// The ACCOUNTS section is arranged here rather than in the component, so the rules
// the reference's partial decides at render time are tested without a browser.
//
//   node --test web/src/ui/sidebarAccounts.test.mjs
//
// Every case starts from the answer GET /api/mail/sidebar/accounts sends, because
// that is what the page is handed: a list the test built to suit itself would
// prove nothing about the rows.
import assert from 'node:assert/strict'
import test from 'node:test'

import {
  ACCOUNT_COLORS,
  accountColor,
  accountHref,
  accountName,
  accountRows,
  accountToggleLabel,
  expandedIds,
} from './sidebarAccounts.ts'

const accounts = [
  {
    id: 1,
    label: 'Main',
    address: 'owner@plmail.test',
    primary: true,
    colorIndex: 0,
    mailEnabled: true,
    expanded: false,
  },
  {
    id: 2,
    label: '',
    address: 'owner@work.test',
    primary: false,
    colorIndex: 3,
    mailEnabled: false,
    expanded: true,
  },
]

test('one row per account, in the order the server sent them', () => {
  const rows = accountRows(accounts, 1)
  assert.equal(rows.length, 2)
  assert.deepEqual(rows.map((row) => row.id), [1, 2])
})

test('a row with no name of its own reads as its address', () => {
  assert.equal(accountName(accounts[0]), 'Main')
  assert.equal(accountName(accounts[1]), 'owner@work.test')
  assert.equal(accountName({ ...accounts[1], label: '   ' }), 'owner@work.test')
  assert.equal(accountName({ ...accounts[0], label: '  Work  ' }), 'Work')
})

test('the name goes to that account, with the account in the URL', () => {
  assert.equal(accountHref(accounts[0]), '/?account=1')
  const rows = accountRows(accounts, 2)
  assert.equal(rows[1].href, '/?account=2')
})

test('the row the address names is the one highlighted, and only that one', () => {
  const first = accountRows(accounts, 1)
  assert.equal(first[0].active, true)
  assert.equal(first[1].active, false)

  const second = accountRows(accounts, 2)
  assert.equal(second[0].active, false)
  assert.equal(second[1].active, true)

  // Nothing named: no row lights up, rather than the first one pretending.
  assert.deepEqual(
    accountRows(accounts, null).map((row) => row.active),
    [false, false],
  )
})

test('the identity colour is the account colorIndex, clamped into the palette', () => {
  assert.equal(accountColor(accounts[1]), 3)
  assert.equal(accountColor({ ...accounts[0], colorIndex: -4 }), 0)
  assert.equal(accountColor({ ...accounts[0], colorIndex: ACCOUNT_COLORS }), ACCOUNT_COLORS - 1)
  assert.equal(accountColor({ ...accounts[0], colorIndex: 2.7 }), 2)
})

test('an account that is switched off dims, and keeps its colour', () => {
  const rows = accountRows(accounts, 1)
  assert.equal(rows[0].dim, false)
  assert.equal(rows[1].dim, true)
  assert.equal(rows[1].colorIndex, 3)
})

test('each control names its own account, and each folder list has its own id', () => {
  const rows = accountRows(accounts, 1)
  assert.equal(rows[0].openLabel, 'Open the mail of Main')
  assert.equal(rows[1].openLabel, 'Open the mail of owner@work.test')
  assert.equal(rows[0].toggleLabel, 'Show the folders of Main')
  // An open account's control says what pressing it does, which is the state the
  // chevron cannot say on its own to a screen reader.
  assert.equal(rows[1].toggleLabel, 'Hide the folders of owner@work.test')
  assert.deepEqual(
    rows.map((row) => row.foldersId),
    ['account-folders-1', 'account-folders-2'],
  )
  assert.notEqual(rows[0].foldersId, rows[1].foldersId)
})

test('the chevron\'s name follows the state the page is drawing, not the stored one', () => {
  // The label is built from what the chevron shows now, so pressing it changes what
  // a screen reader hears on the next press.
  assert.equal(accountToggleLabel('Main', false), 'Show the folders of Main')
  assert.equal(accountToggleLabel('Main', true), 'Hide the folders of Main')
})

test('the open accounts come back with the rows, so a reload draws them open', () => {
  assert.deepEqual(expandedIds(accounts), [2])
  assert.deepEqual(expandedIds([]), [])
  assert.equal(accountRows(accounts, 1)[1].expanded, true)
})
