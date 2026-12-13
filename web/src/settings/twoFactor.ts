// Settings → Security (#133): what the screen knows about the second step, and
// the ten recovery codes that exist once.
//
// ── The three things this file exists to keep true ─────────────────────────
// 1. **The screen says what the server said, and nothing else.** `unknown` is a
//    page that has not asked yet; `on` and `off` are answers to
//    `GET /api/auth/twofactor`. Nothing here infers `off` from an absence, and a
//    fresh load reads the state instead of guessing it (#133). Before this route
//    existed the page could only say "not known here", which on a security screen
//    is the wrong answer to the one question a person opens it to ask.
// 2. **The recovery codes are shown once.** The server keeps their digests and
//    answers the plain codes exactly once, in the `confirm` answer. They reach the
//    screen only through an event that a pending `confirm` produced, and
//    `dismissed` throws them away for good. The *count* is readable later, which is
//    how the page says how many are left without ever showing one again.
// 3. **A late answer cannot land on the wrong panel.** Read, begin, confirm,
//    disable and their failures are only applied while the matching request is
//    pending, so an answer from a state the person has left behind is dropped
//    instead of drawing a QR over the codes, or a stale count over a fresh one.
//
// The reducer is pure and holds no fetch, so `twoFactor.test.mjs` drives every
// path without a browser and without a server.

import type { TwoFactorEnrolment, TwoFactorStatus } from '../auth/api'

/**
 * What the screen knows about the second step. `unknown` is a page that has not
 * read the state yet; `on` and `off` are the server's own answers.
 */
export type SecondStep = 'unknown' | 'on' | 'off'

/** The request in flight, if any. One at a time: a second click waits. */
export type TwoFactorPending = 'read' | 'begin' | 'confirm' | 'disable' | null

export type TwoFactorState = {
  step: SecondStep
  /**
   * How many recovery codes the account can still use, as the last read answered.
   * Null means nobody asked: the number is never invented.
   */
  recoveryCodesRemaining: number | null
  /** The staged secret: the QR and the key, from Begin until Confirm answers. */
  enrolment: TwoFactorEnrolment | null
  /** The recovery codes, only between Confirm and the person's dismissal. */
  recoveryCodes: readonly string[] | null
  pending: TwoFactorPending
  error: string
}

export const INITIAL_STATE: TwoFactorState = {
  step: 'unknown',
  recoveryCodesRemaining: null,
  enrolment: null,
  recoveryCodes: null,
  pending: null,
  error: '',
}

export type TwoFactorEvent =
  /** The page opened, or a panel closed: ask the server what is true now. */
  | { kind: 'read' }
  /** The server's answer: the state, and how many recovery codes are left. */
  | { kind: 'state'; status: TwoFactorStatus }
  /** The person pressed Begin. */
  | { kind: 'begin' }
  | { kind: 'begun'; enrolment: TwoFactorEnrolment }
  /** The person submitted a code for the secret on screen. */
  | { kind: 'confirm' }
  | { kind: 'confirmed'; recoveryCodes: readonly string[] }
  /** The person asked to turn the second step off. */
  | { kind: 'disable' }
  /** A request failed, with the server's sentence. */
  | { kind: 'failed'; message: string }
  /** The codes have been copied or written down; forget them. */
  | { kind: 'dismissed' }
  /** Leave the enrolment panel without confirming anything. */
  | { kind: 'cancel' }

/**
 * The next state. Every guard below is one of the three promises above, so the
 * comment on a guard says which.
 */
export function reduce(state: TwoFactorState, event: TwoFactorEvent): TwoFactorState {
  const busy = state.pending !== null

  switch (event.kind) {
    case 'read':
      // Promise 1: a read can start whenever nothing else is running. Asking
      // again while a request is in flight would race two answers into one panel.
      return busy ? state : { ...state, pending: 'read', error: '' }

    case 'state':
      // Promise 3: only the answer to the question this panel asked is applied.
      if (state.pending !== 'read' && state.pending !== 'disable') return state
      // Promise 1: the two claims that follow from a read, and no others. A
      // disable clears the staged secret with the factor it turned off.
      return {
        ...state,
        step: event.status.enabled ? 'on' : 'off',
        recoveryCodesRemaining: event.status.recoveryCodesRemaining,
        enrolment: state.pending === 'disable' ? null : state.enrolment,
        pending: null,
        error: '',
      }

    case 'begin':
      // One request at a time: a second Begin while one runs would stage a secret
      // the person never saw, and the QR would then be one the server replaced.
      // Nor while the recovery codes are on screen: a staged secret beside them
      // would be a panel that shows a QR over the only copy of the codes.
      if (busy || state.recoveryCodes !== null) return state
      return { ...state, pending: 'begin', error: '' }

    case 'begun':
      if (state.pending !== 'begin') return state
      // A staged secret is not a second factor: the account still opens with its
      // password until a code proves the secret, so `step` stays as it was. The
      // panel says what beginning again does to a factor that is already on.
      return { ...state, pending: null, enrolment: event.enrolment, error: '' }

    case 'confirm':
      // Nothing to prove without a staged secret, so the request is not made.
      if (busy || state.enrolment === null) return state
      return { ...state, pending: 'confirm', error: '' }

    case 'confirmed':
      // Promise 2 and 3 together: codes arrive only for the confirm the person is
      // waiting on, and only while its enrolment is the one on screen.
      if (state.pending !== 'confirm' || state.enrolment === null) return state
      return {
        step: 'on',
        // A confirmed enrolment answers ten fresh codes, so the count is known
        // without a second request.
        recoveryCodesRemaining: event.recoveryCodes.length,
        enrolment: null,
        recoveryCodes: event.recoveryCodes,
        pending: null,
        error: '',
      }

    case 'disable':
      // Turning it off needs a current code, so there is nothing to ask for until
      // one is typed; the screen keeps its own field for that.
      if (busy || state.step !== 'on') return state
      return { ...state, pending: 'disable', error: '' }

    case 'failed':
      if (state.pending === null) return state
      // The staged secret survives a wrong code on purpose: the server reuses it,
      // so the QR the person already scanned is still the one to scan.
      return { ...state, pending: null, error: event.message }

    case 'dismissed':
      return state.recoveryCodes === null ? state : { ...state, recoveryCodes: null }

    case 'cancel':
      // A cancelled enrolment may have left the account with a suspended factor,
      // so the panel does not pretend to know: it reads the state again.
      return { ...state, enrolment: null, pending: 'read', error: '' }
  }
}

/**
 * The sentence the codes are shown under. It is a promise, not a hint, so it is
 * written once here and the screen renders this same string.
 */
export function codesOnce(count: number): string {
  return (
    `These ${count} recovery codes are the only copy that will ever exist. ` +
    'The server keeps a fingerprint of each one, and nothing can turn a fingerprint back into a ' +
    'code, so a lost set is replaced, never shown again.'
  )
}

/** The codes as one block of text, for the copy button. */
export function codesAsText(codes: readonly string[]): string {
  return codes.join('\n')
}

/** A page that has not read the state yet. It never says the factor is off. */
export const CANNOT_READ =
  'Reading whether the second step is on. Until the server answers, this page does not know.'

/** The server said the factor is on. */
export const SWITCHED_ON_HERE = 'Signing in now asks for a six-digit code after the password.'

/** The server said the factor is off, or it was turned off in this visit. */
export const SWITCHED_OFF =
  'This account signs in with its password alone. Turning the second step on takes two minutes and ' +
  'one authenticator app.'

/** Beginning again suspends the factor that is on, until the new secret is proved. */
export const BEGIN_AGAIN_SUSPENDS =
  'Beginning again stages a new secret and suspends the second step until you confirm it. ' +
  'Signing in asks for no code in between, and your current recovery codes stop working when the ' +
  'new secret is confirmed.'

/** Turning the factor off needs a current code, and says so on the button. */
export const DISABLE_NEEDS_CODE =
  'Enter a six-digit code from your authenticator app, or one of your recovery codes, to turn the ' +
  'second step off. Every other browser you are signed in on stays signed in.'

/** How many recovery codes are left, said without ever showing one again. */
export function codesLeft(remaining: number | null): string {
  if (remaining === null) return 'No read yet, so this page cannot say how many are left.'
  if (remaining === 0) {
    return 'No recovery codes left. Begin again to get ten new ones, which replaces the second step.'
  }
  if (remaining === 1) return '1 recovery code left. A lost phone needs one of them.'
  return `${remaining} recovery codes left. A lost phone needs one of them.`
}

/** The password form's own sentences, so the screen and its test read the same. */
export const PASSWORD_CHANGED =
  'Password changed. Every other browser you were signed in on has been signed out.'

export const PASSWORD_UNCHANGED =
  'Changing your password signs out every other browser you are signed in on. This one stays signed in.'

/**
 * Why the password change exists, in one sentence: the owner signed in with a
 * temporary password that was handed over in a message, so it has to be replaced.
 */
export const WHY_CHANGE_PASSWORD =
  'A password that reached you in a message is one somebody else may have read. Set your own here, ' +
  'and every other browser signed in with the old one stops answering.'
