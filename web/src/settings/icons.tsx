// The icons of the settings tree: one per area, drawn the way the rest of the
// chrome is drawn (ui/icons.tsx: 24-unit box, 1.7 stroke, round caps and joins).
//
// WHAT THE PHP APP DRAWS. The reference gives every area a Font Awesome class in
// SettingsNavigation::TABLE — `fa-solid fa-user` for Account, `fa-solid fa-plug`
// for Integrations, and so on. Those are webfont glyphs the repo does not
// contain, and the comments in ui/icons.tsx say how much of that geometry the
// port copies. Each glyph below names the class it stands in for, and the same
// class is what `sections.ts` records, so the two cannot drift apart silently.
//
// Area icons and no page icons: the reference tree marks areas only, and a
// twenty-nine-leaf list with a glyph on every leaf is noise rather than help.

import type { AreaIcon } from './sections'

type IconProps = { size?: number; className?: string }

function svg(paths: React.ReactNode, { size = 16, className }: IconProps = {}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      aria-hidden="true"
    >
      {paths}
    </svg>
  )
}

/** Same box, drawn solid: the glyphs the reference sets in its solid style. */
function solid(paths: React.ReactNode, { size = 16, className }: IconProps = {}) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor" className={className} aria-hidden="true">
      {paths}
    </svg>
  )
}

export const SettingsIcons: Record<AreaIcon, (p?: IconProps) => React.ReactNode> = {
  // fa-solid fa-user — Account
  account: (p) => solid(<><circle cx="12" cy="8" r="4" /><path d="M4 21a8 8 0 0 1 16 0z" /></>, p),
  // fa-solid fa-sliders — General
  general: (p) =>
    svg(
      <>
        <path d="M3 7h10" /><path d="M17 7h4" />
        <path d="M3 12h4" /><path d="M11 12h10" />
        <path d="M3 17h12" /><path d="M19 17h2" />
        <circle cx="15" cy="7" r="2" /><circle cx="9" cy="12" r="2" /><circle cx="17" cy="17" r="2" />
      </>,
      p,
    ),
  // fa-solid fa-at — Mail accounts
  'mail-accounts': (p) =>
    svg(<><circle cx="12" cy="12" r="4" /><path d="M16 8v4.5a3.5 3.5 0 0 0 7 0V12a11 11 0 1 0-4 8.5" /></>, p),
  // fa-solid fa-inbox — Inbox
  inbox: (p) =>
    svg(
      <>
        <path d="M3 13.5V19h18v-5.5" />
        <path d="M3 13.5h4.5l1.5 2.5h6l1.5-2.5H21" />
        <path d="M3 13.5 6.5 5h11L21 13.5" />
      </>,
      p,
    ),
  // fa-solid fa-magnifying-glass — Search
  search: (p) => svg(<><circle cx="11" cy="11" r="6.5" /><path d="M16 16l4 4" /></>, p),
  // fa-solid fa-pen — Reading & writing
  'reading-writing': (p) =>
    svg(<><path d="M16.5 3.5 20.5 7.5 8 20H4v-4z" /><path d="M14 6l4 4" /></>, p),
  // fa-regular fa-calendar — Calendar & contacts
  calendar: (p) =>
    svg(
      <>
        <rect x="3.5" y="5" width="17" height="15" rx="2" />
        <path d="M3.5 10h17" /><path d="M8 3v4" /><path d="M16 3v4" />
      </>,
      p,
    ),
  // fa-solid fa-wand-magic-sparkles — Assistant & automation
  assistant: (p) =>
    svg(
      <>
        <path d="M3.5 20.5 14 10" /><path d="M14 10l2.5 2.5" />
        <path d="M18 3v4" /><path d="M16 5h4" />
        <path d="M20.5 12.5v3" /><path d="M19 14h3" />
      </>,
      p,
    ),
  // fa-solid fa-plug — Integrations
  integrations: (p) =>
    svg(
      <>
        <path d="M9 3v5" /><path d="M15 3v5" />
        <path d="M6.5 8h11v3.5a5.5 5.5 0 0 1-11 0z" />
        <path d="M12 17v4" />
      </>,
      p,
    ),
  // fa-solid fa-user-shield — the operator screen, which no settings area owns
  admin: (p) =>
    svg(<><path d="M12 3 5 6v6c0 4.5 3 7.4 7 9 4-1.6 7-4.5 7-9V6z" /><path d="M9.5 11.5l2 2 3.5-3.5" /></>, p),
}
