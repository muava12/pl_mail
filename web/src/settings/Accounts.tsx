/*
 * Settings → Accounts (#93, #204).
 *
 * A person could edit the IMAP host of the one account they already had, and
 * nothing else (#83). A self test needs a second mailbox, a different provider or
 * a clean removal, so this screen lists the accounts, adds one, edits it, removes
 * it after a confirmation, and proves both logins before anything is saved.
 *
 * The Add form follows the reference (#204, `templates/account/_form_modal.html.twig`
 * in the PHP tree). It opens on a switch between a password login and an OAuth one;
 * the password half offers a provider preset that fills the servers, their ports and
 * their transports; and a field that would be refused is named under the field,
 * with the same sentence the route answers.
 *
 * Three rules the screen keeps. A password is never read back: the server answers
 * hasPassword, the field is empty with a mask as its placeholder, and an empty
 * field means "keep the one already stored". A preset overwrites the servers and
 * never a typed password, so picking the wrong provider first costs nothing. And
 * Test connection is a real dial: the answer is the server's own sentence, so a
 * wrong port and a wrong password arrive as two different sentences instead of
 * "something went wrong".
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
import {
  CUSTOM,
  CUSTOM_NAME,
  TLS_OPTIONS,
  applyPreset,
  presetFor,
  presetForAddress,
  presetGroups,
  tlsLabel,
  validateAccount,
  fieldForMessage,
  type AccountIssues,
} from './accounts'
import { integrationsApi, type IntegrationsBody } from './api'
import { whyConnectIsBlocked, type IntegrationProvider } from './integrations'
import { outgoingPasswordHint, savedPasswordHint } from './passwordMask'

/** Which half of the Add form is open. The reference's tab bar, in its words. */
type Way = 'password' | 'oauth'

/** The providers the OAuth tab offers, whether or not this server can reach them. */
const OAUTH_PROVIDERS = [
  { key: 'google', label: 'Google' },
  { key: 'microsoft', label: 'Microsoft' },
] as const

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
  // The refusals, one sentence per field. Empty until a save is asked for, so the
  // form does not shout at somebody who has typed nothing yet.
  const [issues, setIssues] = useState<AccountIssues>({})
  // Which provider preset is chosen. Custom fills nothing and keeps every field as
  // it was typed.
  const [preset, setPreset] = useState<string>(CUSTOM)
  const [way, setWay] = useState<Way>('password')
  // The OAuth tab's providers, read once when it is first opened.
  const [integrations, setIntegrations] = useState<IntegrationsBody | null>(null)
  const [integrationsProblem, setIntegrationsProblem] = useState('')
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

  // The OAuth tab asks what this server can connect. Read on first open, not on
  // every render: the answer changes when somebody saves a client id elsewhere.
  useEffect(() => {
    if (way !== 'oauth' || integrations !== null) return
    let cancelled = false
    void (async () => {
      try {
        const body = await integrationsApi.read()
        if (!cancelled) setIntegrations(body)
      } catch (err) {
        if (!cancelled) setIntegrationsProblem(messageOf(err))
      }
    })()
    return () => {
      cancelled = true
    }
  }, [way, integrations])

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
    setPreset(CUSTOM)
    setWay('password')
    setIssues({})
    setCheck(null)
    setError('')
    setSaved('')
    setRemoving(null)
  }

  function openEdit(account: MailAccount) {
    setEditing(account.id)
    setForm(formOf(account))
    setPreset(CUSTOM)
    setWay('password')
    setIssues({})
    setCheck(null)
    setError('')
    setSaved('')
    setRemoving(null)
  }

  function close() {
    setEditing(null)
    setCheck(null)
    setIssues({})
    setError('')
  }

  function change<K extends keyof AccountForm>(key: K, value: AccountForm[K]) {
    setForm((current) => ({ ...current, [key]: value }))
    // A check answered an older form: keeping it on screen would pass a server
    // that is no longer the one in the fields.
    setCheck(null)
    // The refusal for this field has been answered by typing in it.
    setIssues((current) => {
      if (!(key in current)) return current
      const next = { ...current }
      delete next[key as keyof AccountIssues]
      return next
    })
  }

  // choosePreset fills the servers from the table and leaves every typed value
  // alone, the passwords above all: the reference's rule, and the reason a wrong
  // first pick costs nothing.
  function choosePreset(key: string) {
    setPreset(key)
    setForm((current) => applyPreset(current, key))
    setCheck(null)
    setIssues({})
  }

  // detectPreset reads the provider off the typed address, the way the reference's
  // preset controller does on the username field. Only while the servers are still
  // empty: an address typed after somebody filled the hosts by hand must not
  // overwrite them.
  function detectPreset() {
    if (preset !== CUSTOM) return
    if (form.imapHost.trim() !== '' || form.smtpHost.trim() !== '') return
    const found = presetForAddress(form.email)
    if (found !== null) choosePreset(found.key)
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
    // A half-filled form never reaches the server: every missing field is named
    // before the request, in the words the route would answer with anyway.
    const refused = validateAccount(form)
    setIssues(refused)
    if (Object.keys(refused).length > 0) {
      setError('')
      setSaved('')
      return
    }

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
      const message = err instanceof ApiError ? err.message : messageOf(err)
      // The route answers the sentence for one field, never a map: put it back
      // under that field when the words are the ones the form knows.
      const field = fieldForMessage(message)
      if (field !== null) {
        setIssues({ [field]: message })
      } else {
        setError(message)
      }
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

  const presetEntry = presetFor(preset)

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
              <span className="account-servers">
                Incoming {tlsLabel(account.imap.encryption)} · outgoing {tlsLabel(account.smtp.encryption)}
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
        <form className="settings-form" onSubmit={(event) => void submit(event)} noValidate>
          <h3 className="pane-subtitle">{editing === 0 ? 'Add an account' : 'Edit this account'}</h3>

          {/* The reference's tab bar: how this account signs in. Only on the Add
              form, because an account that exists already answered it, and the
              edit form is the password one (an OAuth account is managed by its
              connect flow, not here). */}
          {editing === 0 ? (
            <div className="account-tabs" role="tablist" aria-label="How this account signs in">
              <button
                type="button"
                role="tab"
                id="account-tab-password"
                aria-selected={way === 'password'}
                aria-controls="account-panel-password"
                className={way === 'password' ? 'account-tab account-tab-active' : 'account-tab'}
                onClick={() => setWay('password')}
              >
                Password (IMAP)
              </button>
              <button
                type="button"
                role="tab"
                id="account-tab-oauth"
                aria-selected={way === 'oauth'}
                aria-controls="account-panel-oauth"
                className={way === 'oauth' ? 'account-tab account-tab-active' : 'account-tab'}
                onClick={() => setWay('oauth')}
              >
                OAuth
              </button>
            </div>
          ) : null}

          {way === 'oauth' && editing === 0 ? (
            <div id="account-panel-oauth" role="tabpanel" aria-labelledby="account-tab-oauth" className="account-oauth">
              <p className="pane-note">
                Connecting a provider links it to this server with its own consent screen. The consent
                screen decides what the provider grants; the mailbox itself is added on the password tab
                for now.
              </p>
              {integrationsProblem ? (
                <p className="auth-error" role="alert">
                  {integrationsProblem}
                </p>
              ) : null}
              <ul className="account-oauth-list">
                {OAUTH_PROVIDERS.map((offered) => {
                  const provider = integrations?.providers.find((row) => row.provider === offered.key) ?? null
                  return (
                    <li className="account-oauth-row" key={offered.key}>
                      <span className="account-oauth-name">{offered.label}</span>
                      <OAuthButton provider={provider} loaded={integrations !== null} name={offered.label} />
                    </li>
                  )
                })}
              </ul>
              <div className="account-actions">
                <button className="btn-quiet" type="button" disabled={busy} onClick={close}>
                  Cancel
                </button>
              </div>
            </div>
          ) : (
            <div
              id="account-panel-password"
              role="tabpanel"
              aria-labelledby={editing === 0 ? 'account-tab-password' : undefined}
              className="account-password-panel"
            >
              {/* The provider preset. Grouped like the reference's dropdown, with
                  Custom first so the starting state is "nothing is filled in". */}
              {editing === 0 ? (
                <div className="account-preset">
                  <label className="auth-field">
                    <span>Provider</span>
                    <select
                      name="preset"
                      value={preset}
                      onChange={(event) => choosePreset(event.target.value)}
                    >
                      <option value={CUSTOM}>{CUSTOM_NAME}</option>
                      {presetGroups().map((group) => (
                        <optgroup label={group.group} key={group.group}>
                          {group.presets.map((entry) => (
                            <option value={entry.key} key={entry.key}>
                              {entry.name}
                            </option>
                          ))}
                        </optgroup>
                      ))}
                    </select>
                  </label>
                  <p className="account-preset-note">
                    {presetEntry?.note ?? 'Custom keeps every field as you type it.'}
                  </p>
                </div>
              ) : null}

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
                    value={form.email}
                    onChange={(event) => change('email', event.target.value)}
                    onBlur={detectPreset}
                    aria-invalid={issues.email !== undefined}
                  />
                </label>
              </div>
              <FieldIssue message={issues.email} />

              <fieldset className="auth-fieldset">
                <legend>Incoming (IMAP)</legend>
                <div className="auth-row">
                  <label className="auth-field">
                    <span>Host</span>
                    <input
                      name="imapHost"
                      placeholder="mail.example.com"
                      value={form.imapHost}
                      onChange={(event) => change('imapHost', event.target.value)}
                      aria-invalid={issues.imapHost !== undefined}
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
                      aria-invalid={issues.imapPort !== undefined}
                    />
                  </label>
                </div>
                <FieldIssue message={issues.imapHost ?? issues.imapPort} />
                <label className="auth-field">
                  <span>TLS</span>
                  <select
                    name="imapEncryption"
                    value={form.imapEncryption === '' ? 'ssl' : form.imapEncryption}
                    onChange={(event) => change('imapEncryption', event.target.value)}
                  >
                    {TLS_OPTIONS.map((option) => (
                      <option value={option.value} key={option.value}>
                        {option.label}
                      </option>
                    ))}
                  </select>
                </label>
                <FieldIssue message={issues.imapEncryption} />
                <label className="auth-field">
                  <span>Username</span>
                  <input
                    name="imapUsername"
                    autoComplete="off"
                    value={form.imapUsername}
                    onChange={(event) => change('imapUsername', event.target.value)}
                    aria-invalid={issues.imapUsername !== undefined}
                  />
                </label>
                <FieldIssue message={issues.imapUsername} />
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
                      value={form.smtpHost}
                      onChange={(event) => change('smtpHost', event.target.value)}
                      aria-invalid={issues.smtpHost !== undefined}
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
                      aria-invalid={issues.smtpPort !== undefined}
                    />
                  </label>
                </div>
                <FieldIssue message={issues.smtpHost ?? issues.smtpPort} />
                <label className="auth-field">
                  <span>TLS</span>
                  <select
                    name="smtpEncryption"
                    value={form.smtpEncryption === '' ? 'starttls' : form.smtpEncryption}
                    onChange={(event) => change('smtpEncryption', event.target.value)}
                  >
                    {TLS_OPTIONS.map((option) => (
                      <option value={option.value} key={option.value}>
                        {option.label}
                      </option>
                    ))}
                  </select>
                </label>
                <FieldIssue message={issues.smtpEncryption} />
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
            </div>
          )}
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
 * FieldIssue is the sentence under the field it is about. One line per field, so a
 * refused save names what to fix instead of saying the save failed.
 */
function FieldIssue({ message }: { message?: string }) {
  if (message === undefined) return null
  return (
    <p className="account-field-error" role="alert">
      {message}
    </p>
  )
}

/**
 * OAuthButton is the connect control for one provider. The state decides it: a
 * configured provider is a real link into its consent screen, an unconfigured one
 * is a disabled button with the reason beside it, and a provider this server has no
 * flow for at all says exactly that.
 */
function OAuthButton({
  provider,
  loaded,
  name,
}: {
  provider: IntegrationProvider | null
  loaded: boolean
  name: string
}) {
  if (provider === null) {
    return (
      <span className="account-oauth-off">
        {loaded ? `${name} is not a provider this server can connect yet.` : 'Reading the provider list…'}
      </span>
    )
  }

  const blocked = whyConnectIsBlocked(provider)
  if (blocked !== null) {
    return (
      <span className="account-oauth-off">
        <button className="btn-quiet" type="button" disabled>
          Connect {name}
        </button>{' '}
        {blocked}
      </span>
    )
  }

  return (
    <a className="btn-primary" href={`/oauth/connect/${provider.provider}`}>
      Connect {name}
    </a>
  )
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
