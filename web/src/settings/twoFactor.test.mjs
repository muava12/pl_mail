// Settings → Security (#121): the state machine, without a browser.
//
//   node --test web/src/settings/twoFactor.test.mjs
//
// What this proves, and why each one is worth a test:
//
//   1. A fresh load knows nothing, and the screen cannot be made to claim the
//      factor is off. No route reads the setting back, so `off` would be a guess,
//      and a guessed `off` on a security page is a lie about the account.
//   2. The recovery codes arrive only in the answer to a confirm the person is
//      waiting on, are shown exactly as the server sent them, and are gone for
//      good once dismissed. The server keeps digests, so a second showing is not
//      a lost code but a broken promise.
//   3. A late answer cannot land on a panel that replaced it: an answer from an
//      enrolment the person left behind is dropped.
//
// The fixtures below are invented codes and an invented secret. A real one is the
// owner's, and never belongs in a repository.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  CANNOT_READ,
  INITIAL_STATE,
  NO_DISABLE_ROUTE,
  SWITCHED_ON_HERE,
  codesAsText,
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

/** Run a list of events from a state. */
function run(events, start = INITIAL_STATE) {
  return events.reduce(reduce, start)
}

/** Every event kind, so a property can be stated over all of them. */
const EVENTS = [
  { kind: 'begin' },
  { kind: 'begun', enrolment: ENROLMENT },
  { kind: 'confirm' },
  { kind: 'confirmed', recoveryCodes: CODES },
  { kind: 'failed', message: 'That code is not valid.' },
  { kind: 'dismissed' },
  { kind: 'cancel' },
]

test('a fresh load knows nothing about the second step', () => {
  assert.equal(INITIAL_STATE.step, 'unknown')
  assert.equal(INITIAL_STATE.enrolment, null)
  assert.equal(INITIAL_STATE.recoveryCodes, null)
  assert.equal(INITIAL_STATE.pending, null)
  assert.equal(INITIAL_STATE.error, '')

  // The two sentences it can say, and the one it never says.
  assert.match(CANNOT_READ, /cannot read/)
  assert.match(SWITCHED_ON_HERE, /Switched on in this visit/)
  assert.doesNotMatch(CANNOT_READ, /\bis off\b/)
})

test('no sequence of events can make the screen claim the factor is off', () => {
  // All 7^3 = 343 paths of length three, from a fresh load and from a confirmed
  // one, checked against the two invariants that matter:
  //
  //   * `step` is only ever `unknown` or `on` — there is no third answer;
  //   * codes on screen imply a confirmed enrolment that is no longer staging a
  //     secret, so the panel can never show codes next to a QR.
  const seeds = [INITIAL_STATE, run([{ kind: 'begin' }, { kind: 'begun', enrolment: ENROLMENT }])]

  for (const seed of seeds) {
    for (const a of EVENTS) {
      for (const b of EVENTS) {
        for (const c of EVENTS) {
          const state = run([a, b, c], seed)
          assert.ok(['unknown', 'on'].includes(state.step), `step became ${state.step}`)
          if (state.recoveryCodes !== null) {
            assert.equal(state.step, 'on', 'codes are on screen without a confirmed enrolment')
            assert.equal(state.enrolment, null, 'codes and a QR share the page')
          }
        }
      }
    }
  }
})

test('begin stages the secret and claims nothing more', () => {
  const asked = reduce(INITIAL_STATE, { kind: 'begin' })
  assert.equal(asked.pending, 'begin')

  const staged = reduce(asked, { kind: 'begun', enrolment: ENROLMENT })
  assert.equal(staged.pending, null)
  assert.deepEqual(staged.enrolment, ENROLMENT)
  // A staged secret the server has not proved is not a second factor yet.
  assert.equal(staged.step, 'unknown')
  assert.equal(staged.recoveryCodes, null)
})

test('a second click while a request runs changes nothing', () => {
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

test('the once-only promise is one sentence, written once', () => {
  const sentence = codesOnce(10)
  assert.match(sentence, /10 recovery codes/)
  assert.match(sentence, /only copy/)
  assert.match(sentence, /never shown again/)
  // No second copy of the sentence in the screen: the panel renders this one.
  const screen = read('./Security.tsx')
  assert.equal(screen.includes('codesOnce('), true, 'Security.tsx does not render the once-only sentence')
})

test('the screen calls the two routes that exist, and offers no disable submit', () => {
  const screen = read('./Security.tsx')

  assert.equal(screen.includes('api.beginTwoFactor()'), true, 'begin is not the api call that exists')
  assert.equal(screen.includes('api.confirmTwoFactor('), true, 'confirm is not the api call that exists')

  // No hand-rolled request beside the two the api module holds, and nothing that
  // would answer a person with a route the server does not have.
  assert.equal(/\/api\//.test(screen), false, 'Security.tsx builds an api path itself')
  assert.equal(/method:\s*'DELETE'/.test(screen), false, 'Security.tsx sends a request the server has no route for')

  // The disable control asks for a current code first, and says it cannot work.
  assert.equal(screen.includes('data-testid="two-factor-disable-code"'), true, 'no field for the current code')
  assert.match(NO_DISABLE_ROUTE, /does not have yet/)
  assert.match(NO_DISABLE_ROUTE, /stays off/)
})
