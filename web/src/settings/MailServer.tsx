/*
 * Settings → Mail server (#83).
 *
 * Setup is the only screen that used to write an account's IMAP host, username and
 * sealed password, and it refuses a second call. An account made before #77
 * therefore held none of them and its inbox could never fill. This screen is where
 * those four values can be set later.
 *
 * The password is never read back. The server answers hasPassword and no secret, so
 * the field is empty with a mask as its placeholder: an empty field means "keep the
 * stored one", and a save that types one seals it through server/internal/enc.
 *
 * Saving also starts the import on the server, through the same call
 * POST /api/mail/import makes. The screen repeats that call afterwards so a save
 * made from a script and a save made here end in the same place; the run is
 * claimed, so the second call joins the first instead of importing twice. The
 * progress below comes from the mailbox ledger, not from this browser.
 */
import { useEffect, useRef, useState, type FormEvent } from 'react'
import { ApiError } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import {
  readImport,
  readMailServer,
  saveMailServer,
  startImport,
  type ImportState,
  type MailServerInput,
} from '../mail/api'

const MASK = '••••••••'

export function MailServer() {
  const [form, setForm] = useState<MailServerInput>({
    host: '',
    port: 993,
    username: '',
    password: '',
  })
  const [hasPassword, setHasPassword] = useState(false)
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [saved, setSaved] = useState('')
  const [progress, setProgress] = useState<ImportState | null>(null)
  // One timeout at a time, so a slow answer cannot stack requests.
  const timer = useRef<number | null>(null)

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const current = await readMailServer()
        if (cancelled) return
        setForm({ host: current.host, port: current.port, username: current.username, password: '' })
        setHasPassword(current.hasPassword)
      } catch (err) {
        if (!cancelled) setError(messageOf(err))
      } finally {
        if (!cancelled) setLoaded(true)
      }
      // The ledger is what the screen shows: a save made on another device is the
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
      // The strip below keeps what it had: a poll that failed is not a lost import.
    }
  }

  function change<K extends keyof MailServerInput>(key: K, value: MailServerInput[K]) {
    setForm((current) => ({ ...current, [key]: value }))
  }

  async function submit(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    setSaved('')
    try {
      const answer = await saveMailServer(form)
      setHasPassword(answer.hasPassword)
      // The typed password is not kept in the field: it is sealed on the server
      // now, and the mask is what the next save shows.
      setForm({ host: answer.host, port: answer.port, username: answer.username, password: '' })
      setSaved('Saved. The import starts now.')
      setProgress(await startImport())
      if (timer.current !== null) window.clearTimeout(timer.current)
      void watch()
    } catch (err) {
      setError(err instanceof ApiError ? err.message : messageOf(err))
    } finally {
      setBusy(false)
    }
  }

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

  return (
    <section className="pane settings-pane" aria-labelledby="mail-server-head">
      <div className="pane-head">
        <h2 className="pane-title" id="mail-server-head">
          Mail server
        </h2>
      </div>
      <p className="pane-note">
        Where this account reads its mail. The password is stored encrypted and is never shown again.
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

      <form className="settings-form" onSubmit={(event) => void submit(event)} aria-busy={!loaded}>
        <div className="auth-row">
          <label className="auth-field">
            <span>IMAP host</span>
            <input
              name="imapHost"
              placeholder="mail.example.com"
              required
              value={form.host}
              onChange={(event) => change('host', event.target.value)}
            />
          </label>
          <label className="auth-field auth-field-narrow">
            <span>Port</span>
            <input
              type="number"
              name="imapPort"
              inputMode="numeric"
              min={1}
              max={65535}
              value={form.port}
              onChange={(event) => change('port', Number(event.target.value))}
            />
          </label>
        </div>
        <label className="auth-field">
          <span>Username</span>
          <input
            name="imapUser"
            autoComplete="off"
            required
            value={form.username}
            onChange={(event) => change('username', event.target.value)}
          />
        </label>
        <label className="auth-field">
          <span>Mail password</span>
          <input
            type="password"
            name="imapPassword"
            autoComplete="new-password"
            placeholder={hasPassword ? `${MASK} (saved)` : ''}
            value={form.password}
            onChange={(event) => change('password', event.target.value)}
          />
        </label>
        <p className="pane-note">Leave the password empty to keep the one already saved.</p>
        <button className="btn-primary" type="submit" disabled={busy}>
          {busy ? 'Saving…' : 'Save and import'}
        </button>
      </form>

      <ImportProgress state={progress} busy={busy} onResume={() => void resume()} />
    </section>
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
