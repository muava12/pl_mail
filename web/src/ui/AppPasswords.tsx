import { useCallback, useEffect, useState, type FormEvent } from 'react'
import { api, type AppPassword } from '../auth/api'
import { messageOf, useAuth } from '../auth/AuthGate'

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

  return (
    <section className="pane settings-pane">
      <div className="pane-head">
        <h1 className="pane-title">App passwords</h1>
        <button className="btn-quiet" type="button" onClick={() => void signOut()}>
          Sign out
        </button>
      </div>
      <p className="pane-note">
        A mail client signs in to this server with an app password, not with your own password.
        Signed in as {user.email}.
      </p>

      <form className="settings-form" onSubmit={(event) => void mint(event)}>
        <label className="auth-field">
          <span>What is it for?</span>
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
  )
}

function shortDate(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  return date.toLocaleDateString(undefined, { day: 'numeric', month: 'short', year: 'numeric' })
}
