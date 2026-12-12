import { useCallback, useEffect, useState } from 'react'
import { Link } from 'react-router-dom'
import { ApiError } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import { runSelfTest } from './api'
import { summary, resultBlock, verdict, when, type Report } from './selfTest'
import './admin.css'

/**
 * Self test: one screen that proves the parts of this server from the browser.
 *
 * It asks the server, and the server does the work: a database ping, a login to
 * every account's IMAP server and submission server, the send queue's depth and
 * age, and how many push clients are connected. Nothing on this screen is
 * inferred from the bundle, and nothing it draws is a green tick the server did
 * not give it.
 *
 * The run happens once when the screen opens and again on the button. There is no
 * timer: each row is a network round trip to a mail server, and a screen that ran
 * the checks on a cycle would keep doing that to every tab that stays open.
 */
export function SelfTest() {
  const [report, setReport] = useState<Report | null>(null)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  const run = useCallback(async () => {
    setBusy(true)
    try {
      setReport(await runSelfTest())
      setError('')
      setNotice('')
    } catch (err) {
      setError(messageOf(err))
      if (err instanceof ApiError && err.status !== 0) {
        // A refusal is the answer, not a failed attempt: the report the server
        // sent before this moment describes somebody else's instance.
        setReport(null)
      }
    } finally {
      setBusy(false)
    }
  }, [])

  useEffect(() => {
    void run()
  }, [run])

  async function copy() {
    if (!report) return
    const text = resultBlock(report)
    if (!navigator.clipboard) {
      setNotice('This browser has no clipboard. Select the block and copy it by hand.')
      return
    }
    try {
      await navigator.clipboard.writeText(text)
      setNotice('Copied.')
    } catch {
      setNotice('The browser refused the clipboard. Select the block and copy it by hand.')
    }
  }

  return (
    <div className="ops">
      <header className="ops-head">
        <h1 className="ops-title">Self test</h1>
        <div className="ops-actions">
          <Link className="btn-quiet" to="/admin">
            Operations
          </Link>
          <button className="btn-quiet" type="button" onClick={() => void run()} disabled={busy}>
            {busy ? 'Running…' : 'Run again'}
          </button>
        </div>
      </header>

      {error ? <p className="auth-error">{error}</p> : null}

      {report ? (
        <>
          <section className="ops-card" aria-labelledby="selftest-checks">
            <h2 className="ops-card-title" id="selftest-checks">
              Checks
            </h2>
            <p className="selftest-verdict">
              {verdict(report)}
              <span className="selftest-counts">
                {summary(report)}
                {when(report.at) ? ` · ${when(report.at)}` : ''}
              </span>
            </p>
            <ul className="selftest-rows">
              {report.checks.map((check) => (
                <li key={check.key} className={check.status === 'fail' ? 'selftest-row is-fail' : 'selftest-row'}>
                  <span className={`selftest-badge is-${check.status}`}>{check.status}</span>
                  <span className="selftest-title">{check.title}</span>
                  <span className="selftest-detail">{check.detail}</span>
                </li>
              ))}
            </ul>
            <p className="ops-note">
              Read only. Each login opens a connection, authenticates and closes it, and the submission
              check stops before an envelope: no message is sent, no row is written and the schema is not
              touched. A row says <code>skip</code> when the account has no server of that kind, which is
              not a fault.
            </p>
          </section>

          <section className="ops-card" aria-labelledby="selftest-block">
            <h2 className="ops-card-title" id="selftest-block">
              Copyable result
            </h2>
            <pre className="selftest-block">{resultBlock(report)}</pre>
            <div className="ops-actions">
              <button className="btn-quiet" type="button" onClick={() => void copy()}>
                Copy
              </button>
              {notice ? (
                <span className="selftest-notice" role="status">
                  {notice}
                </span>
              ) : null}
            </div>
          </section>
        </>
      ) : busy ? (
        <p className="empty">Running the checks. Each account is a login to its mail server, so this can
        take a few seconds.</p>
      ) : null}
    </div>
  )
}
