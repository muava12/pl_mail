// Settings → Appearance (#160): the reference's twelve control groups, not one
// card of three radios.
//
// ── What this page is ─────────────────────────────────────────────────────
// The reference's Appearance screen is one card holding twelve groups: Theme,
// Logo, Layout, Motion, Density, Action buttons, Typography, Accent colour, Main
// pane, Glass, Text, Background. Eleven of them are an `h3` and the twelfth is
// named with a `<span>`; together they are the page's whole outline, and the port
// had three of them. The groups, their order, their headings and their anchors
// live in `appearance.ts` as data, and `appearance.test.mjs` holds that table
// against the Twig template and the English catalogue.
//
// ── What is wired, and what says so ───────────────────────────────────────
// Three settings are on the `user` row: theme, density and font scale. They save
// the moment they are touched, because a reload must never show a choice that was
// made but not kept. The other thirty-odd appearance columns exist in the frozen
// schema (`server/db/schema.sql`) but no route of this port reads or writes them
// yet, so their groups are drawn and disabled: the page shows the control the
// reference shows, and the line at the foot of the card says which three do save.
// A control that silently forgets is the failure this avoids — the same rule the
// encryption page's deferred cards follow (`Encryption.tsx`, LaterCard).
//
// ── Where the numbers come from ──────────────────────────────────────────
// The slider ends and steps are `App\Entity\Embeddable\Appearance::RANGE_*` and
// the template's own `step`, read into `appearance.ts` and compared with that
// class by the test. Nothing here spells a range twice.

import { useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import { LogoTile, DEFAULT_LOGO_MOTIF, LOGO_MOTIFS } from '../ui/logos'
import {
  appearanceApi,
  DEFAULT_APPEARANCE,
  DENSITIES,
  FONT_SCALES,
  paint,
  THEMES,
  type Appearance as Settings,
} from './api'
import {
  ACCENTS,
  ACTION_BUTTON_OPTIONS,
  APPEARANCE_GROUPS,
  DENSITY_SURFACES,
  DEFAULT_ACCENT,
  DEFAULT_SOLID,
  FOLLOW,
  FONT_OPTIONS,
  GLASS_SLIDERS,
  LAYOUT_OPTIONS,
  MOTIF_NAMES,
  MOTION_OPTIONS,
  SAVED_SUMMARY,
  UNSAVED_SUMMARY,
  type AppearanceGroup,
  type SegmentOption,
} from './appearance'
import './appearance.css'

/**
 * Each theme's own colours, drawn the way its tile previews it: the panel's
 * ground and the two dots that stand for its ink and its accent. They are the
 * token values `styles.css` sets for the same three themes, because a tile that
 * previews a palette the page cannot paint is a lie in a square.
 */
const THEME_SWATCHES: Record<string, [ground: string, ink: string, accent: string]> = {
  default: ['#f7f5ef', '#24221d', '#86764e'],
  dark: ['#16150f', '#ece7d9', '#c9b78a'],
  midnight: ['#0b1020', '#dbe4ff', '#8ba4ff'],
}

/** One theme's three preview colours, falling back to the default tokens. */
function swatchOf(theme: string): [string, string, string] {
  return THEME_SWATCHES[theme] ?? ['#f7f5ef', '#24221d', '#86764e']
}

/** The text colours the reference opens its pickers at, from the schema's own defaults. */
const DEFAULT_INK = { ink: '#27272a', muted: '#71717a', faint: '#a1a1aa' }

/** A control the server does not keep answers nothing; a disabled one never fires. */
const noop = () => {}

function groupOf(key: string): AppearanceGroup {
  const found = APPEARANCE_GROUPS.find((group) => group.key === key)
  if (found === undefined) {
    throw new Error(`appearance: no group "${key}" in the table — the page and appearance.ts disagree`)
  }
  return found
}

/**
 * A group's heading, its line and its anchor. The Action buttons group is the one
 * the reference names with a span, so it takes the same text at the same size
 * without adding a level to the outline.
 */
function GroupHead({ of, heading = 'h3' }: { of: AppearanceGroup; heading?: 'h3' | 'span' }) {
  return (
    <div className="appearance-head" id={of.id}>
      {heading === 'h3' ? (
        <h3 className="appearance-heading">{of.heading}</h3>
      ) : (
        <span className="appearance-heading">{of.heading}</span>
      )}
      {of.subheading === undefined ? null : <p className="appearance-subheading">{of.subheading}</p>}
    </div>
  )
}

function Segmented(props: {
  name: string
  /** The group's accessible name: an `aria-label`, or the id of its visible label. */
  label: string
  labelledby?: string
  options: readonly SegmentOption[]
  current: string
  disabled?: boolean
  /** True to name each radio "<label> — <option>": where one page stacks same-worded groups. */
  prefix?: boolean
  onChange?: (value: string) => void
}) {
  const { name, label, labelledby, options, current, disabled = false, prefix = false, onChange } = props
  return (
    <div
      className="appearance-seg"
      role="radiogroup"
      aria-label={labelledby === undefined ? label : undefined}
      aria-labelledby={labelledby}
      data-segmented={name}
    >
      {options.map((option) => (
        <label className="appearance-seg-option" key={option.value}>
          <input
            className="appearance-seg-input"
            type="radio"
            name={name}
            value={option.value}
            checked={current === option.value}
            disabled={disabled}
            aria-label={prefix ? `${label} — ${option.label}` : undefined}
            onChange={(event) => (onChange ?? noop)(event.target.value)}
          />
          <span className="appearance-seg-label" style={{ fontFamily: option.family }}>
            {option.label}
          </span>
        </label>
      ))}
    </div>
  )
}

/**
 * A slider: the label, the reference's hint where it has one, then the range.
 * `labelHidden` is for the one slider the reference draws without a label of its
 * own — the main pane's opacity, which sits under the group that already names
 * it, so the same words twice would read as two controls.
 */
function Slider(props: {
  label: string
  hint?: string
  value: number
  min: number
  max: number
  step: number
  disabled?: boolean
  labelHidden?: boolean
  onChange?: (value: number) => void
}) {
  const { label, hint, value, min, max, step, disabled = false, labelHidden = false, onChange } = props
  return (
    <label className="appearance-slider">
      <span className={labelHidden ? 'appearance-sr' : 'appearance-label'}>{label}</span>
      {hint === undefined ? null : <span className="appearance-hint">{hint}</span>}
      <input
        className="appearance-range"
        type="range"
        min={min}
        max={max}
        step={step}
        value={value}
        disabled={disabled}
        onChange={(event) => (onChange ?? noop)(Number(event.target.value))}
      />
    </label>
  )
}

/** A colour picker: the round well the reference draws, at the reference's size. */
function Colour(props: {
  label: string
  value: string
  disabled?: boolean
  onChange?: (value: string) => void
}) {
  const { label, value, disabled = false, onChange } = props
  return (
    <input
      className="appearance-colour"
      type="color"
      value={value}
      disabled={disabled}
      aria-label={label}
      onChange={(event) => (onChange ?? noop)(event.target.value)}
    />
  )
}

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
        <div className="settings-card-heading">
          <h2 className="pane-title" id="appearance-head">
            Appearance
          </h2>
          <p className="settings-card-note">
            Theme, density, type and background — the whole look of the app, in one place.
          </p>
        </div>
      </div>

      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}

      <div className="appearance-stack">
        {/* ── Theme ─────────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('theme')} />
          {/* One tile per theme this port can paint, in the reference's tile
              shape. The reference's seventh tile is a disclosure over the
              thirty-two logo colourways; this build has no colourway to reveal,
              so it draws no "More themes" tile rather than one that opens
              nothing. */}
          <div className="appearance-tiles">
            {THEMES.map((theme) => {
              const [ground, ink, accent] = swatchOf(theme.value)
              const selected = current.theme === theme.value
              return (
                <button
                  key={theme.value}
                  type="button"
                  className={selected ? 'appearance-tile selected' : 'appearance-tile'}
                  data-theme-name={theme.value}
                  aria-pressed={selected}
                  onClick={() => void choose({ ...current, theme: theme.value })}
                >
                  <span className="appearance-tile-swatch" style={{ background: ground }}>
                    <span className="appearance-tile-dot" style={{ background: ink }} />
                    <span className="appearance-tile-dot" style={{ background: accent }} />
                  </span>
                  <span className="appearance-tile-name">{theme.label}</span>
                </button>
              )
            })}
          </div>
        </section>

        {/* ── Logo ──────────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('logo')} />
          <fieldset className="appearance-set" disabled>
            <legend className="appearance-label">Icon</legend>
            <div className="appearance-tiles">
              {LOGO_MOTIFS.map((motif) => {
                // The app wears the mark in its own design while no motif has been
                // chosen (`DEFAULT_LOGO_MOTIF`), so that tile is the selected one.
                const selected = motif === DEFAULT_LOGO_MOTIF
                return (
                  <button
                    key={motif}
                    type="button"
                    className={selected ? 'appearance-tile selected' : 'appearance-tile'}
                    data-logo-name={motif}
                    aria-pressed={selected}
                  >
                    <LogoTile motif={motif} size={48} className="appearance-icon" />
                    <span className="appearance-tile-name">{MOTIF_NAMES[motif]}</span>
                  </button>
                )
              })}
            </div>
          </fieldset>
        </section>

        {/* ── Layout ────────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('layout')} />
          <Segmented
            name="layout"
            label="Layout"
            options={LAYOUT_OPTIONS}
            current="flat"
            disabled
          />
        </section>

        {/* ── Motion ────────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('motion')} />
          <Segmented
            name="motion"
            label="Motion"
            options={MOTION_OPTIONS}
            current="full"
            disabled
          />
          {/* The one thing about this setting a person would otherwise wonder
              about: it is overruled by the operating system, not merged with it. */}
          <p className="appearance-hint">
            If your system asks for reduced motion, plMail follows that instead — whatever is chosen
            here.
          </p>
        </section>

        {/* ── Density ───────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('density')} />
          <div className="appearance-rows">
            <div>
              <span className="appearance-label" id="density-label">
                Density
              </span>
              <Segmented
                name="density"
                label="Density"
                labelledby="density-label"
                options={DENSITIES}
                current={current.density}
                onChange={(value) => void choose({ ...current, density: value })}
              />
            </div>

            {/* Per surface: the one knob that can honestly differ between the
                three panes, because it is padding inside rows rather than a
                property of the surface under them. */}
            {DENSITY_SURFACES.map((surface) => (
              <div key={surface.field}>
                <span className="appearance-label" id={`density-${surface.field}`}>
                  {surface.label}
                </span>
                <Segmented
                  name={surface.field}
                  label={surface.label}
                  labelledby={`density-${surface.field}`}
                  prefix
                  options={[{ value: '', label: FOLLOW }, ...DENSITIES]}
                  current=""
                  disabled
                />
              </div>
            ))}
          </div>
        </section>

        {/* ── Action buttons ────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('buttons')} heading="span" />
          <Segmented
            name="actionButtons"
            label="Action buttons"
            options={ACTION_BUTTON_OPTIONS}
            current="icons"
            disabled
          />
          {/* Two sample buttons, because nothing else on this page has one, so a
              choice would otherwise show nothing until the reader went back to
              their mail. */}
          <div className="appearance-action-sample" aria-hidden="true">
            <span className="appearance-action-btn">
              <span aria-hidden="true">▤</span>
              <span>Archive</span>
            </span>
            <span className="appearance-action-btn">
              <span aria-hidden="true">🗑</span>
              <span>Delete</span>
            </span>
          </div>
        </section>

        {/* ── Typography ────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('typography')} />
          <div className="appearance-rows">
            <div>
              <span className="appearance-label" id="font-family-label">
                Typeface
              </span>
              <Segmented
                name="fontFamily"
                label="Typeface"
                labelledby="font-family-label"
                options={FONT_OPTIONS}
                current="system"
                disabled
              />
            </div>

            {/* A segmented control rather than the reference's slider: this
                column holds four permitted scales (the server refuses anything
                else), and a range that lets somebody ask for a fifth would be
                the drift the server-side set exists to prevent. */}
            <div>
              <span className="appearance-label" id="font-scale-label">
                Text size
              </span>
              <Segmented
                name="fontScale"
                label="Text size"
                labelledby="font-scale-label"
                options={FONT_SCALES.map((scale) => ({ value: String(scale.value), label: scale.label }))}
                current={String(current.fontScale)}
                onChange={(value) => void choose({ ...current, fontScale: Number(value) })}
              />
              <p className="appearance-hint">
                Applies to the whole interface. The compose window keeps its own font and size —
                those go out with the message.
              </p>
            </div>
          </div>
        </section>

        {/* ── Accent colour ─────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('accent')} />
          <fieldset className="appearance-set" disabled>
            <legend className="appearance-sr">Accent colour</legend>
            <div className="appearance-swatches">
              {ACCENTS.map((hex) => (
                <button
                  key={hex}
                  type="button"
                  className="appearance-accent-dot"
                  style={{ background: hex }}
                  data-accent={hex}
                  aria-label={hex}
                />
              ))}
              <Colour label="Accent colour" value={DEFAULT_ACCENT} disabled />
            </div>
          </fieldset>
        </section>

        {/* ── Main pane ─────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('main')} />
          <fieldset className="appearance-set" disabled>
            <div className="appearance-rows">
              <div>
                <div className="appearance-label-row">
                  <span className="appearance-label" id="main-tint-label">
                    Background tint
                  </span>
                  <Colour label="Background tint" value="#ffffff" disabled />
                </div>
                <Segmented
                  name="mainTintMode"
                  label="Background tint"
                  labelledby="main-tint-label"
                  prefix
                  options={[
                    { value: 'default', label: 'Theme default' },
                    { value: 'custom', label: 'Custom' },
                  ]}
                  current="default"
                  disabled
                />
              </div>

              <div>
                <span className="appearance-label" id="main-alpha-label">
                  Match glass opacity
                </span>
                <Segmented
                  name="mainAlphaMode"
                  label="Match glass opacity"
                  labelledby="main-alpha-label"
                  prefix
                  options={[
                    { value: 'follow', label: FOLLOW },
                    { value: 'custom', label: 'Custom' },
                  ]}
                  current="follow"
                  disabled
                />
                <Slider
                  label="Match glass opacity"
                  value={1}
                  min={0.15}
                  max={1}
                  step={0.01}
                  labelHidden
                  disabled
                />
              </div>
            </div>
          </fieldset>
        </section>

        {/* ── Glass ─────────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('glass')} />
          <fieldset className="appearance-set" disabled>
            <div className="appearance-rows">
              {GLASS_SLIDERS.map((slider) => (
                <Slider
                  key={slider.field}
                  label={slider.label}
                  hint={slider.hint}
                  value={slider.value}
                  min={slider.min}
                  max={slider.max}
                  step={slider.step}
                  disabled
                />
              ))}
            </div>
          </fieldset>
        </section>

        {/* ── Text ──────────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('text')} />
          <fieldset className="appearance-set" disabled>
            <div className="appearance-rows">
              <div>
                <div className="appearance-label-row">
                  <span className="appearance-label" id="ink-mode-label">
                    Text colour
                  </span>
                  <Colour label="Text colour" value={DEFAULT_INK.ink} disabled />
                </div>
                <Segmented
                  name="inkMode"
                  label="Text colour"
                  labelledby="ink-mode-label"
                  prefix
                  options={[
                    { value: 'default', label: 'Theme default' },
                    { value: 'custom', label: 'Custom' },
                  ]}
                  current="default"
                  disabled
                />
              </div>

              <div className="appearance-ink-derived">
                <div className="appearance-label-row">
                  <span className="appearance-label">Muted / Faint</span>
                  <button type="button" className="appearance-link">
                    Auto-derive
                  </button>
                </div>
                <div className="appearance-swatches">
                  <Colour label="Muted" value={DEFAULT_INK.muted} disabled />
                  <Colour label="Faint" value={DEFAULT_INK.faint} disabled />
                </div>
              </div>
            </div>
          </fieldset>
        </section>

        {/* ── Background ────────────────────────────────────────────────── */}
        <section className="appearance-section">
          <GroupHead of={groupOf('background')} />
          <fieldset className="appearance-set" disabled>
            {/* The theme tile and the flat colour are the two ends this build can
                draw. The reference also tiles twenty preset pictures; the port
                ships none of them, and a grid of empty squares would be worse
                than a group that says what it has. */}
            <div className="appearance-tiles appearance-tiles-wide">
              <span className="appearance-bg-tile selected">Theme default</span>
              <span className="appearance-bg-tile">
                <span className="appearance-bg-solid" style={{ background: DEFAULT_SOLID }} />
                <span className="appearance-bg-chip">Solid colour</span>
              </span>
            </div>
          </fieldset>
        </section>
      </div>

      {/* What saves and what does not, said once, at the foot of the card: the
          groups above say it again by drawing their controls disabled, which is a
          state a person can see without reading a sentence twice. It sits here
          rather than under the band so the twelve groups line up with the
          reference's from the first heading down. */}
      <p className="appearance-foot-note">
        {SAVED_SUMMARY} {UNSAVED_SUMMARY}
      </p>

      {loaded ? null : <p className="pane-note">Loading…</p>}
    </section>
  )
}
