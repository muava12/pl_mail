/*
 * What the first import is doing (#75).
 *
 * Setup starts the import on the server, so the mailbox fills while the person is
 * already looking at the shell. This reads GET /api/mail/import, which merges the
 * mailbox's ledger with the error the last run returned, and asks again every two
 * seconds while the ledger is still moving.
 *
 * A failure shows the server's own sentence next to the account and one button.
 * The button posts the same route setup used, and the ledger is what makes it
 * resume: it never starts from zero, because the pages it already stored are
 * still committed.
 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError } from '../auth/api'
import { readImport, sendChanges, startImport, type ImportState } from '../mail/api'

export function ImportStatus() {
  const [state, setState] = useState<ImportState | null>(null)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState('')
  // The poll runs one timeout at a time, so a slow answer cannot stack requests.
  const timer = useRef<number | null>(null)

  const load = useCallback(async () => {
    try {
      const answer = await readImport()
      setState(answer)
      setFailure('')
      if (answer.state === 'running') {
        timer.current = window.setTimeout(() => void load(), 2000)
      }
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The import could not be read.')
    }
  }, [])

  useEffect(() => {
    void load()
    return () => {
      if (timer.current !== null) window.clearTimeout(timer.current)
    }
  }, [load])

  async function resume() {
    setBusy(true)
    setFailure('')
    try {
      setState(await startImport())
      void load()
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The import could not be started.')
    } finally {
      setBusy(false)
    }
  }

  async function resend() {
    setBusy(true)
    try {
      await sendChanges()
      // Whether the server took them or refused again, the count and the
      // sentence come from the same read, so one load is the whole answer.
      await load()
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The changes could not be sent.')
    } finally {
      setBusy(false)
    }
  }

  // A change the mail server has not taken outlives the import, so this is
  // checked before the strip's own "nothing to say" return: the person is looking
  // at mail that is filed here and not there (#141).
  if (state !== null && state.unsynced > 0) {
    return (
      <div className="import-strip" role="status">
        <p className="import-text">
          <strong>{state.account}</strong> has {state.unsynced}{' '}
          {state.unsynced === 1 ? 'change' : 'changes'} the mail server has not taken yet.
          {state.writeback ? ` The server said: ${state.writeback}` : ''}
        </p>
        <button className="btn-primary import-btn" type="button" disabled={busy} onClick={() => void resend()}>
          {busy ? 'Sending…' : 'Send again'}
        </button>
      </div>
    )
  }

  // Nothing to say once the ledger has closed: the inbox itself is the answer.
  if (state === null || state.state === 'done' || state.state === 'idle') return null

  if (state.state === 'failed' || failure !== '') {
    return (
      <div className="import-strip import-strip-failed" role="alert">
        <p className="import-text">
          <strong>{state.account}</strong> could not be imported. {state.error ?? failure}
        </p>
        <button className="btn-primary import-btn" type="button" disabled={busy} onClick={() => void resume()}>
          {busy ? 'Trying again…' : 'Try again'}
        </button>
      </div>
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
