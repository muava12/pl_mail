/**
 * Settings → Integrations (#94).
 *
 * An external service needs this server's own OAuth client before any account can
 * be connected: a client ID, a client secret, and the return address registered in
 * that service's console. There was no screen for the first two, so the feature
 * could only be read in code.
 *
 * Three things the screen refuses to fake:
 *
 *   - The secret is never read back. The field is empty with a mask as its
 *     placeholder, hasClientSecret says whether one is stored, and an empty field
 *     on a save keeps the stored one.
 *   - The redirect URI is printed, not typed, and it is the address the connect
 *     flow sends: a copy button puts the exact string into the console.
 *   - Connect stays disabled while a credential is missing, with the reason beside
 *     it. Pressing a button that can only fail is the state this screen replaces.
 *
 * This port has no Google button on the login screen, so nothing here turns one
 * on; the credentials are what the connect flow and any later login use.
 */
import { useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import { integrationsApi } from './api'
import {
  SECRET_MASK,
  formOf,
  linkedLine,
  returnBanner,
  saveIsReady,
  whyConnectIsBlocked,
  type IntegrationForm,
  type IntegrationProvider,
} from './integrations'
import { FieldLabel } from '../ui/FieldLabel'

export function Integrations() {
  const [providers, setProviders] = useState<IntegrationProvider[]>([])
  const [forms, setForms] = useState<Record<string, IntegrationForm>>({})
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  // What the callback left in the address: one confirmation, or the provider's own
  // sentence. Read once, so a reload does not repeat it.
  const [banner] = useState(() => returnBanner(new URLSearchParams(window.location.search)))

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const body = await integrationsApi.read()
        if (cancelled) return
        setProviders(body.providers)
        setForms(Object.fromEntries(body.providers.map((p) => [p.provider, formOf(p)])))
      } catch (err) {
        if (!cancelled) setError(messageOf(err))
      } finally {
        if (!cancelled) setLoaded(true)
      }
    })()
    const clean = new URL(window.location.href)
    if (clean.searchParams.has('integration') || clean.searchParams.has('integrationError')) {
      clean.searchParams.delete('integration')
      clean.searchParams.delete('linked')
      clean.searchParams.delete('integrationError')
      window.history.replaceState({}, '', clean.pathname + clean.search + clean.hash)
    }
    return () => {
      cancelled = true
    }
  }, [])

  function change(provider: string, key: keyof IntegrationForm, value: string) {
    setForms((current) => {
      const base = current[provider] ?? { clientId: '', clientSecret: '' }
      return { ...current, [provider]: { ...base, [key]: value } }
    })
  }

  function accept(body: { providers: IntegrationProvider[] }) {
    setProviders(body.providers)
    setForms((current) => {
      const next = { ...current }
      for (const p of body.providers) {
        // The secret field is always cleared: the server answers no value, and a
        // field left holding what was typed would say "stored" when it is not.
        next[p.provider] = { clientId: p.clientId, clientSecret: '' }
      }
      return next
    })
  }

  async function save(provider: IntegrationProvider) {
    const form = forms[provider.provider]
    if (!form) return
    setBusy(provider.provider)
    setError('')
    setNotice('')
    try {
      const body = await integrationsApi.save(provider.provider, {
        clientId: form.clientId.trim(),
        clientSecret: form.clientSecret.trim(),
      })
      accept(body)
      setNotice(`${provider.label} is saved. You can connect an account now.`)
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy('')
    }
  }

  async function copy(uri: string) {
    setError('')
    if (!navigator.clipboard) {
      setNotice('This browser has no clipboard. Select the address and copy it by hand.')
      return
    }
    try {
      await navigator.clipboard.writeText(uri)
      setNotice('Redirect URI copied. Paste it into the provider console.')
    } catch {
      setNotice('The browser refused the clipboard. Select the address and copy it by hand.')
    }
  }

  return (
    <section className="pane settings-pane" aria-labelledby="integrations-head">
      <div className="pane-head">
        <div className="settings-card-heading">
          <h2 className="pane-title" id="integrations-head">
            Integrations
          </h2>
          <p className="settings-card-note">Attach files from other services, and save attachments to them.</p>
        </div>
      </div>
      <p className="pane-note">
        Connects this server to an outside service with your own OAuth client. Nothing here turns on
        a Google button on the login screen: that stays off in this port, and these credentials are
        what the connect flow uses.
      </p>

      {banner.linked ? (
        <p className="pane-note" role="status" data-testid="integration-linked">
          {banner.linked}
        </p>
      ) : null}
      {banner.problem ? (
        <p className="auth-error" role="alert" data-testid="integration-problem">
          {banner.problem}
        </p>
      ) : null}
      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}
      {notice ? (
        <p className="pane-note" role="status">
          {notice}
        </p>
      ) : null}

      {!loaded && providers.length === 0 && !error ? <p className="pane-note">Loading…</p> : null}

      {providers.map((provider) => {
        const form = forms[provider.provider] ?? formOf(provider)
        const blocked = whyConnectIsBlocked(provider)
        const linked = linkedLine(provider)
        return (
          <div className="settings-form" key={provider.provider} data-testid={`integration-${provider.provider}`}>
            <div>
              <h3 className="pane-title" id={`${provider.provider}-head`}>
                {provider.label}
              </h3>
              <span className="pane-note" data-testid={`integration-state-${provider.provider}`}>
                {provider.configured ? 'Configured' : 'Not configured'}
              </span>
            </div>

            {/* The missing half of the sentence, in the words a person acts on. */}
            {blocked ? (
              <p className="pane-note" data-testid={`integration-missing-${provider.provider}`}>
                {blocked} Create an OAuth client in the {provider.label} console, then paste its
                client ID and client secret here and register the redirect URI below.
              </p>
            ) : null}

            <p className="pane-note">
              Console:{' '}
              <a href={provider.consoleUrl} target="_blank" rel="noreferrer noopener">
                {provider.consoleUrl}
              </a>
            </p>

            <label className="composer-field">
              <FieldLabel>Client ID</FieldLabel>
              <input
                value={form.clientId}
                onChange={(event) => change(provider.provider, 'clientId', event.target.value)}
                autoComplete="off"
                spellCheck={false}
                data-testid={`integration-client-id-${provider.provider}`}
              />
            </label>

            <label className="composer-field">
              <FieldLabel>Client secret</FieldLabel>
              <input
                type="password"
                value={form.clientSecret}
                placeholder={provider.hasClientSecret ? SECRET_MASK : 'Paste the client secret'}
                onChange={(event) => change(provider.provider, 'clientSecret', event.target.value)}
                autoComplete="off"
                data-testid={`integration-client-secret-${provider.provider}`}
              />
              <span className="pane-note" data-testid={`integration-secret-state-${provider.provider}`}>
                {provider.hasClientSecret
                  ? 'A secret is stored, sealed. Leave this empty to keep it.'
                  : 'No secret is stored yet.'}
              </span>
            </label>

            <div className="composer-field">
              <span>Redirect URI (register this in the {provider.label} console)</span>
              <code data-testid={`integration-redirect-uri-${provider.provider}`}>
                {provider.redirectUri}
              </code>
            </div>

            <div className="composer-actions">
              <button
                type="button"
                className="btn-primary"
                disabled={busy !== '' || !saveIsReady(form)}
                onClick={() => void save(provider)}
                data-testid={`integration-save-${provider.provider}`}
              >
                {busy === provider.provider ? 'Saving…' : 'Save credentials'}
              </button>

              {/* Disabled, not hidden: a person has to see that connecting exists
                  and what stops it. The reason is the title, so a pointer and a
                  screen reader both get it. */}
              <button
                type="button"
                className="btn-primary integration-connect"
                disabled={blocked !== null}
                title={blocked ?? undefined}
                data-testid={`integration-connect-${provider.provider}`}
                onClick={() => window.location.assign(`/api/integrations/${provider.provider}/connect`)}
              >
                Connect
              </button>
            </div>

            {linked ? (
              <p className="pane-note" data-testid={`integration-linked-${provider.provider}`}>
                {linked}
              </p>
            ) : (
              <p className="pane-note" data-testid={`integration-nolink-${provider.provider}`}>
                No {provider.label} account is connected yet.
              </p>
            )}

            <div className="composer-actions">
              <button
                type="button"
                className="btn-quiet"
                onClick={() => void copy(provider.redirectUri)}
                data-testid={`integration-copy-${provider.provider}`}
              >
                Copy redirect URI
              </button>
            </div>
          </div>
        )
      })}
    </section>
  )
}
