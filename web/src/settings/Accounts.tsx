/*
 * Settings → Accounts (#93).
 *
 * A person could edit the IMAP host of the one account they already had, and
 * nothing else (#83). A self test needs a second mailbox, a different provider or
 * a clean removal, so this screen lists the accounts, adds one, edits it, removes
 * it after a confirmation, and proves both logins before anything is saved.
 *
 * Two rules the screen keeps. A password is never read back: the server answers
 * hasPassword, the field is empty with a mask as its placeholder, and an empty
 * field means "keep the one already stored". And Test connection is a real dial:
 * the answer is the server's own sentence, so a wrong port and a wrong password
 * arrive as two different sentences instead of "something went wrong".
 *
 * Saving the primary account also starts the import. The strip below the form
 * shows that run, because the inbox is empty until it finishes.
 */
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ApiError } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import { readImport, startImport, type ImportState } from '../mail/api'
import {
  accountsApi,
  blankAccount,
  formOf,
  type AccountForm,
  type CheckResult,
  type MailAccount,
} from './api'
import { outgoingPasswordHint, savedPasswordHint } from './passwordMask'

export function Accounts() {
  const [accounts, setAccounts] = useState<MailAccount[]>([])
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState('')
  const [busy, setBusy] = useState(false)

  // null is no form, 0 is the add form, and any other number is the account being
  // edited. One piece of state, so two forms can never be open at once.
  const [editing, setEditing] = useState<number | null>(null)
  const [form, setForm] = useState<AccountForm>(blankAccount())
  const [check, setCheck] = useState<CheckResult | null>(null)
  // The id of the account waiting for its confirmation, and nothing is removed
  // until the second press.
  const [removing, setRemoving] = useState<number | null>(null)

  const [progress, setProgress] = useState<ImportState | null>(null)
  const timer = useRef<number | null>(null)

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const list = await accountsApi.list()
        if (!cancelled) setAccounts(list.accounts)
      } catch (err) {
        if (!cancelled) setError(messageOf(err))
      } finally {
        if (!cancelled) setLoaded(true)
      }
      // The ledger is what the strip shows: a save made on another device is the
      // same import this one would watch.
      try {
        const state = await readImport()
        if (!cancelled) setProgress(state)
      } catch {
        // No ledger yet is the state before the first save, and not an error here.
      }
    })()
    return () => {
      cancelled = true
      if (timer.current !== null) window.clearTimeout(timer.current)
    }
  }, [])

  // watch follows the ledger while it moves, and stops the moment it settles.
  async function watch() {
    try {
      const state = await readImport()
      setProgress(state)
      if (state.state === 'running') {
        timer.current = window.setTimeout(() => void watch(), 2000)
      }
    } catch {
      // The strip keeps what it had: a poll that failed is not a lost import.
    }
  }

  function openAdd() {
    setEditing(0)
    setForm(blankAccount())
    setCheck(null)
    setError('')
    setSaved('')
    setRemoving(null)
  }

  function openEdit(account: MailAccount) {
    setEditing(account.id)
    setForm(formOf(account))
    setCheck(null)
    setError('')
    setSaved('')
    setRemoving(null)
  }

  function close() {
    setEditing(null)
    setCheck(null)
    setError('')
  }

  function change<K extends keyof AccountForm>(key: K, value: AccountForm[K]) {
    setForm((current) => ({ ...current, [key]: value }))
    // A check answered an older form: keeping it on screen would pass a server
    // that is no longer the one in the fields.
    setCheck(null)
  }

  async function test() {
    setBusy(true)
    setError('')
    setSaved('')
    try {
      setCheck(await accountsApi.check(editing ?? 0, form))
    } catch (err) {
      setError(err instanceof ApiError ? err.message : messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    setSaved('')
    try {
      const answer = editing === 0 ? await accountsApi.create(form) : await accountsApi.update(editing ?? 0, form)
      const list = await accountsApi.list()
      setAccounts(list.accounts)
      setEditing(null)
      setCheck(null)
      setSaved(`${answer.account.label} saved.`)
      // Saving the primary account is the moment its mailbox can fill.
      if (answer.account.primary) {
        setProgress(await startImport())
        if (timer.current !== null) window.clearTimeout(timer.current)
        void watch()
      }
    } catch (err) {
      setError(err instanceof ApiError ? err.message : messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  async function remove(id: number) {
    setBusy(true)
    setError('')
    setSaved('')
    try {
      await accountsApi.remove(id)
      const list = await accountsApi.list()
      setAccounts(list.accounts)
      setRemoving(null)
      setSaved('Account removed.')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="pane settings-pane" aria-labelledby="accounts-head">
      <div className="pane-head">
        <div className="settings-card-heading">
          <h2 className="pane-title" id="accounts-head">
            Mail accounts
          </h2>
          <p className="settings-card-note">Add, edit, enable, or remove the mailboxes you sync.</p>
        </div>
      </div>
      <p className="pane-note">
        Both passwords are stored encrypted and are never shown again.
      </p>

      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}
      {saved ? (
        <p className="auth-saved" role="status">
          {saved}
        </p>
      ) : null}

      <ul className="account-list" aria-busy={!loaded}>
        {accounts.map((account) => (
          <li className="account-row" key={account.id}>
            <div className="account-who">
              <span className="account-label">
                {account.label}
                {account.primary ? <span className="account-badge">Primary</span> : null}
              </span>
              <span className="account-address">{account.email}</span>
              <span className="account-servers">
                {account.imap.host === '' ? 'No incoming server yet' : account.imap.host} ·{' '}
                {account.smtp.host === '' ? 'no outgoing server yet' : account.smtp.host}
              </span>
            </div>
            {removing === account.id ? (
              <div className="account-confirm">
                <p>
                  Remove <strong>{account.label}</strong> and the mail stored for it?
                </p>
                <div className="account-actions">
                  <button
                    className="btn-quiet"
                    type="button"
                    disabled={busy}
                    onClick={() => void remove(account.id)}
                  >
                    Remove
                  </button>
                  <button className="btn-quiet" type="button" onClick={() => setRemoving(null)}>
                    Cancel
                  </button>
                </div>
              </div>
            ) : (
              <div className="account-actions">
                <button className="btn-quiet" type="button" onClick={() => openEdit(account)}>
                  Edit
                </button>
                <button className="btn-quiet" type="button" onClick={() => setRemoving(account.id)}>
                  Remove
                </button>
              </div>
            )}
          </li>
        ))}
      </ul>

      {editing === null ? (
        <button className="btn-primary" type="button" onClick={openAdd} disabled={!loaded}>
          Add account
        </button>
      ) : null}

      {editing !== null ? (
        <form className="settings-form" onSubmit={(event) => void submit(event)}>
          <h3 className="pane-subtitle">{editing === 0 ? 'Add an account' : 'Edit this account'}</h3>
          <div className="auth-row">
            <label className="auth-field">
              <span>Label</span>
              <input
                name="label"
                placeholder="Work"
                value={form.label}
                onChange={(event) => change('label', event.target.value)}
              />
            </label>
            <label className="auth-field">
              <span>Email address</span>
              <input
                name="email"
                type="email"
                placeholder="you@example.com"
                required
                value={form.email}
                onChange={(event) => change('email', event.target.value)}
              />
            </label>
          </div>

          <fieldset className="auth-fieldset">
            <legend>Incoming (IMAP)</legend>
            <div className="auth-row">
              <label className="auth-field">
                <span>Host</span>
                <input
                  name="imapHost"
                  placeholder="mail.example.com"
                  required
                  value={form.imapHost}
                  onChange={(event) => change('imapHost', event.target.value)}
                />
              </label>
              <label className="auth-field auth-field-narrow">
                <span>Port</span>
                <input
                  name="imapPort"
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={65535}
                  value={form.imapPort}
                  onChange={(event) => change('imapPort', Number(event.target.value))}
                />
              </label>
            </div>
            <label className="auth-field">
              <span>Username</span>
              <input
                name="imapUsername"
                autoComplete="off"
                required
                value={form.imapUsername}
                onChange={(event) => change('imapUsername', event.target.value)}
              />
            </label>
            <label className="auth-field">
              <span>Password</span>
              <input
                name="imapPassword"
                type="password"
                autoComplete="new-password"
                placeholder={savedPasswordHint(editing !== 0 && storedPassword(accounts, editing, 'imap'))}
                value={form.imapPassword}
                onChange={(event) => change('imapPassword', event.target.value)}
              />
            </label>
          </fieldset>

          <fieldset className="auth-fieldset">
            <legend>Outgoing (SMTP)</legend>
            <div className="auth-row">
              <label className="auth-field">
                <span>Host</span>
                <input
                  name="smtpHost"
                  placeholder="smtp.example.com"
                  required
                  value={form.smtpHost}
                  onChange={(event) => change('smtpHost', event.target.value)}
                />
              </label>
              <label className="auth-field auth-field-narrow">
                <span>Port</span>
                <input
                  name="smtpPort"
                  type="number"
                  inputMode="numeric"
                  min={1}
                  max={65535}
                  value={form.smtpPort}
                  onChange={(event) => change('smtpPort', Number(event.target.value))}
                />
              </label>
            </div>
            <label className="auth-field">
              <span>Username</span>
              <input
                name="smtpUsername"
                autoComplete="off"
                placeholder="Same as the incoming username"
                value={form.smtpUsername}
                onChange={(event) => change('smtpUsername', event.target.value)}
              />
            </label>
            <label className="auth-field">
              <span>Password</span>
              <input
                name="smtpPassword"
                type="password"
                autoComplete="new-password"
                placeholder={outgoingPasswordHint(editing !== 0 && storedPassword(accounts, editing, 'smtp'))}
                value={form.smtpPassword}
                onChange={(event) => change('smtpPassword', event.target.value)}
              />
            </label>
          </fieldset>

          <p className="pane-note">
            Leave a password empty to keep the one already saved. The outgoing password follows the
            incoming one when it is empty.
          </p>

          {check ? <CheckReport result={check} /> : null}

          <div className="account-actions">
            <button className="btn-primary" type="submit" disabled={busy}>
              {busy ? 'Saving…' : 'Save'}
            </button>
            <button className="btn-quiet" type="button" disabled={busy} onClick={() => void test()}>
              Test connection
            </button>
            <button className="btn-quiet" type="button" disabled={busy} onClick={close}>
              Cancel
            </button>
          </div>
        </form>
      ) : null}

      <ImportProgress state={progress} busy={busy} onResume={() => void resume()} />
    </section>
  )

  async function resume() {
    setBusy(true)
    setError('')
    try {
      setProgress(await startImport())
      void watch()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : messageOf(err))
    } finally {
      setBusy(false)
    }
  }
}

/**
 * storedPassword is whether the account being edited already holds a sealed
 * secret, per side: the incoming login and the outgoing one are two secrets, and
 * the outgoing one falls back to the incoming only when it has none of its own
 * (#165).
 */
function storedPassword(accounts: MailAccount[], id: number, side: 'imap' | 'smtp'): boolean {
  return accounts.find((account) => account.id === id)?.[side].hasPassword ?? false
}

/**
 * CheckReport is the two answers under the button. It names the server that
 * refused and prints its own sentence, because "the connection failed" tells a
 * person nothing they can act on.
 */
function CheckReport({ result }: { result: CheckResult }) {
  return (
    <div className="account-check" role="status">
      <p className={result.imap.ok ? 'account-ok' : 'account-fail'}>
        Incoming: {result.imap.ok ? 'login works' : result.imap.error}
      </p>
      <p className={result.smtp.ok ? 'account-ok' : 'account-fail'}>
        Outgoing: {result.smtp.ok ? 'login works' : result.smtp.error}
      </p>
    </div>
  )
}

/**
 * ImportProgress draws the ledger under the form. It says nothing before the first
 * save: an idle account with no host has already read the note above.
 */
function ImportProgress({
  state,
  busy,
  onResume,
}: {
  state: ImportState | null
  busy: boolean
  onResume: () => void
}) {
  if (state === null || state.state === 'idle') return null

  if (state.state === 'failed') {
    return (
      <div className="import-strip import-strip-failed" role="alert">
        <p className="import-text">
          The import of <strong>{state.account}</strong> stopped. {state.error}
        </p>
        <button className="btn-primary import-btn" type="button" disabled={busy} onClick={onResume}>
          {busy ? 'Trying…' : 'Try again'}
        </button>
      </div>
    )
  }

  if (state.state === 'done') {
    return (
      <p className="pane-note" role="status">
        Imported: {state.stored} {state.stored === 1 ? 'message' : 'messages'} stored.
      </p>
    )
  }

  const percent = state.total > 0 ? Math.min(100, Math.round((state.stored / state.total) * 100)) : 0
  return (
    <div className="import-strip" aria-live="polite">
      <p className="import-text">
        Importing <strong>{state.account}</strong> — {state.pages} {state.pages === 1 ? 'page' : 'pages'} done,{' '}
        {state.stored} of {state.total} messages stored.
      </p>
      <div className="import-bar" role="progressbar" aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100}>
        <span style={{ width: `${percent}%` }} />
      </div>
    </div>
  )
}
