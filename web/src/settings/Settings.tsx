// Settings (#123): the tree on the left, the page it points at on the right.
//
// ── What changed ──────────────────────────────────────────────────────────
// This screen used to draw every card it had, in one column, and that column was
// whatever had been built so far. Now it draws the whole reference tree (see
// sections.ts) and exactly one page: the one the address names. A page whose
// feature exists keeps the screen it already had, unchanged — Accounts, Filters,
// the vacation responder, Integrations, Appearance, Signatures, App passwords,
// Assistant.
// A page whose feature does not exist yet is ComingSoon.tsx. Neither is ever
// blank, and no entry in the tree leads to nothing.
//
// ── Where the address comes from ──────────────────────────────────────────
// The server answers every /settings/* address with the shell, so the tree is the
// only thing that decides what a slug means (router.ts) — the same decision the
// reference makes in SettingsController::page(). An address the tree does not
// have is sent to the default page, which is what a stale bookmark gets there
// too.
//
// Saved by a button, per keystroke, or both: each page below decides for itself,
// as it already did. This screen adds navigation, not behaviour.

import { Navigate, useLocation } from 'react-router-dom'
import { AppPasswords } from '../ui/AppPasswords'
import { Icons } from '../ui/icons'
import { Accounts } from './Accounts'
import { Aliases } from './Aliases'
import { Ai } from './Ai'
import { Appearance } from './Appearance'
import { ComingSoon } from './ComingSoon'
import { Encryption } from './Encryption'
import { Filters } from './Filters'
import { Integrations } from './Integrations'
import { Profile } from './Profile'
import { DEFAULT_SECTION, resolveSettingsPath, sectionPath } from './sections'
import { Security } from './Security'
import { SettingsNav } from './SettingsNav'
import { Signature } from './Signature'
import { Vacation } from './Vacation'
import './settings.css'

/**
 * The screen a live page draws. Keyed by slug rather than listed in the router,
 * so adding a screen is one entry here and one status change in sections.ts.
 */
const LIVE: Record<string, () => React.ReactNode> = {
  profile: Profile,
  accounts: Accounts,
  aliases: Aliases,
  ai: Ai,
  filters: Filters,
  vacation: Vacation,
  integrations: Integrations,
  appearance: Appearance,
  signature: Signature,
  'app-passwords': AppPasswords,
  encryption: Encryption,
  security: Security,
}

/**
 * The pane a settings page is drawn in: the reference's main-pane, a rounded
 * surface on the app ground with a band across the top that names the screen
 * (templates/settings/index.html.twig: `.pane-header` + the scrolling body).
 *
 * It is a pane of its own rather than a bare column for one reason a picture
 * shows: the reference's Settings is a surface, and a page of cards floating on
 * the app's ground does not read as one. Every page of the tree gets it, live or
 * coming soon, because the header is about where you are, not about what the
 * page has got yet.
 */
export function Settings() {
  const { pathname } = useLocation()
  const route = resolveSettingsPath(pathname)

  if (route.kind === 'unknown') {
    return <Navigate to={sectionPath(DEFAULT_SECTION)} replace />
  }

  const { section } = route
  const Live = LIVE[section.slug]

  // A page marked live with no screen behind it would be the one blank page this
  // change exists to prevent, so it says so in the console at development time
  // and falls back to the page's own placeholder instead of drawing nothing.
  if (route.kind === 'live' && Live === undefined) {
    console.warn(`settings: "${section.slug}" is marked live but has no screen`)
  }

  return (
    <div className="settings-main">
      <div className="settings-pane-header">
        <Icons.Settings size={16} />
        <h1 className="settings-pane-title">Settings</h1>
      </div>
      <div className="settings-scroll">
        <div className="settings-screen">
          <SettingsNav current={section.slug} />
          <div className="settings-page-body">
            {route.kind === 'live' && Live !== undefined ? <Live /> : <ComingSoon section={section} />}
          </div>
        </div>
      </div>
    </div>
  )
}
