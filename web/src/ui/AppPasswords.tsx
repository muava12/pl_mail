import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { api, type AppPassword } from '../auth/api'
import { messageOf, useAuth } from '../auth/AuthGate'
import { FieldLabel } from './FieldLabel'

/**
 * Settings → App passwords. A minted secret is shown here exactly once: the
 * server keeps only its digest, so a secret this screen loses is replaced, never
 * recovered. That is why the new secret gets its own panel and the list never
 * carries one.
 */
export function AppPasswords() {
  const { user, signOut } = useAuth()
  const [tokens, setTokens] = useState<AppPassword[] | null>(null)
  const [loadError, setLoadError] = useState('')
  const [name, setName] = useState('')
  const [minted, setMinted] = useState<string>('')
  const [error, setError] = useState('')
  const [busy, setBusy] = useState(false)

  const load = useCallback(async () => {
    try {
      const answer = await api.appPasswords()
      setTokens(answer.appPasswords)
      setLoadError('')
    } catch (err) {
      setLoadError(messageOf(err))
    }
  }, [])

  useEffect(() => {
    void load()
  }, [load])

  async function mint(event: FormEvent) {
    event.preventDefault()
    setBusy(true)
    setError('')
    try {
      const answer = await api.mintAppPassword(name)
      setMinted(answer.secret)
      setName('')
      await load()
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  async function revoke(id: number) {
    setBusy(true)
    setError('')
    try {
      await api.revokeAppPassword(id)
      await load()
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  // The address a mail client is pointed at. The reference prints the server's own
  // public address there; this reads the one the browser is already using, so a
  // deployment behind a proxy names the name people type rather than a container's.
  const sessionUrl = `${window.location.origin}/jmap/session`

  return (
    <>
      {/* Two cards, in the reference's order: the passwords, then where a client
          points at this server (#123). It drew one card with an h1, which the
          pane's own band now carries. */}
      <section className="pane settings-pane">
        <div className="pane-head">
          <div className="settings-card-heading">
            <h2 className="pane-title">App passwords</h2>
            <p className="settings-card-note">
              Sign in to third-party mail apps that speak JMAP. Each app gets its own password you can
              revoke on its own.
            </p>
          </div>
          <button className="btn-quiet" type="button" onClick={() => void signOut()}>
            Sign out
          </button>
        </div>
        <p className="pane-note">Signed in as {user.email}.</p>

        <form className="settings-form" onSubmit={(event) => void mint(event)}>
          <label className="auth-field">
            <FieldLabel>What is it for?</FieldLabel>
            <input
              name="name"
              maxLength={100}
              placeholder="Phone"
              required
              value={name}
              onChange={(event) => setName(event.target.value)}
            />
          </label>
          <button className="btn-primary" type="submit" disabled={busy}>
            Create app password
          </button>
        </form>

        {minted ? (
          <div className="secret-panel" role="status">
            <p className="secret-head">Copy this now. It is not shown again.</p>
            <code className="secret-value">{minted}</code>
            <button className="btn-quiet" type="button" onClick={() => setMinted('')}>
              I have copied it
            </button>
          </div>
        ) : null}

        {error ? (
          <p className="auth-error" role="alert">
            {error}
          </p>
        ) : null}

        {loadError ? (
          <p className="auth-error" role="alert">
            {loadError}
          </p>
        ) : null}

        {tokens === null ? <p className="pane-note">Loading…</p> : null}
        {tokens !== null && tokens.length === 0 ? (
          <p className="pane-note">No app passwords yet.</p>
        ) : null}

        {tokens !== null && tokens.length > 0 ? (
          <ul className="token-list">
            {tokens.map((token) => (
              <li key={token.id} className="token-row">
                <div className="token-main">
                  <span className="token-name">{token.name}</span>
                  <code className="token-hint">{token.hint}…</code>
                </div>
                <div className="token-meta">
                  {token.revokedAt ? (
                    <span className="token-revoked">Revoked {shortDate(token.revokedAt)}</span>
                  ) : (
                    <span>
                      Created {shortDate(token.createdAt)}
                      {token.lastUsedAt ? ` · last used ${shortDate(token.lastUsedAt)}` : ' · never used'}
                    </span>
                  )}
                </div>
                {token.revokedAt ? null : (
                  <button className="btn-quiet" type="button" disabled={busy} onClick={() => void revoke(token.id)}>
                    Revoke
                  </button>
                )}
              </li>
            ))}
          </ul>
        ) : null}
      </section>

      <section className="pane settings-pane">
        <div className="pane-head">
          <h2 className="pane-title">Connecting an app</h2>
        </div>
        <p className="pane-note">
          Point the client at this address. It discovers the mail, calendars and contacts this server
          offers, and then asks for one of the passwords above.
        </p>
        <code className="secret-value">{sessionUrl}</code>
      </section>
    </>
  )
}

function shortDate(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
}
