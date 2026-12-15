/**
 * Settings → AI (#38).
 *
 * Semantic search over this person's own mail and a summary of one conversation,
 * both against any endpoint that speaks the OpenAI request format. There was no
 * screen for any of it, so the feature could only be read in code.
 *
 * Three things the screen refuses to fake:
 *
 *   - Off is drawn as off. A fresh server answers every feature as unusable and
 *     says which of the two switches is the one holding it shut, instead of
 *     showing a working-looking switch that saves a preference nothing acts on.
 *   - The token is never read back. The field is empty with a mask as its
 *     placeholder, `hasKey` says whether one is stored, and an empty field on a
 *     save keeps the stored one.
 *   - The Test button answers with the endpoint's own words. A server that is
 *     unplugged prints "could not be reached" rather than a spinner that stops.
 *
 * The endpoint form is drawn only for the operator, because the write route
 * refuses everybody else: a form that can only answer 403 is a form that lies.
 * The two per-feature switches are every signed-in person's own.
 *
 * WHAT IS NOT HERE YET: the summary button that sits beside a conversation, and
 * the semantic rows under a search's exact matches. Both routes exist and both
 * are per-person switched (`POST /api/ai/summary`, `GET /api/ai/search`), and
 * each lands in the view that draws it rather than in this card.
 */
import { useEffect, useState } from 'react'
import { ApiError } from '../auth/api'
import { messageOf } from '../auth/AuthGate'
import {
  DEFAULT_FORM,
  PROVIDER_CHOICES,
  SECRET_MASK,
  addressField,
  featureOf,
  formOf,
  missingWords,
  providersOf,
  saveIsReady,
  switchDisabled,
  switchNote,
  whyUnusable,
  type AiFeatureName,
  type AiForm,
  type AiProvider,
  type AiScreen,
} from './ai'
import { FieldLabel } from '../ui/FieldLabel'

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  let response: Response
  try {
    response = await fetch(path, init)
  } catch {
    throw new ApiError(0, 'The server is not answering. Check the connection and try again.')
  }
  const text = await response.text()
  let body: unknown = null
  if (text) {
    try {
      body = JSON.parse(text)
    } catch {
      body = null
    }
  }
  if (!response.ok) {
    const message =
      body && typeof body === 'object' && 'error' in body && typeof body.error === 'string'
        ? body.error
        : `The server answered ${response.status}. Try again.`
    throw new ApiError(response.status, message)
  }
  return body as T
}

const json = { 'Content-Type': 'application/json' }

export function Ai() {
  const [screen, setScreen] = useState<AiScreen | null>(null)
  const [form, setForm] = useState<AiForm>(DEFAULT_FORM)
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState('')
  const [error, setError] = useState('')
  const [notice, setNotice] = useState('')

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const body = await call<AiScreen>('/api/settings/ai')
        if (cancelled) return
        setScreen(body)
        setForm(formOf(body.config))
      } catch (err) {
        if (!cancelled) setError(messageOf(err))
      } finally {
        if (!cancelled) setLoaded(true)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  function accept(body: AiScreen) {
    setScreen(body)
    setForm(formOf(body.config))
  }

  function change<K extends keyof AiForm>(key: K, value: AiForm[K]) {
    setForm((current) => ({ ...current, [key]: value }))
  }

  async function save() {
    setBusy('save')
    setError('')
    setNotice('')
    try {
      const body = await call<AiScreen>('/api/settings/ai', {
        method: 'PUT',
        headers: json,
        body: JSON.stringify({
          enabled: form.enabled,
          provider: form.provider,
          baseUrl: form.baseUrl,
          apiKey: form.apiKey,
          chatModel: form.chatModel,
          embeddingModel: form.embeddingModel,
          searchEnabled: form.searchEnabled,
          summaryEnabled: form.summaryEnabled,
          queryInstruction: form.queryInstruction,
        }),
      })
      accept(body)
      setNotice('Saved. The Test button asks the endpoint whether it answers.')
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy('')
    }
  }

  async function test() {
    setBusy('test')
    setError('')
    setNotice('')
    try {
      const body = await call<{ reachable: boolean; models: string[]; message: string }>(
        '/api/settings/ai/test',
        { method: 'POST', headers: json },
      )
      setNotice(
        body.reachable && body.models.length > 0
          ? `${body.message} Models: ${body.models.slice(0, 8).join(', ')}${body.models.length > 8 ? '…' : ''}`
          : body.message,
      )
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy('')
    }
  }

  async function setPersonal(name: AiFeatureName, on: boolean) {
    if (!screen) return
    const current = {
      search: featureOf(screen, 'search')?.personal ?? false,
      summary: featureOf(screen, 'summary')?.personal ?? false,
    }
    const next = { ...current, [name]: on }

    setBusy(`prefs-${name}`)
    setError('')
    setNotice('')
    try {
      const body = await call<AiScreen>('/api/settings/ai/prefs', {
        method: 'PUT',
        headers: json,
        body: JSON.stringify({ search: next.search, summary: next.summary }),
      })
      accept(body)
      setNotice(on ? 'Switched on for you.' : 'Switched off for you. Nothing here will reach a model.')
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy('')
    }
  }

  if (!loaded && !screen && !error) {
    return (
      <section className="pane settings-pane" aria-labelledby="ai-head">
        <div className="pane-head">
          <h2 className="pane-title" id="ai-head">
            AI
          </h2>
        </div>
        <p className="pane-note">Loading…</p>
      </section>
    )
  }

  const features: { name: AiFeatureName }[] = [{ name: 'search' }, { name: 'summary' }]

  return (
    <section className="pane settings-pane" aria-labelledby="ai-head">
      <div className="pane-head">
        <h2 className="pane-title" id="ai-head">
          AI
        </h2>
      </div>
      <p className="pane-note">
        Works with two dialects: the OpenAI request format (a model on your own network, a hosted
        provider, or Ollama behind <code>/v1</code>) and Ollama's own API. Both features start off
        and stay off until they are switched on here.
      </p>

      {error ? (
        <p className="auth-error" role="alert" data-testid="ai-error">
          {error}
        </p>
      ) : null}
      {notice ? (
        <p className="pane-note" role="status" data-testid="ai-notice">
          {notice}
        </p>
      ) : null}

      {/* The person's own two switches, first: they are what most people came
          for, and they are the two that need no permission. */}
      {features.map(({ name }) => {
        const feature = screen ? featureOf(screen, name) : null
        const disabled = switchDisabled(feature) || busy !== ''
        return (
          <label className="composer-field" key={name}>
            <FieldLabel>{feature?.label ?? name}</FieldLabel>
            <input
              type="checkbox"
              checked={feature?.personal ?? false}
              disabled={disabled}
              title={whyUnusable(feature) ?? undefined}
              onChange={(event) => void setPersonal(name, event.target.checked)}
              data-testid={`ai-switch-${name}`}
            />
            <span className="pane-note" data-testid={`ai-switch-note-${name}`}>
              {switchNote(feature)}
            </span>
          </label>
        )
      })}

      {/* The endpoint, for the operator only. */}
      {screen?.operator ? (
        <div className="settings-form" data-testid="ai-endpoint">
          <div>
            <h3 className="pane-title">Endpoint</h3>
            <span className="pane-note" data-testid="ai-endpoint-state">
              {screen.config.enabled ? 'Switched on for this server' : 'Switched off for this server'}
            </span>
          </div>

          {screen.config.missing.length > 0 ? (
            <p className="pane-note" data-testid="ai-missing">
              Still to fill in: {missingWords(screen.config.missing).join(', ')}.
            </p>
          ) : null}

          <label className="composer-field">
            <FieldLabel>Dialect</FieldLabel>
            <select
              value={form.provider}
              onChange={(event) => change('provider', event.target.value as AiProvider)}
              data-testid="ai-provider"
            >
              {providersOf(screen.config).map((choice) => (
                <option key={choice.value} value={choice.value}>
                  {choice.label}
                </option>
              ))}
            </select>
            <span className="pane-note">
              {PROVIDER_CHOICES.find((choice) => choice.value === form.provider)?.address}
            </span>
          </label>

          <label className="composer-field">
            <FieldLabel>{addressField(form.provider).label}</FieldLabel>
            <input
              value={form.baseUrl}
              onChange={(event) => change('baseUrl', event.target.value)}
              placeholder={addressField(form.provider).placeholder}
              autoComplete="off"
              spellCheck={false}
              data-testid="ai-base-url"
            />
          </label>

          <label className="composer-field">
            <FieldLabel optional>API key</FieldLabel>
            <input
              type="password"
              value={form.apiKey}
              placeholder={screen.config.hasKey ? SECRET_MASK : 'Leave empty for a server that needs none'}
              onChange={(event) => change('apiKey', event.target.value)}
              autoComplete="off"
              data-testid="ai-api-key"
            />
            <span className="pane-note" data-testid="ai-key-state">
              {screen.config.hasKey
                ? 'A key is stored, sealed. Leave this empty to keep it.'
                : 'No key is stored yet.'}
            </span>
          </label>

          <label className="composer-field">
            <FieldLabel optional>Chat model (summaries)</FieldLabel>
            <input
              value={form.chatModel}
              onChange={(event) => change('chatModel', event.target.value)}
              autoComplete="off"
              spellCheck={false}
              data-testid="ai-chat-model"
            />
          </label>

          <label className="composer-field">
            <FieldLabel optional>Embedding model (search by meaning)</FieldLabel>
            <input
              value={form.embeddingModel}
              onChange={(event) => change('embeddingModel', event.target.value)}
              autoComplete="off"
              spellCheck={false}
              data-testid="ai-embedding-model"
            />
          </label>

          <label className="composer-field">
            <FieldLabel optional>Instruction added before a search query</FieldLabel>
            <input
              value={form.queryInstruction}
              onChange={(event) => change('queryInstruction', event.target.value)}
              autoComplete="off"
              spellCheck={false}
              data-testid="ai-query-instruction"
            />
            <span className="pane-note">
              Embedding models are asymmetric. Qwen wants{' '}
              <code>Instruct: Retrieve mail that answers the query{'\n'}Query: </code> with its
              trailing space, which is what separates it from the words you type.
            </span>
          </label>

          <fieldset className="appearance-group">
            <legend>This server may use the model for</legend>
            <label>
              <input
                type="checkbox"
                checked={form.searchEnabled}
                onChange={(event) => change('searchEnabled', event.target.checked)}
                data-testid="ai-enable-search"
              />{' '}
              Search by meaning
            </label>
            <label>
              <input
                type="checkbox"
                checked={form.summaryEnabled}
                onChange={(event) => change('summaryEnabled', event.target.checked)}
                data-testid="ai-enable-summary"
              />{' '}
              Summarising a conversation
            </label>
            <label>
              <input
                type="checkbox"
                checked={form.enabled}
                onChange={(event) => change('enabled', event.target.checked)}
                data-testid="ai-enable"
              />{' '}
              Everything above (the master switch)
            </label>
          </fieldset>

          <div className="composer-actions">
            <button
              type="button"
              className="btn-primary"
              disabled={busy !== '' || !saveIsReady(form)}
              onClick={() => void save()}
              data-testid="ai-save"
            >
              {busy === 'save' ? 'Saving…' : 'Save'}
            </button>
            <button
              type="button"
              className="btn-quiet"
              disabled={busy !== '' || screen.config.baseUrl === ''}
              onClick={() => void test()}
              data-testid="ai-test"
            >
              {busy === 'test' ? 'Asking…' : 'Test endpoint'}
            </button>
          </div>
        </div>
      ) : null}

      <p className="pane-note">
        Nothing is sent anywhere until a feature is switched on for this server and for you, and
        then only when you ask for it. The summary button sits beside a conversation; matches by
        meaning appear under a search's exact matches, labelled as such.
      </p>
    </section>
  )
}
