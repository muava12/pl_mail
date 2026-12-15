import { useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import { identity } from '../compose/api'
import { FieldLabel } from '../ui/FieldLabel'

/**
 * Settings → Signature. The sign-off the composer shows and the queue appends to
 * every message sent from this identity.
 *
 * It is saved by a button rather than on every keystroke, unlike appearance: a
 * half-typed sign-off is not a choice, and a save per keystroke would put "Ad",
 * "Ada" and "Ada L" on the wire before the one that was meant.
 *
 * The column holds 255 characters (user.signature, frozen schema), so the field
 * says how much is left instead of letting a save fail at the limit.
 */
const LIMIT = 255

export function Signature() {
  const [text, setText] = useState('')
  const [saved, setSaved] = useState('')
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const who = await identity.read()
        if (cancelled) return
        setText(who.signature)
        setSaved(who.signature)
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
      const who = await identity.save(text)
      setSaved(who.signature)
      setText(who.signature)
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  const remaining = LIMIT - text.length

  return (
    <section className="pane settings-pane" aria-labelledby="signature-head">
      <div className="pane-head">
        <div className="settings-card-heading">
          <h2 className="pane-title" id="signature-head">
            Signatures
          </h2>
          <p className="settings-card-note">What is added to the bottom of the messages you write.</p>
        </div>
      </div>
      <p className="pane-note">
        The composer shows it below the message and keeps it out of the draft, so editing a draft
        never adds a second copy.
      </p>

      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}

      <label className="composer-field">
        <FieldLabel optional>Sign-off</FieldLabel>
        <textarea
          name="signature"
          rows={4}
          data-testid="signature-text"
          disabled={!loaded || busy}
          maxLength={LIMIT}
          placeholder={'Ada Lovelace\nada@example.test'}
          value={text}
          onChange={(event) => setText(event.target.value)}
        />
      </label>

      <p className="pane-note" data-testid="signature-remaining">
        {remaining} characters left
      </p>

      <div className="composer-actions">
        <button
          type="button"
          className="btn-primary"
          data-testid="signature-save"
          disabled={!loaded || busy || text === saved}
          onClick={() => void save()}
        >
          {busy ? 'Saving…' : 'Save signature'}
        </button>
      </div>

      {text === saved && saved !== '' ? (
        <p className="composer-note" role="status">
          Saved.
        </p>
      ) : null}
    </section>
  )
}
