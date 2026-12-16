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
import { listFolders, readImport, startImport, type ImportState, type MailFolder } from '../mail/api'
import {
  accountsApi,
  blankAccount,
  formOf,
  type AccountForm,
  type AccountServices,
  type CheckResult,
  type MailAccount,
} from './api'
import {
  CUSTOM,
  CUSTOM_NAME,
  SMTP_TLS_OPTIONS,
  TLS_OPTIONS,
  applyPreset,
  presetFor,
  presetForAddress,
  presetGroups,
  tlsLabel,
  screenIssues,
  fieldForMessage,
  type AccountIssues,
} from './accounts'
import { integrationsApi, type IntegrationsBody } from './api'
import { whyConnectIsBlocked, type IntegrationProvider } from './integrations'
import { outgoingPasswordHint, savedPasswordHint } from './passwordMask'
import { FieldLabel } from '../ui/FieldLabel'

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

  // The folders panel (#206): the row's folder button opens it for one account,
  // and null means no panel.
  const [foldersOf, setFoldersOf] = useState<MailAccount | null>(null)

  const [progress, setProgress] = useState<ImportState[]>([])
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
        const states = await readImport()
        if (!cancelled) setProgress(states)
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

  // watch follows every ledger while one moves, and stops the moment they settle.
  async function watch() {
    try {
      const states = await readImport()
      setProgress(states)
      if (states.some((state) => state.state === 'running')) {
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
    const refused = screenIssues(form)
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
      // Saving an account is the moment its own mailbox can fill (#218): the
      // call starts every account's pass, and the ones already running are
      // joined rather than started twice.
      setProgress(await startImport())
      if (timer.current !== null) window.clearTimeout(timer.current)
      void watch()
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

  // move is the drag, and the two chevrons that do the same thing from a
  // keyboard: the order is written as one list, so the two can never disagree.
  async function move(id: number, direction: -1 | 1) {
    const from = accounts.findIndex((account) => account.id === id)
    const to = from + direction
    if (from < 0 || to < 0 || to >= accounts.length) return
    const next = [...accounts]
    const moved = next[from]
    if (moved === undefined) return
    next.splice(from, 1)
    next.splice(to, 0, moved)
    setAccounts(next)
    setError('')
    try {
      const answer = await accountsApi.reorder(next.map((account) => account.id))
      setAccounts(answer.accounts)
      setSaved('Order saved.')
    } catch (err) {
      // The list goes back to what the server holds: an order the server refused
      // is not the order the page is allowed to show.
      setAccounts(accounts)
      setError(err instanceof ApiError ? err.message : messageOf(err))
    }
  }

  // makePrimary chooses the account new mail is sent from. The badge follows the
  // flag, never the position in the list.
  async function makePrimary(id: number) {
    setBusy(true)
    setError('')
    try {
      await accountsApi.primary(id)
      const list = await accountsApi.list()
      setAccounts(list.accounts)
      setSaved('Primary account changed.')
    } catch (err) {
      setError(err instanceof ApiError ? err.message : messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  // savePreferences is the row's menus: the colour, the check interval, and the
  // services. One body per menu, so a menu never resets what another menu wrote.
  async function savePreferences(
    id: number,
    body: { colorIndex?: number; customColor?: string; syncIntervalMinutes?: number; services?: AccountServices },
  ) {
    setBusy(true)
    setError('')
    try {
      const answer = await accountsApi.preferences(id, body)
      setAccounts((current) => current.map((account) => (account.id === id ? answer.account : account)))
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

      <p className="account-order-hint">
        Drag to arrange this list. The order is how accounts are shown and nothing else: the account
        new messages are sent from is the one marked Primary.
      </p>

      <ul className="account-list" aria-busy={!loaded}>
        {accounts.map((account, position) => (
          <AccountRow
            key={account.id}
            account={account}
            first={position === 0}
            last={position === accounts.length - 1}
            busy={busy}
            removing={removing === account.id}
            onMove={(direction) => void move(account.id, direction)}
            onPrimary={() => void makePrimary(account.id)}
            onEdit={() => openEdit(account)}
            onRemove={() => setRemoving(account.id)}
            onCancelRemove={() => setRemoving(null)}
            onConfirmRemove={() => void remove(account.id)}
            onPreferences={(body) => void savePreferences(account.id, body)}
            onFolders={() => setFoldersOf(account)}
          />
        ))}
      </ul>

      <a className="account-aliases-link" href="/settings/aliases">
        Aliases
      </a>

      {foldersOf !== null ? <FoldersPanel account={foldersOf} onClose={() => setFoldersOf(null)} /> : null}

      {editing === null ? (
        <button className="btn-primary" type="button" onClick={openAdd} disabled={!loaded}>
          Add account
        </button>
      ) : null}

      {editing !== null ? (
        <form className="settings-form" onSubmit={(event) => void submit(event)} noValidate>
          <h3 className="pane-subtitle">{editing === 0 ? 'Add an account' : 'Edit this account'}</h3>

          {/* The reference's tab bar (#206): how this account signs in. Only on the
              Add form, because an account that exists already answered it, and the
              edit form is the password one. */}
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
                IMAP / SMTP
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

          <div className="account-form-body">
            {way === 'oauth' && editing === 0 ? (
              <OAuthPanel
                integrations={integrations}
                problem={integrationsProblem}
              />
            ) : (
              <PasswordPanel
                editing={editing}
                form={form}
                issues={issues}
                check={check}
                preset={preset}
                presetNote={presetEntry?.note ?? 'Custom keeps every field as you type it.'}
                accounts={accounts}
                busy={busy}
                onPreset={choosePreset}
                onChange={change}
                onEmailBlur={detectPreset}
              />
            )}
          </div>

          {/* The reference pins Cancel and Save to the bottom of the window, with
              Test connection as the secondary button on the left (#206). */}
          <div className="account-form-footer">
            <button
              className="btn-quiet"
              type="button"
              disabled={busy}
              onClick={() => void test()}
            >
              Test connection
            </button>
            <div className="account-form-footer-end">
              <button className="btn-quiet" type="button" disabled={busy} onClick={close}>
                Cancel
              </button>
              <button className="btn-primary" type="submit" disabled={busy}>
                {busy ? 'Saving…' : 'Save'}
              </button>
            </div>
          </div>
        </form>
      ) : null}

      <ImportProgress states={progress} busy={busy} onResume={(id) => void resume(id)} />
    </section>
  )

  async function resume(accountId: number) {
    setBusy(true)
    setError('')
    try {
      setProgress(await startImport(accountId))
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
 * OAuthButton is the connect control for one provider, in the reference's words
 * (#206): "Continue with Google", not "Connect". The state decides the rest - a
 * provider whose client id and secret are saved is a real link, and one that is not
 * is the same button, off, with the reason beside it.
 *
 * The services are carried on the link, which is how the reference's controller
 * hands them to the consent screen: a Google account wanted for its calendar never
 * asks to read every message.
 */
function OAuthButton({
  provider,
  loaded,
  name,
  services,
}: {
  provider: IntegrationProvider | null
  loaded: boolean
  name: string
  services: string
}) {
  if (provider === null) {
    // The reference offers both providers on every installation. This server has a
    // flow for Google and none for Microsoft, so the button is drawn the same way
    // and says which of the two it is, rather than disappearing.
    return (
      <span className="account-oauth-off">
        <button className="btn-quiet account-continue" type="button" disabled>
          Continue with {name}
        </button>{' '}
        {loaded ? `${name} is not a provider this server can connect yet.` : 'Reading the provider list…'}
      </span>
    )
  }

  const blocked = whyConnectIsBlocked(provider)
  if (blocked !== null) {
    return (
      <span className="account-oauth-off">
        <button className="btn-quiet account-continue" type="button" disabled>
          Continue with {name}
        </button>{' '}
        {blocked}
      </span>
    )
  }

  return (
    <a className="btn-primary account-continue" href={`/oauth/connect/${provider.provider}?services=${services}`}>
      Continue with {name}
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
 * ImportProgress draws one ledger per account under the form (#218). It says
 * nothing before the first save: an idle account with no host has already read the
 * note above. Each row's strip names its own account and retries its own pass.
 */
function ImportProgress({
  states,
  busy,
  onResume,
}: {
  states: ImportState[]
  busy: boolean
  onResume: (accountId: number) => void
}) {
  const shown = states.filter((state) => state.state !== 'idle')
  if (shown.length === 0) return null
  return (
    <>
      {shown.map((state) => (
        <OneImport key={state.accountId} state={state} busy={busy} onResume={() => onResume(state.accountId)} />
      ))}
    </>
  )
}

/** OneImport is one account's ledger, drawn as the one strip it is. */
function OneImport({ state, busy, onResume }: { state: ImportState; busy: boolean; onResume: () => void }) {
  if (state.state === 'idle') return null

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

/**
 * AccountRow is one row of the list, drawn the way the reference draws it (#206):
 * a drag handle with a chevron above and below for a keyboard, a dot for whether
 * the account is switched on at all, the label with its Primary badge, the sign-in
 * badge, and the icon actions down the right.
 *
 * The order is a number the server keeps, never a side effect of the primary flag:
 * dragging a row used to change the address new mail was sent from, and the
 * reference's own comment says why that was wrong.
 */
function AccountRow({
  account,
  first,
  last,
  busy,
  removing,
  onMove,
  onPrimary,
  onEdit,
  onRemove,
  onCancelRemove,
  onConfirmRemove,
  onPreferences,
  onFolders,
}: {
  account: MailAccount
  first: boolean
  last: boolean
  busy: boolean
  removing: boolean
  onMove: (direction: -1 | 1) => void
  onPrimary: () => void
  onEdit: () => void
  onRemove: () => void
  onCancelRemove: () => void
  onConfirmRemove: () => void
  onPreferences: (body: {
    colorIndex?: number
    customColor?: string
    syncIntervalMinutes?: number
    services?: AccountServices
  }) => void
  onFolders: () => void
}) {
  const [menu, setMenu] = useState<'colour' | 'interval' | 'services' | null>(null)
  const anyOn =
    account.services.receive ||
    account.services.send ||
    account.services.calendar ||
    account.services.contacts ||
    account.services.tasks
  const address = account.email || account.label

  return (
    <li className="account-row" data-account-id={account.id}>
      <div className="account-order">
        <button
          type="button"
          className="account-order-move"
          disabled={first || busy}
          aria-label={`Move ${address} up the list`}
          onClick={() => onMove(-1)}
        >
          <span aria-hidden="true">▲</span>
        </button>
        <span className="account-drag-handle" title="Drag to reorder" aria-hidden="true">
          ⠿
        </span>
        <button
          type="button"
          className="account-order-move"
          disabled={last || busy}
          aria-label={`Move ${address} down the list`}
          onClick={() => onMove(1)}
        >
          <span aria-hidden="true">▼</span>
        </button>
      </div>

      <span
        className="account-status"
        data-on={anyOn}
        title={anyOn ? 'Active' : 'Disabled'}
        aria-label={anyOn ? 'Active' : 'Disabled'}
      />

      <div className="account-who">
        <span className="account-label">
          <span className="account-name" data-account-label>
            {account.label}
          </span>
          {account.primary ? (
            <span className="account-badge" title="New messages are sent from this account by default.">
              Primary
            </span>
          ) : null}
        </span>
        {account.nickname ? <span className="account-address">{account.email}</span> : null}
        <span className="account-servers">
          {account.imap.username || account.smtp.username} ·{' '}
          {account.imap.host === '' ? account.smtp.host : account.imap.host}
        </span>
      </div>

      <span className="account-type" data-password={account.authType !== 'oauth'}>
        {account.authType === 'oauth'
          ? `${account.oauthProvider === 'microsoft' ? 'Microsoft' : 'Google'} (OAuth)`
          : (account.protocol || 'imap').toUpperCase()}
      </span>

      <div className="account-icons">
        {!account.primary && account.services.send ? (
          <button
            type="button"
            className="account-make-primary"
            disabled={busy}
            title={`Send new messages from ${address} by default`}
            onClick={onPrimary}
          >
            <span aria-hidden="true">☆</span> Make primary
          </button>
        ) : null}

        <button
          type="button"
          className="account-icon-action"
          aria-label="Folders"
          title="Folders"
          onClick={onFolders}
        >
          <span aria-hidden="true">🗀</span>
        </button>

        <div className="account-menu">
          <button
            type="button"
            className="account-icon-action"
            aria-label={`Change the colour of ${address}`}
            title={`Change the colour of ${address}`}
            aria-haspopup="true"
            aria-expanded={menu === 'colour'}
            onClick={() => setMenu(menu === 'colour' ? null : 'colour')}
          >
            <span className="account-swatch" data-on={account.customColor === undefined} aria-hidden="true" />
          </button>
          {menu === 'colour' ? (
            <div className="account-menu-body" role="group" aria-label={`Change the colour of ${address}`}>
              <div className="account-swatches">
                {[0, 1, 2, 3, 4, 5, 6, 7].map((index) => (
                  <button
                    type="button"
                    key={index}
                    className="account-swatch-button"
                    data-index={index}
                    aria-pressed={account.customColor === undefined && account.colorIndex === index}
                    aria-label={`Colour ${index}`}
                    disabled={busy}
                    onClick={() => {
                      onPreferences({ colorIndex: index })
                      setMenu(null)
                    }}
                  />
                ))}
              </div>
              <label className="account-menu-field">
                <span>Custom colour</span>
                <input
                  type="color"
                  defaultValue={account.customColor ?? '#0072b2'}
                  disabled={busy}
                  onChange={(event) => onPreferences({ customColor: event.target.value })}
                />
              </label>
            </div>
          ) : null}
        </div>

        <div className="account-menu">
          <button
            type="button"
            className="account-icon-action"
            aria-label={`Checked for new mail every ${account.syncIntervalMinutes} min — change how often for ${address}`}
            title={`Checked for new mail every ${account.syncIntervalMinutes} min`}
            aria-haspopup="true"
            aria-expanded={menu === 'interval'}
            onClick={() => setMenu(menu === 'interval' ? null : 'interval')}
          >
            <span aria-hidden="true">⏱</span>
          </button>
          {menu === 'interval' ? (
            <div className="account-menu-body" role="group" aria-label="Check for new mail every … min">
              <p className="account-menu-heading">Check for new mail every … min</p>
              <div className="account-intervals">
                {[1, 2, 5, 10, 15, 30, 60].map((minutes) => (
                  <button
                    type="button"
                    key={minutes}
                    aria-pressed={account.syncIntervalMinutes === minutes}
                    aria-label={`Every ${minutes} min`}
                    disabled={busy}
                    onClick={() => {
                      onPreferences({ syncIntervalMinutes: minutes })
                      setMenu(null)
                    }}
                  >
                    {minutes}
                  </button>
                ))}
              </div>
            </div>
          ) : null}
        </div>

        {account.authType !== 'oauth' ? (
          <button
            type="button"
            className="account-icon-action"
            aria-label="Edit account"
            title="Edit account"
            onClick={onEdit}
          >
            <span aria-hidden="true">✎</span>
          </button>
        ) : null}

        <div className="account-menu">
          <button
            type="button"
            className="account-icon-action"
            aria-label={`Mail, calendar and contacts for ${address}`}
            title={`Mail, calendar and contacts for ${address}`}
            aria-haspopup="true"
            aria-expanded={menu === 'services'}
            onClick={() => setMenu(menu === 'services' ? null : 'services')}
          >
            <span aria-hidden="true" data-on={anyOn}>
              {anyOn ? '⏻' : '⭘'}
            </span>
          </button>
          {menu === 'services' ? (
            <div className="account-menu-body" role="group" aria-label={`Mail, calendar and contacts for ${address}`}>
              {(
                [
                  ['receive', 'Receive mail'],
                  ['send', 'Send mail'],
                  ['calendar', 'Calendar'],
                  ['contacts', 'Contacts'],
                  ['tasks', 'Tasks'],
                ] as const
              ).map(([key, label]) => (
                <label className="account-menu-check" key={key}>
                  <input
                    type="checkbox"
                    checked={account.services[key]}
                    disabled={busy}
                    onChange={(event) =>
                      onPreferences({ services: { ...account.services, [key]: event.target.checked } })
                    }
                  />
                  {label}
                </label>
              ))}
            </div>
          ) : null}
        </div>

        <button
          type="button"
          className="account-icon-action account-icon-danger"
          aria-label="Remove account"
          title="Remove account"
          onClick={onRemove}
        >
          <span aria-hidden="true">🗑</span>
        </button>
      </div>

      {removing ? (
        <div className="account-confirm">
          <p>
            Remove <strong>{account.label}</strong> and the mail stored for it?
          </p>
          <div className="account-actions">
            <button className="btn-quiet" type="button" disabled={busy} onClick={onConfirmRemove}>
              Remove
            </button>
            <button className="btn-quiet" type="button" onClick={onCancelRemove}>
              Cancel
            </button>
          </div>
        </div>
      ) : null}
    </li>
  )
}

/**
 * FoldersPanel is the row's folder button (#206). The reference's modal switches
 * folders on and off; this server has the folder tree and its counters, so the
 * panel lists them and says what it cannot do yet. The folders belong to the
 * account the inbox reads, which is the primary one.
 */
function FoldersPanel({ account, onClose }: { account: MailAccount; onClose: () => void }) {
  const [folders, setFolders] = useState<MailFolder[] | null>(null)
  const [problem, setProblem] = useState('')

  useEffect(() => {
    if (!account.primary) return
    let cancelled = false
    void (async () => {
      try {
        const answer = await listFolders()
        if (!cancelled) setFolders(answer.folders)
      } catch (err) {
        if (!cancelled) setProblem(messageOf(err))
      }
    })()
    return () => {
      cancelled = true
    }
  }, [account.primary])

  return (
    <div className="account-panel" role="dialog" aria-label={`Folders — ${account.label}`}>
      <div className="account-panel-head">
        <h3 className="pane-subtitle">Folders — {account.label}</h3>
        <button className="btn-quiet" type="button" onClick={onClose}>
          Done
        </button>
      </div>
      {!account.primary ? (
        <p className="pane-note">
          The folder tree belongs to the account the inbox reads, which is {account.primary ? 'this' : 'the primary'}{' '}
          account. Switching a folder off is not in this server yet.
        </p>
      ) : problem !== '' ? (
        <p className="auth-error" role="alert">
          {problem}
        </p>
      ) : folders === null ? (
        <p className="pane-note">Reading the folders…</p>
      ) : folders.length === 0 ? (
        <p className="pane-note">No folders yet. They are listed after the first sync.</p>
      ) : (
        <ul className="account-folders">
          {folders.map((folder) => (
            <li key={folder.id}>
              <span className="account-folder-name">{folder.name}</span>
              <span className="account-folder-count">
                {folder.unread} / {folder.total}
              </span>
            </li>
          ))}
        </ul>
      )}
      <p className="pane-note">Switching a folder off, and watching one, is not in this server yet.</p>
    </div>
  )
}

/**
 * PasswordPanel is the IMAP / SMTP half of the Add form (#206), drawn in the order
 * the reference draws it: the provider preset, the basics, which protocol the
 * incoming half speaks, the incoming half with its own switch, then the outgoing
 * half with its switch and the offer of a second sign-in for sending.
 *
 * Two protocols beyond IMAP are named and disabled rather than hidden: this server
 * reads mail over IMAP only, and a control that quietly disappeared would leave
 * somebody wondering where it went. `incomingProtocol` still has three values, so
 * the control is the same shape as the reference's.
 */
function PasswordPanel({
  editing,
  form,
  issues,
  check,
  preset,
  presetNote,
  accounts,
  busy,
  onPreset,
  onChange,
  onEmailBlur,
}: {
  editing: number
  form: AccountForm
  issues: AccountIssues
  check: CheckResult | null
  preset: string
  presetNote: string
  accounts: MailAccount[]
  busy: boolean
  onPreset: (key: string) => void
  onChange: <K extends keyof AccountForm>(key: K, value: AccountForm[K]) => void
  onEmailBlur: () => void
}) {
  const [separate, setSeparate] = useState(form.separateSending)

  useEffect(() => {
    setSeparate(form.separateSending)
  }, [form.separateSending])

  // The accounts a Gmail address may already be collected by, and never this one:
  // an account that collects its own mail says nothing.
  const others = accounts.filter((account) => account.id !== editing)

  return (
    <div
      id="account-panel-password"
      role="tabpanel"
      aria-labelledby={editing === 0 ? 'account-tab-password' : undefined}
      className="account-password-panel"
    >
      {/* The provider preset. Custom first, and it fills nothing: the starting
          state is "nothing is filled in". */}
      {editing === 0 ? (
        <div className="account-preset">
          <label className="auth-field">
            <FieldLabel>Provider</FieldLabel>
            <select name="preset" value={preset} onChange={(event) => onPreset(event.target.value)}>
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
          <p className="account-preset-note">{presetNote}</p>
        </div>
      ) : null}

      <div className="auth-row">
        <label className="auth-field">
          <FieldLabel optional>Label</FieldLabel>
          <input
            name="label"
            placeholder="Work"
            value={form.label}
            onChange={(event) => onChange('label', event.target.value)}
          />
        </label>
        <label className="auth-field">
          <FieldLabel>
            Email address
          </FieldLabel>
          <input
            name="email"
            type="email"
            placeholder="you@example.com"
            autoComplete="off"
            value={form.email}
            onChange={(event) => onChange('email', event.target.value)}
            onBlur={onEmailBlur}
            aria-invalid={issues.email !== undefined}
            aria-required="true"
          />
        </label>
      </div>
      <FieldIssue message={issues.email} />

      {/* Which protocol the incoming half speaks. Above the connection fields,
          because it decides what they are called and what port they start from. */}
      <fieldset className="auth-fieldset account-protocol">
        <legend>
          Incoming protocol
        </legend>
        <div className="account-segmented">
          <label className="account-segment" data-picked={form.incomingProtocol === 'imap'}>
            <input
              type="radio"
              name="incomingProtocol"
              value="imap"
              checked={form.incomingProtocol === 'imap'}
              onChange={() => onChange('incomingProtocol', 'imap')}
            />
            IMAP
          </label>
          <span
            className="account-segment account-segment-off"
            title="This server reads incoming mail over IMAP only."
          >
            <input type="radio" name="incomingProtocol" value="pop3" disabled aria-disabled="true" />
            POP3
          </span>
          <span
            className="account-segment account-segment-off"
            title="This server reads incoming mail over IMAP only."
          >
            <input type="radio" name="incomingProtocol" value="jmap" disabled aria-disabled="true" />
            JMAP
          </span>
        </div>
        <p className="account-help">
          Changing this later keeps the mail you have: the next sync recognises what is already here.
          This server reads incoming mail over IMAP only, so POP3 and JMAP are not offered.
        </p>
        <FieldIssue message={issues.incomingProtocol} />
      </fieldset>

      <fieldset className="auth-fieldset account-incoming">
        <legend className="account-half-legend">
          <span>Incoming — IMAP</span>
          <label className="account-switch">
            <span className="account-switch-label">Receive mail</span>
            <input
              type="checkbox"
              role="switch"
              name="receiving"
              aria-label="Receive mail"
              checked={form.receiving}
              onChange={(event) => onChange('receiving', event.target.checked)}
            />
          </label>
        </legend>

        <div className="auth-field" hidden={!form.receiving}>
          <label className="auth-field">
            <FieldLabel>
              Username
            </FieldLabel>
            <input
              name="imapUsername"
              autoComplete="off"
              value={form.imapUsername}
              onChange={(event) => onChange('imapUsername', event.target.value)}
              aria-invalid={issues.imapUsername !== undefined}
              aria-required="true"
            />
          </label>
          <FieldIssue message={issues.imapUsername} />
        </div>

        <div className="account-half-body" hidden={!form.receiving}>
          <div className="auth-row">
            <label className="auth-field">
              <FieldLabel>
                Host
              </FieldLabel>
              <input
                name="imapHost"
                placeholder="mail.example.com"
                value={form.imapHost}
                onChange={(event) => onChange('imapHost', event.target.value)}
                aria-invalid={issues.imapHost !== undefined}
                aria-required="true"
              />
            </label>
            <label className="auth-field auth-field-narrow">
              <FieldLabel optional>
                Port
              </FieldLabel>
              <input
                name="imapPort"
                type="number"
                inputMode="numeric"
                min={1}
                max={65535}
                placeholder="993"
                value={form.imapPort}
                onChange={(event) => onChange('imapPort', Number(event.target.value))}
                aria-invalid={issues.imapPort !== undefined}
              />
            </label>
          </div>
          <FieldIssue message={issues.imapHost ?? issues.imapPort} />

          <label className="auth-field">
            <FieldLabel optional>Encryption</FieldLabel>
            <select
              name="imapEncryption"
              value={form.imapEncryption === '' ? 'ssl' : form.imapEncryption}
              onChange={(event) => onChange('imapEncryption', event.target.value)}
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
            <FieldLabel optional>Password</FieldLabel>
            <input
              name="imapPassword"
              type="password"
              autoComplete="new-password"
              placeholder={savedPasswordHint(editing !== 0 && storedPassword(accounts, editing, 'imap'))}
              value={form.imapPassword}
              onChange={(event) => onChange('imapPassword', event.target.value)}
            />
          </label>

          {/* Where the labels given in plMail are kept, asked when the account is
              added: the reference's own question, with its explanation. */}
          <div className="account-labels-choice">
            <p className="account-choice-legend">Labels</p>
            <div className="account-segmented">
              <label className="account-segment" data-picked={form.labelsAsKeywords === 'local'}>
                <input
                  type="radio"
                  name="labelsAsKeywords"
                  value="local"
                  checked={form.labelsAsKeywords === 'local'}
                  onChange={() => onChange('labelsAsKeywords', 'local')}
                />
                Only in plMail
              </label>
              <label className="account-segment" data-picked={form.labelsAsKeywords === 'keywords'}>
                <input
                  type="radio"
                  name="labelsAsKeywords"
                  value="keywords"
                  checked={form.labelsAsKeywords === 'keywords'}
                  onChange={() => onChange('labelsAsKeywords', 'keywords')}
                />
                On the server too
              </label>
            </div>
            <p className="account-help">
              With keywords, labels you give mail in plMail are stored on the server too, and other mail
              apps that show keywords (Thunderbird, for one) show them. You can change this later in the
              account’s folders.
            </p>
          </div>

          {/* Only for somebody who has a Gmail account here: the reference asks the
              blank wording until an address names the account it is about. */}
          <label className="auth-field">
            <FieldLabel optional>Does Gmail also receive this account's mail?</FieldLabel>
            <select
              name="gmailCollectedBy"
              value={String(form.gmailCollectedBy)}
              onChange={(event) => onChange('gmailCollectedBy', Number(event.target.value))}
            >
              <option value="0">No</option>
              {others.map((account) => (
                <option value={String(account.id)} key={account.id}>
                  Yes, in {account.label}
                </option>
              ))}
            </select>
          </label>
        </div>
      </fieldset>

      <fieldset className="auth-fieldset account-outgoing">
        <legend className="account-half-legend">
          <span>Outgoing — SMTP</span>
          <label className="account-switch">
            <span className="account-switch-label">Send mail</span>
            <input
              type="checkbox"
              role="switch"
              name="sending"
              aria-label="Send mail"
              checked={form.sending}
              onChange={(event) => onChange('sending', event.target.checked)}
            />
          </label>
        </legend>

        <div className="account-half-body" hidden={!form.sending}>
          <label className="auth-field">
            <FieldLabel>SMTP host</FieldLabel>
            <input
              name="smtpHost"
              placeholder="smtp.example.com"
              value={form.smtpHost}
              onChange={(event) => onChange('smtpHost', event.target.value)}
              aria-invalid={issues.smtpHost !== undefined}
            />
          </label>
          <label className="auth-field auth-field-narrow">
            <FieldLabel optional>SMTP port</FieldLabel>
            <input
              name="smtpPort"
              type="number"
              inputMode="numeric"
              min={1}
              max={65535}
              placeholder="587"
              value={form.smtpPort}
              onChange={(event) => onChange('smtpPort', Number(event.target.value))}
              aria-invalid={issues.smtpPort !== undefined}
            />
          </label>
          <FieldIssue message={issues.smtpHost ?? issues.smtpPort} />

          <label className="auth-field">
            <FieldLabel optional>SMTP encryption</FieldLabel>
            <select
              name="smtpEncryption"
              value={form.smtpEncryption === '' ? 'starttls' : form.smtpEncryption}
              onChange={(event) => onChange('smtpEncryption', event.target.value)}
            >
              {SMTP_TLS_OPTIONS.map((option) => (
                <option value={option.value} key={option.value}>
                  {option.label}
                </option>
              ))}
            </select>
          </label>
          <FieldIssue message={issues.smtpEncryption} />

          {/* Nearly every server takes one username and password for both
              directions, so this is one line of text until somebody asks for
              more (#660). */}
          {!separate ? (
            <button
              type="button"
              className="account-offer"
              onClick={() => {
                setSeparate(true)
                onChange('separateSending', true)
              }}
            >
              Use a different username or password for sending
            </button>
          ) : (
            <div className="account-separate">
              <label className="auth-field">
                <FieldLabel optional>Sending username</FieldLabel>
                <input
                  name="smtpUsername"
                  autoComplete="off"
                  placeholder="Same as the incoming username"
                  value={form.smtpUsername}
                  onChange={(event) => onChange('smtpUsername', event.target.value)}
                />
              </label>
              <label className="auth-field">
                <FieldLabel optional>Sending password</FieldLabel>
                <input
                  name="smtpPassword"
                  type="password"
                  autoComplete="new-password"
                  placeholder={outgoingPasswordHint(editing !== 0 && storedPassword(accounts, editing, 'smtp'))}
                  value={form.smtpPassword}
                  onChange={(event) => onChange('smtpPassword', event.target.value)}
                />
              </label>
              <button
                type="button"
                className="account-offer"
                onClick={() => {
                  setSeparate(false)
                  onChange('separateSending', false)
                  onChange('smtpUsername', '')
                  onChange('smtpPassword', '')
                }}
              >
                Use the same sign-in for sending
              </button>
            </div>
          )}
        </div>
      </fieldset>

      <p className="pane-note">
        Leave a password empty to keep the one already saved. The outgoing password follows the
        incoming one when it is empty.
      </p>

      {check ? <CheckReport result={check} /> : null}
    </div>
  )
}

/**
 * OAuthPanel is the OAuth half of the Add form (#206): the banner that says no
 * password is stored, the services the next screen may ask for, and the two
 * Continue buttons.
 *
 * The tick boxes are the reference's own device: its links carry them onto the
 * provider's consent screen so a Google account wanted for its calendar never asks
 * to read every message. This server's connect route does not exist yet, so the
 * buttons are drawn and are off with the reason beside them, rather than leading to
 * a page that answers 404.
 */
function OAuthPanel({
  integrations,
  problem,
}: {
  integrations: IntegrationsBody | null
  problem: string
}) {
  const [services, setServices] = useState<Record<string, boolean>>({
    receive: true,
    send: true,
    calendar: true,
    contacts: true,
    tasks: true,
  })

  const wanted = Object.entries(services)
    .filter(([, on]) => on)
    .map(([service]) => service)
    .join(',')

  return (
    <div id="account-panel-oauth" role="tabpanel" aria-labelledby="account-tab-oauth" className="account-oauth">
      <p className="account-banner" role="note">
        Sign in with your provider — no password stored.
      </p>
      {problem ? (
        <p className="auth-error" role="alert">
          {problem}
        </p>
      ) : null}

      <fieldset className="auth-fieldset">
        <legend>Use this account for</legend>
        {(
          [
            ['receive', 'Receive mail', null],
            ['send', 'Send mail', null],
            ['calendar', 'Calendar', null],
            ['contacts', 'Contacts', null],
            ['tasks', 'Tasks', '(Microsoft To Do)'],
          ] as const
        ).map(([key, label, note]) => (
          <label className="account-service" key={key}>
            <input
              type="checkbox"
              checked={services[key] ?? false}
              onChange={(event) => setServices((current) => ({ ...current, [key]: event.target.checked }))}
            />
            <span>{label}</span>
            {note === null ? null : <span className="account-service-note">{note}</span>}
          </label>
        ))}
        <p className="account-help">
          The next screen only asks for what you tick. You can change it later in Settings → Accounts.
        </p>
      </fieldset>

      <div className="account-oauth-list">
        {OAUTH_PROVIDERS.map((offered) => {
          const provider = integrations?.providers.find((row) => row.provider === offered.key) ?? null
          return (
            <OAuthButton
              key={offered.key}
              provider={provider}
              loaded={integrations !== null}
              name={offered.label}
              services={wanted}
            />
          )
        })}
      </div>
    </div>
  )
}
