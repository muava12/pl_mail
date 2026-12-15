// Settings → Security (#121, #133): the second step at sign-in, and the password.
//
// ── What this screen is ────────────────────────────────────────────────────
// The page draws the state the server actually has. GET /api/auth/twofactor
// answers whether the second step is on and how many recovery codes are left, and
// that read stages nothing: Begin is *not* how you ask, because on an account that
// already has a factor it clears the confirmation before it answers. Begin stages a
// secret and answers the QR, Confirm proves one code and answers the ten recovery
// codes once, and DELETE turns the factor off after a current code.
//
// ── Where the state comes from ─────────────────────────────────────────────
// One reducer, in twoFactor.ts, tested without a browser. This file is the DOM: a
// click turns into a request, the answer turns into a reduction of the state it
// belongs to, and the panel draws that state. A request in flight is in the state,
// so a second click cannot stage a secret nobody saw. The screen re-reads when it
// opens and after a cancelled enrolment, because those are the two moments it could
// be showing something the server no longer has.
//
// The recovery codes are the one thing here that cannot be fetched again. They are
// rendered from the confirm answer and from nowhere else, they go when the person
// says they have them, and no path in this file can bring them back.

import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { api } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import {
  BEGIN_AGAIN_SUSPENDS,
  CANNOT_READ,
  DISABLE_NEEDS_CODE,
  INITIAL_STATE,
  PASSWORD_CHANGED,
  PASSWORD_UNCHANGED,
  SWITCHED_OFF,
  SWITCHED_ON_HERE,
  WHY_CHANGE_PASSWORD,
  codesAsText,
  codesLeft,
  codesOnce,
  reduce,
} from './twoFactor'
import { FieldLabel } from '../ui/FieldLabel'

type CopyResult = 'idle' | 'done' | 'failed'

/** What the password form said last, and whether it went through. */
type PasswordSays = { ok: boolean; message: string } | null

export function Security() {
  const [state, setState] = useState(INITIAL_STATE)
  const [code, setCode] = useState('')
  const [offCode, setOffCode] = useState('')
  const [copy, setCopy] = useState<CopyResult>('idle')

  const [currentPassword, setCurrentPassword] = useState('')
  const [newPassword, setNewPassword] = useState('')
  const [repeatPassword, setRepeatPassword] = useState('')
  const [passwordPending, setPasswordPending] = useState(false)
  const [passwordSays, setPasswordSays] = useState<PasswordSays>(null)

  const busy = state.pending !== null

  const read = useCallback(async () => {
    setState((current) => reduce(current, { kind: 'read' }))
    try {
      const status = await api.twoFactorStatus()
      setState((current) => reduce(current, { kind: 'state', status }))
    } catch (err) {
      setState((current) => reduce(current, { kind: 'failed', message: messageOf(err) }))
    }
  }, [])

  // The state on open is the server's, not a guess: that is the whole of #133.
  useEffect(() => {
    void read()
  }, [read])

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

  async function disable(event: FormEvent) {
    event.preventDefault()
    if (offCode.trim() === '') return
    setState((current) => reduce(current, { kind: 'disable' }))
    try {
      const status = await api.disableTwoFactor(offCode.trim())
      setState((current) => reduce(current, { kind: 'state', status }))
      setOffCode('')
    } catch (err) {
      setState((current) => reduce(current, { kind: 'failed', message: messageOf(err) }))
    }
  }

  async function cancelEnrolment() {
    // A cancelled enrolment may have left the factor suspended, so the panel does
    // not keep claiming what it claimed before: it asks again.
    setState((current) => reduce(current, { kind: 'cancel' }))
    try {
      const status = await api.twoFactorStatus()
      setState((current) => reduce(current, { kind: 'state', status }))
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

  async function changePassword(event: FormEvent) {
    event.preventDefault()
    if (newPassword !== repeatPassword) {
      setPasswordSays({ ok: false, message: 'The two new passwords are not the same.' })
      return
    }
    setPasswordPending(true)
    try {
      await api.changePassword(currentPassword, newPassword)
      setPasswordSays({ ok: true, message: PASSWORD_CHANGED })
      setCurrentPassword('')
      setNewPassword('')
      setRepeatPassword('')
    } catch (err) {
      setPasswordSays({ ok: false, message: messageOf(err) })
    } finally {
      setPasswordPending(false)
    }
  }

  const stateWord = state.step === 'on' ? 'on' : state.step === 'off' ? 'off' : 'not read yet'
  const stateSentence =
    state.step === 'on' ? SWITCHED_ON_HERE : state.step === 'off' ? SWITCHED_OFF : CANNOT_READ

  return (
    <>
      {/* Two peer cards, in the reference's order: the password you sign in with,
          then the second step. It drew one card called Security, which is a page
          name where the reference has two subjects. */}
      <section className="pane settings-pane" aria-labelledby="password-head">
        <div className="pane-head">
          <div className="settings-card-heading">
            <h2 className="pane-title" id="password-head">
              Password
            </h2>
            <p className="settings-card-note">What you sign in with. Only you can change it.</p>
          </div>
        </div>

        <div className="two-factor-password" data-testid="password-form-block">
          <p className="pane-note">{WHY_CHANGE_PASSWORD}</p>
          <form className="settings-form" onSubmit={(event) => void changePassword(event)}>
            <label className="auth-field">
              <FieldLabel>Current password</FieldLabel>
              <input
                type="password"
                name="currentPassword"
                value={currentPassword}
                onChange={(event) => setCurrentPassword(event.target.value)}
                autoComplete="current-password"
                data-testid="password-current"
              />
            </label>
            <label className="auth-field">
              <FieldLabel>New password</FieldLabel>
              <input
                type="password"
                name="newPassword"
                value={newPassword}
                onChange={(event) => setNewPassword(event.target.value)}
                autoComplete="new-password"
                data-testid="password-new"
              />
            </label>
            <label className="auth-field">
              <FieldLabel>New password, again</FieldLabel>
              <input
                type="password"
                name="repeatPassword"
                value={repeatPassword}
                onChange={(event) => setRepeatPassword(event.target.value)}
                autoComplete="new-password"
                data-testid="password-repeat"
              />
            </label>
            <p className="pane-note">{PASSWORD_UNCHANGED}</p>
            {passwordSays === null ? null : (
              <p className={passwordSays.ok ? 'pane-note' : 'auth-error'} role={passwordSays.ok ? 'status' : 'alert'} data-testid="password-says">
                {passwordSays.message}
              </p>
            )}
            <div className="composer-actions">
              <button
                className="btn-primary"
                type="submit"
                disabled={
                  passwordPending || currentPassword === '' || newPassword === '' || repeatPassword === ''
                }
                data-testid="password-submit"
              >
                {passwordPending ? 'Changing…' : 'Change the password'}
              </button>
            </div>
          </form>
        </div>
      </section>

      <section className="pane settings-pane two-factor" data-testid="security-screen" aria-labelledby="security-head">
        <div className="pane-head">
          <div className="settings-card-heading">
            <h2 className="pane-title" id="security-head">
              Two-factor authentication
            </h2>
            <p className="settings-card-note">How you prove it is you when signing in.</p>
          </div>
        </div>

        <p className="pane-note">
          A six-digit code from an authenticator app, asked for after your password. Mail clients keep
          their app passwords and are never asked for it.
        </p>

      <div className="two-factor-status" data-testid="two-factor-status">
        <span className="two-factor-state" data-testid="two-factor-state">
          Two-step sign-in: {stateWord}
        </span>
        <p className="pane-note">{stateSentence}</p>
        {state.step === 'on' ? (
          <p className="pane-note" data-testid="two-factor-codes-left">
            {codesLeft(state.recoveryCodesRemaining)}
          </p>
        ) : null}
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
          {state.step === 'on' ? <p className="pane-note">{BEGIN_AGAIN_SUSPENDS}</p> : null}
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
              <FieldLabel>Six digits from the app</FieldLabel>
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
                onClick={() => void cancelEnrolment()}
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
            disabled={busy || state.step === 'unknown'}
            onClick={() => void begin()}
            data-testid="two-factor-begin"
          >
            {state.pending === 'begin' ? 'Starting…' : state.step === 'on' ? 'Begin again' : 'Turn on'}
          </button>
        </div>
      )}

      {state.step === 'on' ? (
        // The reference asks for a current code before it turns the factor off, and
        // so does this: DELETE /api/auth/twofactor takes the TOTP code or an unspent
        // recovery code, and leaves the account on its password alone.
        <div className="two-factor-disable">
          <h3 className="pane-subtitle">Turn it off</h3>
          <p className="pane-note" id="two-factor-disable-why">
            {DISABLE_NEEDS_CODE}
          </p>
          <form className="settings-form" onSubmit={(event) => void disable(event)}>
            <label className="auth-field">
              <FieldLabel>Current code</FieldLabel>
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
                type="submit"
                disabled={busy || offCode.trim() === ''}
                aria-describedby="two-factor-disable-why"
                data-testid="two-factor-disable"
              >
                {state.pending === 'disable' ? 'Turning it off…' : 'Turn off two-step sign-in'}
              </button>
            </div>
          </form>
        </div>
      ) : null}

      </section>
    </>
  )
}
