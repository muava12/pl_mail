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
import { readImport, startImport, type ImportState } from '../mail/api'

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
