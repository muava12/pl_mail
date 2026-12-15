import { useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import { DEFAULT_VACATION, vacationApi, type Vacation as Settings } from './api'
import { FieldLabel } from '../ui/FieldLabel'

/**
 * Settings → Vacation responder. While it is on, mail that arrives from a person
 * is answered once, with the message below, and the same sender hears nothing
 * again for the period the screen sets.
 *
 * Nobody has to write the refusals down: bulk mail, a mailing list, a machine's
 * Auto-Submitted message and a no-reply sender are all answered by nothing,
 * whatever this screen says. That is the difference between an autoresponder and a
 * mail loop.
 *
 * Saved by a button, for the reason the signature is: a half-typed message sent to
 * every correspondent is not a choice anyone made.
 */
export function Vacation() {
  const [current, setCurrent] = useState<Settings>(DEFAULT_VACATION)
  const [saved, setSaved] = useState<Settings>(DEFAULT_VACATION)
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const stored = await vacationApi.read()
        if (cancelled) return
        setCurrent(stored)
        setSaved(stored)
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

  async function save() {
    setBusy(true)
    setError('')
    try {
      const stored = await vacationApi.save(current)
      setCurrent(stored)
      setSaved(stored)
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  const dirty =
    current.enabled !== saved.enabled ||
    current.subject !== saved.subject ||
    current.body !== saved.body ||
    current.periodDays !== saved.periodDays

  return (
    <section className="pane settings-pane" aria-labelledby="vacation-head">
      <div className="pane-head">
        <h2 className="pane-title" id="vacation-head">
          Vacation responder
        </h2>
      </div>
      <p className="pane-note">
        Answers each sender once while you are away. Newsletters, mailing lists and machine mail are
        never answered.
      </p>

      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}

      <div className="settings-form">
        <label className="appearance-choice">
          <input
            type="checkbox"
            checked={current.enabled}
            onChange={(event) => setCurrent({ ...current, enabled: event.target.checked })}
            data-testid="vacation-enabled"
          />
          <span>Answer mail while I am away</span>
        </label>

        <label className="composer-field">
          <FieldLabel optional>Subject (leave empty to use the sender’s own subject)</FieldLabel>
          <input
            value={current.subject}
            maxLength={255}
            onChange={(event) => setCurrent({ ...current, subject: event.target.value })}
            data-testid="vacation-subject"
          />
        </label>

        <label className="composer-field">
          <FieldLabel>Message</FieldLabel>
          <textarea
            value={current.body}
            maxLength={4000}
            onChange={(event) => setCurrent({ ...current, body: event.target.value })}
            data-testid="vacation-body"
          />
        </label>

        <label className="composer-field">
          <FieldLabel>Answer the same sender again after (days)</FieldLabel>
          <input
            type="number"
            min={1}
            max={90}
            value={current.periodDays}
            onChange={(event) =>
              setCurrent({ ...current, periodDays: Number(event.target.value) || 1 })
            }
            data-testid="vacation-period"
          />
        </label>

        <div className="composer-actions">
          <button
            type="button"
            className="btn-primary"
            disabled={!loaded || busy || !dirty}
            onClick={() => void save()}
            data-testid="vacation-save"
          >
            {busy ? 'Saving…' : 'Save responder'}
          </button>
        </div>

        {current.enabled && saved.enabled ? (
          <p className="pane-note" data-testid="vacation-on">
            On. One answer per sender every {saved.periodDays} day
            {saved.periodDays === 1 ? '' : 's'}.
          </p>
        ) : null}
      </div>
    </section>
  )
}
