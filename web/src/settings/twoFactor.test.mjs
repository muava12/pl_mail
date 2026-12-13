// Settings → Security (#133): the state machine, without a browser.
//
//   node --test web/src/settings/twoFactor.test.mjs
//
// What this proves, and why each one is worth a test:
//
//   1. The screen says what the server said. `off` exists only as the answer to
//      GET /api/auth/twofactor, so a page that guessed it would be the one lie a
//      security screen can tell. Before #133 there was no such route and the page
//      could only say "not known here".
//   2. The recovery codes arrive only in the answer to a confirm the person is
//      waiting on, are shown exactly as the server sent them, and are gone for
//      good once dismissed. The *count* is readable later; a code never is again.
//   3. A late answer cannot land on a panel that replaced it: an answer from a
//      state the person left behind is dropped.
//   4. Turning the factor off needs a current code, needs the factor on, and a
//      refusal leaves the account exactly as it was.
//
// The fixtures below are invented codes and an invented secret. A real one is the
// owner's, and never belongs in a repository.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  CANNOT_READ,
  INITIAL_STATE,
  SWITCHED_OFF,
  SWITCHED_ON_HERE,
  codesAsText,
  codesLeft,
  codesOnce,
  reduce,
} from './twoFactor.ts'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

/** What the server answers to begin: an invented URI, PNG and key. */
const ENROLMENT = {
  otpauthUrl: 'otpauth://totp/plMail:owner@example.test?secret=JBSWY3DPEHPK3PXP&issuer=plMail',
  qr: 'data:image/png;base64,iVBORw0KGgoAAAANSUhEUg==',
  secret: 'JBSWY3DPEHPK3PXP',
}

/** Ten invented codes, one per index so a reorder or a truncation is visible. */
const CODES = Array.from({ length: 10 }, (_, index) => `test-c0de-${String(index).padStart(2, '0')}-aaaa`)

/** The two answers GET /api/auth/twofactor can give. */
const ON = { enabled: true, recoveryCodesRemaining: 9 }
const OFF = { enabled: false, recoveryCodesRemaining: 0 }

/** Run a list of events from a state. */
function run(events, start = INITIAL_STATE) {
  return events.reduce(reduce, start)
}

/** Every event kind, so a property can be stated over all of them. */
const EVENTS = [
  { kind: 'read' },
  { kind: 'state', status: ON },
  { kind: 'begin' },
  { kind: 'begun', enrolment: ENROLMENT },
  { kind: 'confirm' },
  { kind: 'confirmed', recoveryCodes: CODES },
  { kind: 'disable' },
  { kind: 'failed', message: 'That code is not valid.' },
  { kind: 'dismissed' },
  { kind: 'cancel' },
]

test('a fresh load knows nothing, and says so instead of guessing', () => {
  assert.equal(INITIAL_STATE.step, 'unknown')
  assert.equal(INITIAL_STATE.recoveryCodesRemaining, null)
  assert.equal(INITIAL_STATE.enrolment, null)
  assert.equal(INITIAL_STATE.recoveryCodes, null)
  assert.equal(INITIAL_STATE.pending, null)
  assert.equal(INITIAL_STATE.error, '')

  // The three sentences it can say, and the one it never says.
  assert.match(CANNOT_READ, /does not know/)
  assert.match(SWITCHED_ON_HERE, /six-digit code/)
  assert.match(SWITCHED_OFF, /password alone/)
  assert.doesNotMatch(CANNOT_READ, /\bis off\b/)
})

test('an answer nobody asked for cannot claim the factor is off', () => {
  // A stray response, from a request made in another tab or before a reload, is
  // dropped: the panel only draws the answer to the question it asked.
  assert.deepEqual(reduce(INITIAL_STATE, { kind: 'state', status: OFF }), INITIAL_STATE)

  const staged = run([{ kind: 'begin' }, { kind: 'begun', enrolment: ENROLMENT }])
  assert.deepEqual(reduce(staged, { kind: 'state', status: ON }), staged)
})

test('off exists only as the answer to a read', () => {
  // All 10^3 = 1000 paths of length three, from a fresh load and from a confirmed
  // one, with every event except the two that carry a server answer. No path can
  // reach `off`, and codes on screen still imply a confirmed enrolment.
  const withoutAnswers = EVENTS.filter((event) => event.kind !== 'state')
  const seeds = [
    INITIAL_STATE,
    run([{ kind: 'read' }, { kind: 'state', status: ON }]),
    run([{ kind: 'begin' }, { kind: 'begun', enrolment: ENROLMENT }, { kind: 'confirm' }, { kind: 'confirmed', recoveryCodes: CODES }]),
  ]

  for (const seed of seeds) {
    for (const a of withoutAnswers) {
      for (const b of withoutAnswers) {
        for (const c of withoutAnswers) {
          const state = run([a, b, c], seed)
          assert.notEqual(state.step, 'off', `a path without a read claimed the factor is off: ${a.kind}, ${b.kind}, ${c.kind}`)
          if (state.recoveryCodes !== null) {
            assert.equal(state.step, 'on', 'codes are on screen without a confirmed enrolment')
            assert.equal(state.enrolment, null, 'codes and a QR share the page')
          }
        }
      }
    }
  }
})

test('a read draws the state the server answered, with the codes it can still use', () => {
  const reading = reduce(INITIAL_STATE, { kind: 'read' })
  assert.equal(reading.pending, 'read')

  const on = reduce(reading, { kind: 'state', status: ON })
  assert.equal(on.pending, null)
  assert.equal(on.step, 'on')
  assert.equal(on.recoveryCodesRemaining, 9)
  // The count is the server's. Nothing here invents a code it has not been sent.
  assert.equal(on.recoveryCodes, null)

  const off = reduce(reduce(INITIAL_STATE, { kind: 'read' }), { kind: 'state', status: OFF })
  assert.equal(off.step, 'off')
  assert.equal(off.recoveryCodesRemaining, 0)
})

test('begin stages the secret and claims nothing more', () => {
  const asked = reduce(INITIAL_STATE, { kind: 'begin' })
  assert.equal(asked.pending, 'begin')

  const staged = reduce(asked, { kind: 'begun', enrolment: ENROLMENT })
  assert.equal(staged.pending, null)
  assert.deepEqual(staged.enrolment, ENROLMENT)
  // A staged secret the server has not proved is not a second factor yet, and a
  // screen that said otherwise would be wrong in the one direction that matters.
  assert.equal(staged.step, 'unknown')
  assert.equal(staged.recoveryCodes, null)
})

test('a second click while a request runs changes nothing', () => {
  const reading = reduce(INITIAL_STATE, { kind: 'read' })
  assert.deepEqual(reduce(reading, { kind: 'read' }), reading)

  const asked = reduce(INITIAL_STATE, { kind: 'begin' })
  assert.deepEqual(reduce(asked, { kind: 'begin' }), asked)

  const confirming = reduce(
    reduce(asked, { kind: 'begun', enrolment: ENROLMENT }),
    { kind: 'confirm' },
  )
  assert.equal(confirming.pending, 'confirm')
  assert.deepEqual(reduce(confirming, { kind: 'confirm' }), confirming)
  assert.deepEqual(reduce(confirming, { kind: 'begin' }), confirming)
})

test('the screen never asks the server to confirm a secret it has not staged', () => {
  assert.deepEqual(reduce(INITIAL_STATE, { kind: 'confirm' }), INITIAL_STATE)

  // ... and after the person left the panel, the same click does nothing again.
  const cancelled = run([
    { kind: 'begin' },
    { kind: 'begun', enrolment: ENROLMENT },
    { kind: 'confirm' },
    { kind: 'cancel' },
  ])
  assert.deepEqual(reduce(cancelled, { kind: 'confirm' }), cancelled)

  // A cancelled enrolment may have left the factor suspended, so the panel asks
  // again rather than keeping the claim it had.
  assert.equal(cancelled.pending, 'read')
  assert.equal(cancelled.enrolment, null)
})

test('the recovery codes arrive only for the confirm that asked for them', () => {
  const staged = run([{ kind: 'begin' }, { kind: 'begun', enrolment: ENROLMENT }])

  // An answer nobody is waiting for is dropped, which is what a late response
  // from an abandoned enrolment looks like.
  const stray = reduce(staged, { kind: 'confirmed', recoveryCodes: CODES })
  assert.equal(stray.recoveryCodes, null)
  assert.equal(stray.step, 'unknown')

  const asked = reduce(staged, { kind: 'confirm' })
  const confirmed = reduce(asked, { kind: 'confirmed', recoveryCodes: CODES })

  assert.equal(confirmed.step, 'on')
  assert.equal(confirmed.enrolment, null)
  assert.equal(confirmed.pending, null)
  assert.deepEqual(confirmed.recoveryCodes, CODES)
  // Ten fresh codes, so the count is known without a second request.
  assert.equal(confirmed.recoveryCodesRemaining, CODES.length)
})

test('the codes are the answer, whole and in the order the server sent them', () => {
  const confirmed = run([
    { kind: 'begin' },
    { kind: 'begun', enrolment: ENROLMENT },
    { kind: 'confirm' },
    { kind: 'confirmed', recoveryCodes: CODES },
  ])

  assert.equal(confirmed.recoveryCodes.length, CODES.length)
  assert.deepEqual([...confirmed.recoveryCodes], [...CODES])
  // The copy button hands over every one of them, one per line.
  assert.equal(codesAsText(confirmed.recoveryCodes).split('\n').length, CODES.length)
  assert.equal(codesAsText(confirmed.recoveryCodes), CODES.join('\n'))
})

test('dismissing the codes forgets them for good', () => {
  const shown = run([
    { kind: 'begin' },
    { kind: 'begun', enrolment: ENROLMENT },
    { kind: 'confirm' },
    { kind: 'confirmed', recoveryCodes: CODES },
  ])

  const dismissed = reduce(shown, { kind: 'dismissed' })
  assert.equal(dismissed.recoveryCodes, null)
  // The factor stays on: dismissing the codes is not undoing the enrolment.
  assert.equal(dismissed.step, 'on')

  // Every event, and every answer the first enrolment could still send late,
  // leaves them gone. Only a new enrolment confirmed again mints a new set, which
  // is the server's decision and not this screen's.
  for (const event of EVENTS) {
    assert.equal(reduce(dismissed, event).recoveryCodes, null, `"${event.kind}" brought the codes back`)
  }

  // The count survives the dismissal: how many are left is not a secret.
  assert.equal(dismissed.recoveryCodesRemaining, CODES.length)
})

test('a wrong code keeps the QR on screen, and says why', () => {
  const failed = run([
    { kind: 'begin' },
    { kind: 'begun', enrolment: ENROLMENT },
    { kind: 'confirm' },
    { kind: 'failed', message: 'That code is not valid.' },
  ])

  // The server reuses a staged secret, so the QR the person scanned still stands.
  assert.deepEqual(failed.enrolment, ENROLMENT)
  assert.equal(failed.pending, null)
  assert.equal(failed.error, 'That code is not valid.')
  assert.equal(failed.step, 'unknown')
})

test('turning it off needs the factor on, and a refusal leaves it on', () => {
  // Nothing to turn off: the click is not a request.
  assert.deepEqual(reduce(INITIAL_STATE, { kind: 'disable' }), INITIAL_STATE)
  const off = run([{ kind: 'read' }, { kind: 'state', status: OFF }])
  assert.deepEqual(reduce(off, { kind: 'disable' }), off)

  const on = run([{ kind: 'read' }, { kind: 'state', status: ON }])
  const asking = reduce(on, { kind: 'disable' })
  assert.equal(asking.pending, 'disable')

  // A wrong code is a 400 with a sentence, and the account is where it was: still
  // on, with the same number of codes.
  const refused = reduce(asking, { kind: 'failed', message: 'That code is not valid.' })
  assert.equal(refused.pending, null)
  assert.equal(refused.step, 'on')
  assert.equal(refused.recoveryCodesRemaining, 9)
  assert.equal(refused.error, 'That code is not valid.')

  // The code was right: the server answers the state it now has.
  const disabled = reduce(asking, { kind: 'state', status: OFF })
  assert.equal(disabled.step, 'off')
  assert.equal(disabled.recoveryCodesRemaining, 0)
  assert.equal(disabled.enrolment, null)
  assert.equal(disabled.pending, null)
})

test('the count is said in words a person can act on', () => {
  assert.match(codesLeft(null), /cannot say/)
  assert.match(codesLeft(0), /No recovery codes left/)
  assert.match(codesLeft(1), /^1 recovery code left/)
  assert.match(codesLeft(9), /^9 recovery codes left/)

  // The once-only promise is one sentence, written once, and the panel renders it.
  const sentence = codesOnce(10)
  assert.match(sentence, /10 recovery codes/)
  assert.match(sentence, /only copy/)
  assert.match(sentence, /never shown again/)
  const screen = read('./Security.tsx')
  assert.equal(screen.includes('codesOnce('), true, 'Security.tsx does not render the once-only sentence')
})

test('the screen reads the state on open and calls the three routes that exist', () => {
  const screen = read('./Security.tsx')

  // #133: the state on load is the server's answer, read on mount.
  assert.match(screen, /api\.twoFactorStatus\(\)/, 'the screen does not read the state')
  assert.match(screen, /useEffect\(/, 'the screen does not read on open')

  assert.equal(screen.includes('api.beginTwoFactor()'), true, 'begin is not the api call that exists')
  assert.equal(screen.includes('api.confirmTwoFactor('), true, 'confirm is not the api call that exists')
  assert.equal(screen.includes('api.disableTwoFactor('), true, 'disable is not the api call that exists')
  assert.equal(screen.includes('api.changePassword('), true, 'the password form calls no route')

  // No hand-rolled request beside the ones the api module holds. The comments may
  // name a route; a quoted path is a request this file built itself.
  assert.equal(/['"`]\/api\//.test(screen), false, 'Security.tsx builds an api path itself')
  assert.equal(/method:\s*'DELETE'/.test(screen), false, 'Security.tsx sends its own DELETE')

  // The disable control needs a current code and says what it will do.
  assert.equal(screen.includes('data-testid="two-factor-disable-code"'), true, 'no field for the current code')
  assert.equal(screen.includes('data-testid="password-submit"'), true, 'no password submit')
})
