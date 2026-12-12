import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import { humanAge, readSnapshot, stamp, type Snapshot } from './api'
import './admin.css'

/**
 * Operations: what the send queue is holding, how many push clients are
 * connected now, and the lines the server just logged. It answers the questions
 * an operator used to need a shell for.
 *
 * The screen reads all three answers at once on every refresh, so the numbers on
 * it describe the same moment. Nothing here polls: a reload is one click, because
 * a screen that refreshes itself costs the server a query per tab forever.
 */
export function Admin() {
  const [snapshot, setSnapshot] = useState<Snapshot | null>(null)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      setSnapshot(await readSnapshot())
      setError('')
    } catch (err) {
      // A 403 is the ordinary answer for a person who is not the operator, so it
      // is shown as the screen's message rather than as a failure to retry.
      setError(messageOf(err))
      if (err instanceof ApiError && err.status === 403) setSnapshot(null)
    } finally {
      setLoaded(true)
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  async function refresh() {
    setBusy(true)
    try {
      await load()
    } finally {
      setBusy(false)
    }
  }

  const queue = snapshot?.queue
  const logs = snapshot?.logs
  const push = snapshot?.push

  return (
    <div className="ops">
      <header className="ops-head">
        <h1 className="ops-title">Operations</h1>
        <div className="ops-actions">
          <Link className="btn-quiet" to="/admin/self-test">
            Self test
          </Link>
          <button className="btn-quiet" type="button" onClick={() => void refresh()} disabled={busy}>
            {busy ? 'Refreshing…' : 'Refresh'}
          </button>
        </div>
      </header>

      {error ? <p className="auth-error">{error}</p> : null}

      {queue ? (
        <section className="ops-card" aria-labelledby="ops-queue">
          <h2 className="ops-card-title" id="ops-queue">
            Send queue
          </h2>
          <dl className="ops-figures">
            <div className="ops-figure">
              <dt className="ops-figure-label">Waiting</dt>
              <dd className="ops-figure-value">{queue.pending}</dd>
            </div>
            <div className="ops-figure">
              <dt className="ops-figure-label">Failed</dt>
              <dd className="ops-figure-value">{queue.failed}</dd>
            </div>
            <div className="ops-figure">
              <dt className="ops-figure-label">Oldest waiting</dt>
              <dd className="ops-figure-value">{humanAge(queue.oldestPendingSeconds)}</dd>
            </div>
          </dl>

          {queue.rows.length === 0 ? (
            <p className="empty">The queue is empty. Nothing is waiting to go out.</p>
          ) : (
            <table className="ops-table">
              <thead>
                <tr>
                  <th scope="col">Message</th>
                  <th scope="col">Due</th>
                  <th scope="col">Failure</th>
                </tr>
              </thead>
              <tbody>
                {queue.rows.map((row) => (
                  <tr key={row.messageId}>
                    <td>
                      <span className="ops-subject">{row.subject || '(no subject)'}</span>
                      <span className="ops-account">{row.account}</span>
                    </td>
                    <td className="ops-when">{stamp(row.dueAt)}</td>
                    <td>
                      {row.sendFailure ? (
                        <span className="ops-code" title={`Failed at ${stamp(row.sendFailedAt)}`}>
                          {row.sendFailure}
                        </span>
                      ) : (
                        <span className="ops-none">not yet tried</span>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
          <p className="ops-note">
            The oldest rows reach the screen first, {queue.rows.length} of them at most. A failure code is
            the reason the worker stored: <code>credential</code> points at APP_ENCRYPTION_KEY and{' '}
            <code>no_server</code> at an account with no SMTP host.
          </p>
        </section>
      ) : null}

      {push ? (
        <section className="ops-card" aria-labelledby="ops-push">
          <h2 className="ops-card-title" id="ops-push">
            Push
          </h2>
          <p className="ops-push">
            <strong>{push.open}</strong> {push.open === 1 ? 'client is' : 'clients are'} connected on the
            event stream right now.
          </p>
          <p className="ops-note">
            One connection is one client holding <code>/jmap/eventsource/</code> open. The count is the
            server's, not a guess from the browser.
          </p>
        </section>
      ) : null}

      {logs ? (
        <section className="ops-card" aria-labelledby="ops-logs">
          <h2 className="ops-card-title" id="ops-logs">
            Recent errors
          </h2>
          {logs.lines.length === 0 ? (
            <p className="empty">The server has logged nothing since it started.</p>
          ) : (
            <ol className="ops-logs">
              {logs.lines.map((line, index) => (
                <li key={`${index}-${line}`} className="ops-log-line">
                  {line}
                </li>
              ))}
            </ol>
          )}
          <p className="ops-note">
            Newest first, {logs.lines.length} of the last {logs.capacity} lines. This buffer lives in the
            server's memory: a restart empties it, and the process log keeps the whole record.
          </p>
        </section>
      ) : null}

      {loaded && !snapshot && !error ? <p className="empty">Nothing to show yet.</p> : null}
    </div>
  )
}
