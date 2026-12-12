// Settings → Security (#121): the second step at sign-in, set up from here.
//
// ── What this screen is ────────────────────────────────────────────────────
// The page PR #125 left as a Coming soon placeholder. It draws the enrolment the
// server actually has: Begin stages a secret and answers the QR, the same URI as
// a data URI, and the key for anyone who cannot scan; Confirm proves one code and
// answers the ten recovery codes, once; and after that the factor is on for this
// visit. Nothing here reads the server's setting, because no route does — see
// twoFactor.ts, which states what the screen may and may not claim.
//
// ── Where the state comes from ─────────────────────────────────────────────
// One reducer, in twoFactor.ts, tested without a browser. This file is the DOM:
// a click turns into begin or confirm, the answer turns into a reduction of the
// state it belongs to, and the panel draws that state. A request in flight is in
// the state, so a second click cannot stage a secret nobody saw.
//
// The recovery codes are the one thing here that cannot be fetched again. They are
// rendered from the confirm answer and from nowhere else, they go when the person
// says they have them, and no path in this file can bring them back.

import { useState, type FormEvent } from 'react'
import { api } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import {
  CANNOT_READ,
  DISABLE_UNAVAILABLE,
  INITIAL_STATE,
  NO_DISABLE_ROUTE,
  SWITCHED_ON_HERE,
  codesAsText,
  codesOnce,
  reduce,
} from './twoFactor'
import { ticketUrl } from './sections'

type CopyResult = 'idle' | 'done' | 'failed'

export function Security() {
  const [state, setState] = useState(INITIAL_STATE)
  const [code, setCode] = useState('')
  const [offCode, setOffCode] = useState('')
  const [copy, setCopy] = useState<CopyResult>('idle')

  const busy = state.pending !== null

  async function begin() {
    setState((current) => reduce(current, { kind: 'begin' }))
    try {
      const enrolment = await api.beginTwoFactor()
      setState((current) => reduce(current, { kind: 'begun', enrolment }))
      setCode('')
    } catch (err) {
      setState((current) => reduce(current, { kind: 'failed', message: messageOf(err) }))
    }
  }

  async function confirm(event: FormEvent) {
    event.preventDefault()
    if (code.trim() === '') return
    setState((current) => reduce(current, { kind: 'confirm' }))
    try {
      const answer = await api.confirmTwoFactor(code.trim())
      setState((current) => reduce(current, { kind: 'confirmed', recoveryCodes: answer.recoveryCodes }))
      setCode('')
      setCopy('idle')
    } catch (err) {
      setState((current) => reduce(current, { kind: 'failed', message: messageOf(err) }))
    }
  }

  async function copyCodes() {
    if (state.recoveryCodes === null) return
    try {
      await navigator.clipboard.writeText(codesAsText(state.recoveryCodes))
      setCopy('done')
    } catch {
      // A browser that refuses the clipboard is not a failure of the promise: the
      // codes are on screen and selectable, so say that instead.
      setCopy('failed')
    }
  }

  return (
    <section className="pane settings-pane two-factor" data-testid="security-screen" aria-labelledby="security-head">
      <div className="pane-head">
        <h2 className="pane-title" id="security-head">
          Security
        </h2>
      </div>

      <p className="pane-note">
        A six-digit code from an authenticator app, asked for after your password. Mail clients keep
        their app passwords and are never asked for it.
      </p>

      <div className="two-factor-status" data-testid="two-factor-status">
        <span className="two-factor-state">
          Two-step sign-in: {state.step === 'on' ? 'on' : 'not known here'}
        </span>
        <p className="pane-note">{state.step === 'on' ? SWITCHED_ON_HERE : CANNOT_READ}</p>
      </div>

      {state.error === '' ? null : (
        <p className="auth-error" role="alert">
          {state.error}
        </p>
      )}

      {state.recoveryCodes === null ? null : (
        <div className="secret-panel" role="status" data-testid="two-factor-codes">
          <p className="secret-head">{codesOnce(state.recoveryCodes.length)}</p>
          <ol className="recovery-codes">
            {state.recoveryCodes.map((recoveryCode) => (
              <li key={recoveryCode}>
                <code className="secret-value">{recoveryCode}</code>
              </li>
            ))}
          </ol>
          <div className="composer-actions">
            <button className="btn-quiet" type="button" onClick={() => void copyCodes()} data-testid="two-factor-copy">
              {copy === 'done' ? 'Copied' : 'Copy the codes'}
            </button>
            <button
              className="btn-primary"
              type="button"
              onClick={() => {
                setState((current) => reduce(current, { kind: 'dismissed' }))
                setCopy('idle')
              }}
              data-testid="two-factor-codes-done"
            >
              I have saved the codes
            </button>
          </div>
          {copy === 'failed' ? (
            <p className="pane-note">
              This browser refused the clipboard. Select the codes above and copy them by hand.
            </p>
          ) : null}
        </div>
      )}

      {state.enrolment === null ? null : (
        <div className="two-factor-enrolment" data-testid="two-factor-enrolment">
          <ol className="two-factor-steps">
            <li>Install an authenticator app, if you have not got one.</li>
            <li>Scan this code. Can&rsquo;t scan? Enter the key instead.</li>
            <li>Enter the six digits the app shows, and confirm.</li>
          </ol>

          <img
            className="two-factor-qr"
            src={state.enrolment.qr}
            alt="QR code for the authenticator app"
            data-testid="two-factor-qr"
          />

          <details className="two-factor-key">
            <summary>Can&rsquo;t scan? Enter the key instead</summary>
            <code className="secret-value" data-testid="two-factor-secret">
              {state.enrolment.secret}
            </code>
          </details>

          <form className="settings-form" onSubmit={(event) => void confirm(event)}>
            <label className="auth-field">
              <span>Six digits from the app</span>
              <input
                name="code"
                value={code}
                onChange={(event) => setCode(event.target.value)}
                inputMode="numeric"
                autoComplete="one-time-code"
                maxLength={20}
                placeholder="123456"
                data-testid="two-factor-code"
              />
            </label>
            <div className="composer-actions">
              <button
                className="btn-primary"
                type="submit"
                disabled={busy || code.trim() === ''}
                data-testid="two-factor-confirm"
              >
                {state.pending === 'confirm' ? 'Confirming…' : 'Confirm'}
              </button>
              <button
                className="btn-quiet"
                type="button"
                onClick={() => setState((current) => reduce(current, { kind: 'cancel' }))}
                data-testid="two-factor-cancel"
              >
                Cancel
              </button>
            </div>
          </form>
        </div>
      )}

      {state.enrolment !== null || state.recoveryCodes !== null ? null : (
        <div className="composer-actions">
          <button
            className="btn-primary"
            type="button"
            disabled={busy}
            onClick={() => void begin()}
            data-testid="two-factor-begin"
          >
            {state.pending === 'begin' ? 'Starting…' : state.step === 'on' ? 'Begin again' : 'Begin'}
          </button>
        </div>
      )}

      {state.step === 'on' ? (
        // The reference asks for a current code before it turns the factor off,
        // and so does this. The server has no route for it yet, so the field is
        // here and the button stays off: a submit that can only fail is worse than
        // a control that says why it cannot work.
        <div className="two-factor-disable">
          <h3 className="pane-subtitle">Turn it off</h3>
          <p className="pane-note" id="two-factor-disable-why">
            {NO_DISABLE_ROUTE}
          </p>
          <label className="auth-field">
            <span>Current code</span>
            <input
              value={offCode}
              onChange={(event) => setOffCode(event.target.value)}
              inputMode="numeric"
              autoComplete="one-time-code"
              maxLength={20}
              placeholder="123456"
              aria-describedby="two-factor-disable-why"
              data-testid="two-factor-disable-code"
            />
          </label>
          <div className="composer-actions">
            <button
              className="btn-quiet"
              type="button"
              disabled
              aria-describedby="two-factor-disable-why"
              data-testid="two-factor-disable"
            >
              {DISABLE_UNAVAILABLE}
            </button>
            <a className="coming-soon-link" href={ticketUrl(121)} rel="noreferrer noopener" target="_blank">
              ticket #121
            </a>
          </div>
        </div>
      ) : null}
    </section>
  )
}
