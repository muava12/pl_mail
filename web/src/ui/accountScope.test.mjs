// Which account a page is showing, and which account a link carries (#246).
//
//   node --test web/src/ui/accountScope.test.mjs
//
// The two rules here are the ones the sidebar's highlight and every mail read hang
// on, so they are tested away from React: what `?account=N` means, and what a link
// built from it says.
import assert from 'node:assert/strict'
import test from 'node:test'

import { accountFromParam, currentAccount, withAccount } from './accountScope.ts'

const accounts = [
  { id: 1, label: 'Main', address: 'owner@plmail.test', primary: true, colorIndex: 0, mailEnabled: true, expanded: false },
  { id: 2, label: '', address: 'owner@work.test', primary: false, colorIndex: 3, mailEnabled: false, expanded: true },
]

test('a named account reads out of the address, and anything else names none', () => {
  assert.equal(accountFromParam('2'), 2)
  assert.equal(accountFromParam('  1  '), 1)
  assert.equal(accountFromParam('0'), null)
  assert.equal(accountFromParam('-3'), null)
  assert.equal(accountFromParam('2.5'), 2)
  assert.equal(accountFromParam('nonsense'), null)
  assert.equal(accountFromParam(''), null)
  assert.equal(accountFromParam(null), null)
  assert.equal(accountFromParam(undefined), null)
})

test('the account the page shows is the named one, else the primary one', () => {
  assert.equal(currentAccount('2', accounts), 2)
  assert.equal(currentAccount('  1  ', accounts), 1)
  // A stale link to somebody else's account, or to one that is gone, is the
  // primary account: the server answers the primary one for a request that names
  // none, so the highlight must agree with the mail on screen.
  assert.equal(currentAccount('99', accounts), 1)
  assert.equal(currentAccount('nonsense', accounts), 1)
  assert.equal(currentAccount(null, accounts), 1)
  assert.equal(currentAccount('', accounts), 1)
  // A person whose primary flag moved: the first row is what the server reads.
  const withoutPrimary = accounts.map((account) => ({ ...account, primary: false }))
  assert.equal(currentAccount(null, withoutPrimary), 1)
  assert.equal(currentAccount('2', []), null)
})

test('a link carries the account, and an unnamed account is not frozen into it', () => {
  assert.equal(withAccount('/threads/9', 2), '/threads/9?account=2')
  assert.equal(withAccount('/api/mail/list?mailbox=7', 2), '/api/mail/list?mailbox=7&account=2')
  assert.equal(withAccount('/', 1), '/?account=1')
  // The primary account is what the server answers anyway, so a link from it stays
  // the plain address it always was.
  assert.equal(withAccount('/threads/9', null), '/threads/9')
  assert.equal(withAccount('/threads/9', undefined), '/threads/9')
})
