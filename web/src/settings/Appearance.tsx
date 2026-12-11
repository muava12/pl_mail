import { useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import {
  appearanceApi,
  DEFAULT_APPEARANCE,
  DENSITIES,
  FONT_SCALES,
  paint,
  THEMES,
  type Appearance as Settings,
} from './api'

/**
 * Settings → Appearance. Three axes, and every one of them saves the moment it is
 * touched: there is no save button, because a reload must never show a choice that
 * was made but not kept. The choice lives on the server against the signed-in
 * person, so it follows them to the next browser and the next phone.
 */
export function Appearance() {
  const [current, setCurrent] = useState<Settings>(DEFAULT_APPEARANCE)
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const stored = await appearanceApi.read()
        if (cancelled) return
        setCurrent(stored)
        paint(stored)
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

  async function choose(next: Settings) {
    const before = current
    setCurrent(next)
    paint(next)
    setError('')
    try {
      await appearanceApi.save(next)
    } catch (err) {
      // A save that failed must not leave the screen claiming a setting the
      // server never kept, so the previous one goes back on.
      setCurrent(before)
      paint(before)
      setError(messageOf(err))
    }
  }

  return (
    <section className="pane settings-pane" aria-labelledby="appearance-head">
      <div className="pane-head">
        <h2 className="pane-title" id="appearance-head">
          Appearance
        </h2>
      </div>
      <p className="pane-note">Saved to your account, so it follows you to any browser.</p>

      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}

      <fieldset className="appearance-group">
        <legend>Theme</legend>
        <div className="appearance-choices">
          {THEMES.map((theme) => (
            <label key={theme.value} className="appearance-choice" data-theme-swatch={theme.value}>
              <input
                type="radio"
                name="theme"
                value={theme.value}
                checked={current.theme === theme.value}
                onChange={() => void choose({ ...current, theme: theme.value })}
              />
              <span className="swatch" data-swatch={theme.value} aria-hidden="true" />
              <span>{theme.label}</span>
            </label>
          ))}
        </div>
      </fieldset>

      <fieldset className="appearance-group">
        <legend>Density</legend>
        <div className="appearance-choices">
          {DENSITIES.map((density) => (
            <label key={density.value} className="appearance-choice">
              <input
                type="radio"
                name="density"
                value={density.value}
                checked={current.density === density.value}
                onChange={() => void choose({ ...current, density: density.value })}
              />
              <span>{density.label}</span>
            </label>
          ))}
        </div>
      </fieldset>

      <fieldset className="appearance-group">
        <legend>Font size</legend>
        <div className="appearance-choices">
          {FONT_SCALES.map((scale) => (
            <label key={scale.value} className="appearance-choice">
              <input
                type="radio"
                name="fontScale"
                value={scale.value}
                checked={current.fontScale === scale.value}
                onChange={() => void choose({ ...current, fontScale: scale.value })}
              />
              <span>{scale.label}</span>
            </label>
          ))}
        </div>
      </fieldset>

      {loaded ? null : <p className="pane-note">Loading…</p>}
    </section>
  )
}
