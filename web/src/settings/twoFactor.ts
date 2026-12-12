// Settings → Security (#121): what the screen can prove about the second step,
// and the ten recovery codes that exist once.
//
// ── The three things this file exists to keep true ─────────────────────────
// 1. **Nothing here claims the factor is off.** No route reads the setting back:
//    `/api/two-factor/begin` stages a secret (and, on an account that already has
//    one, suspends the prompt until the new one is proved), and `confirm` is the
//    only answer that says anything about the state. So a fresh page load knows
//    `unknown`, and a confirmed enrolment knows `on`. There is no `off`, because
//    a page that guessed it would be the one lie this screen could tell.
// 2. **The recovery codes are shown once.** The server keeps their digests and
//    answers the plain codes exactly once, in the `confirm` answer. They reach the
//    screen only through an event that a pending `confirm` produced, and
//    `dismissed` throws them away for good. A second confirm can mint a new set —
//    that is a new enrolment — but the set from this one never comes back.
// 3. **A late answer cannot land on the wrong panel.** Begin, confirm and their
//    failures are only applied while the matching request is pending, so an answer
//    from an enrolment the person has left behind is dropped instead of drawing a
//    QR over the codes or codes over nothing.
//
// The reducer is pure and holds no fetch, so `twoFactor.test.mjs` drives every
// path without a browser and without a server.

import type { TwoFactorEnrolment } from '../auth/api'

/**
 * What the screen knows about the second step. `on` means a confirm answered in
 * this visit; `unknown` means nobody asked the server, which is every page load.
 */
export type SecondStep = 'unknown' | 'on'

/** The request in flight, if any. One at a time: a second click waits. */
export type TwoFactorPending = 'begin' | 'confirm' | null

export type TwoFactorState = {
  step: SecondStep
  /** The staged secret: the QR and the key, from Begin until Confirm answers. */
  enrolment: TwoFactorEnrolment | null
  /** The recovery codes, only between Confirm and the person's dismissal. */
  recoveryCodes: readonly string[] | null
  pending: TwoFactorPending
  error: string
}

export const INITIAL_STATE: TwoFactorState = {
  step: 'unknown',
  enrolment: null,
  recoveryCodes: null,
  pending: null,
  error: '',
}

export type TwoFactorEvent =
  /** The person pressed Begin. */
  | { kind: 'begin' }
  | { kind: 'begun'; enrolment: TwoFactorEnrolment }
  /** The person submitted a code for the secret on screen. */
  | { kind: 'confirm' }
  | { kind: 'confirmed'; recoveryCodes: readonly string[] }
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
    case 'begin':
      // One request at a time: a second Begin while one runs would stage a secret
      // the person never saw, and the QR would then be one the server replaced.
      return busy ? state : { ...state, pending: 'begin', error: '' }

    case 'begun':
      if (state.pending !== 'begin') return state
      // A staged secret is not a second factor: the account still opens with its
      // password until a code proves the secret, so `step` stays as it was.
      return { ...state, pending: null, enrolment: event.enrolment, error: '' }

    case 'confirm':
      // Nothing to prove without a staged secret, so the request is not made.
      if (busy || state.enrolment === null) return state
      return { ...state, pending: 'confirm', error: '' }

    case 'confirmed':
      // Promise 2 and 3 together: codes arrive only for the confirm the person is
      // waiting on, and only while its enrolment is the one on screen.
      if (state.pending !== 'confirm' || state.enrolment === null) return state
      return { step: 'on', enrolment: null, recoveryCodes: event.recoveryCodes, pending: null, error: '' }

    case 'failed':
      if (state.pending === null) return state
      // The staged secret survives a wrong code on purpose: the server reuses it,
      // so the QR the person already scanned is still the one to scan.
      return { ...state, pending: null, error: event.message }

    case 'dismissed':
      return state.recoveryCodes === null ? state : { ...state, recoveryCodes: null }

    case 'cancel':
      return { ...state, enrolment: null, pending: null, error: '' }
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

/**
 * Why a fresh load cannot say whether the factor is on. Stated on the screen
 * rather than hidden, because the alternative is guessing.
 */
export const CANNOT_READ =
  'This page cannot read the setting back from the server, so it does not know whether the second ' +
  'step is on. A sign-in that asked for six digits means it is on.'

/** Said once the factor was switched on in this visit. */
export const SWITCHED_ON_HERE = 'Switched on in this visit. Signing in now asks for a six-digit code.'

/**
 * Turning the factor off needs a code, and needs a route the server does not
 * have yet. The panel shows the field and keeps the button off rather than
 * offering a submit that can only fail.
 */
export const NO_DISABLE_ROUTE =
  'Turning the second step off needs a route the server does not have yet, so this button stays off. ' +
  'Beginning again stages a new secret and suspends the prompt until that secret is confirmed.'

/** What the field says the server will not accept yet. */
export const DISABLE_UNAVAILABLE = 'Not available yet'
