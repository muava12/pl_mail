/*
 * What the imports are doing (#75, #218).
 *
 * Setup starts an import per account on the server, so each mailbox fills while
 * the person is already looking at the shell. This reads GET /api/mail/import,
 * which answers one state per account the person owns, and asks again every two
 * seconds while any ledger is still moving.
 *
 * One strip per account, because two accounts are two mailboxes with two of
 * everything: a failure is retried on its own row, and the strip that names an
 * account names the account it is about. A failure shows the server's own
 * sentence next to that account and one button. The button posts the same route
 * setup used, and the ledger is what makes it resume: it never starts from zero,
 * because the pages it already stored are still committed.
 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError } from '../auth/api'
import { readImport, sendChanges, startImport, type ImportState } from '../mail/api'

export function ImportStatus() {
  const [states, setStates] = useState<ImportState[]>([])
  const [failure, setFailure] = useState('')
  // The poll runs one timeout at a time, so a slow answer cannot stack requests.
  const timer = useRef<number | null>(null)

  const load = useCallback(async () => {
    try {
      const answer = await readImport()
      setStates(answer)
      setFailure('')
      if (answer.some((state) => state.state === 'running')) {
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

  async function resume(accountId: number) {
    setFailure('')
    try {
      setStates(await startImport(accountId))
      void load()
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The import could not be started.')
    }
  }

  async function resend() {
    try {
      await sendChanges()
      // Whether the server took them or refused again, the counts and the
      // sentences come from the same read, so one load is the whole answer.
      await load()
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The changes could not be sent.')
    }
  }

  // A change the mail server has not taken outlives the import, so this is
  // checked before the strips: the person is looking at mail that is filed here
  // and not there (#141). One press sends every account's changes (#218).
  const unsynced = states.filter((state) => state.unsynced > 0)
  if (unsynced.length > 0) {
    return (
      <div className="import-strip" role="status">
        <p className="import-text">
          {unsynced.map((state, index) => (
            <span key={state.accountId}>
              {index > 0 ? ' ' : null}
              <strong>{state.account}</strong> has {state.unsynced}{' '}
              {state.unsynced === 1 ? 'change' : 'changes'} the mail server has not taken yet.
              {state.writeback ? ` The server said: ${state.writeback}` : ''}
            </span>
          ))}
        </p>
        <button className="btn-primary import-btn" type="button" onClick={() => void resend()}>
          Send again
        </button>
      </div>
    )
  }

  // Nothing to say once every ledger has closed: the inbox itself is the answer.
  const speaking = states.filter((state) => state.state === 'running' || state.state === 'failed')
  if (speaking.length === 0 && failure === '') return null

  if (failure !== '') {
    return (
      <div className="import-strip import-strip-failed" role="alert">
        <p className="import-text">{failure}</p>
      </div>
    )
  }

  return (
    <>
      {speaking.map((state) =>
        state.state === 'failed' ? (
          <div className="import-strip import-strip-failed" role="alert" key={state.accountId}>
            <p className="import-text">
              <strong>{state.account}</strong> could not be imported. {state.error}
            </p>
            <button
              className="btn-primary import-btn"
              type="button"
              onClick={() => void resume(state.accountId)}
            >
              Try again
            </button>
          </div>
        ) : (
          <Strip state={state} key={state.accountId} />
        ),
      )}
    </>
  )
}

/** Strip is one account's import, drawn from its own ledger. */
function Strip({ state }: { state: ImportState }) {
  const percent = state.total > 0 ? Math.min(100, Math.round((state.stored / state.total) * 100)) : 0
  return (
    <div className="import-strip" aria-live="polite">
      <p className="import-text">
        Importing <strong>{state.account}</strong> — {state.pages} {state.pages === 1 ? 'page' : 'pages'}{' '}
        done, {state.stored} of {state.total} messages stored.
      </p>
      <div className="import-bar" role="progressbar" aria-valuenow={percent} aria-valuemin={0} aria-valuemax={100}>
        <span style={{ width: `${percent}%` }} />
      </div>
    </div>
  )
}
