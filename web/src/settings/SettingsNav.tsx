// The settings tree (#123): every area, every page, in the reference's order.
//
// ── What it copies ─────────────────────────────────────────────────────────
// `templates/settings/_nav.html.twig`: areas that fold open with their Font
// Awesome class, pages under them in the table's order, each page a link to
// `/settings/{page}` and marked `aria-current` when it is the one open. Area
// icons and no page icons, because that is what the reference tree marks. Folding
// is a native <details>, open around the page you are on, so the tree is a tree
// with no script and thirty-one rows do not push the page off a phone.
//
// ── Why an entry carries no "coming soon" tag ──────────────────────────────
// The reference has no such tag and it would sit on twenty-three of thirty
// entries, which reads as a broken app rather than an unfinished one. The page
// says it once, plainly, where the person is: heading, marker, one sentence, one
// link (ComingSoon.tsx). What an entry must never do is lead nowhere, and it
// cannot: every slug here has a page behind it.

import { NavLink } from 'react-router-dom'
import { SettingsIcons } from './icons'
import { OUTSIDE_TREE, SETTINGS_AREAS, sectionPath, sectionsOf } from './sections'

export function SettingsNav({ current }: { current: string }) {
  const OutsideIcon = SettingsIcons[OUTSIDE_TREE.icon]

  return (
    <nav className="settings-tree" aria-label="Settings">
      {SETTINGS_AREAS.map((area) => {
        const Icon = SettingsIcons[area.icon]
        const pages = sectionsOf(area.key)
        const holdsCurrent = pages.some((section) => section.slug === current)

        return (
          <details className="settings-area" key={area.key} open={holdsCurrent}>
            <summary className="settings-area-heading">
              <Icon size={14} />
              <span>{area.label}</span>
            </summary>
            <ul className="settings-pages">
              {pages.map((section) => (
                <li key={section.slug}>
                  <NavLink
                    to={sectionPath(section.slug)}
                    // The open page is the one the address names, not the closest
                    // prefix: /settings/accounts must not light up a neighbour.
                    className={({ isActive }) => (isActive ? 'settings-page current' : 'settings-page')}
                    aria-current={section.slug === current ? 'page' : undefined}
                  >
                    {section.label}
                  </NavLink>
                </li>
              ))}
            </ul>
          </details>
        )
      })}

      {/* The operator screen has no area and no place in the tree, in either app.
          One row beneath it, so the only way in is not a URL somebody remembers. */}
      <div className="settings-area settings-area-outside">
        <p className="settings-area-heading">
          <OutsideIcon size={14} />
          <span>Operations</span>
        </p>
        <ul className="settings-pages">
          <li>
            <NavLink
              to={OUTSIDE_TREE.path}
              className={({ isActive }) => (isActive ? 'settings-page current' : 'settings-page')}
            >
              {OUTSIDE_TREE.label}
            </NavLink>
          </li>
        </ul>
      </div>
    </nav>
  )
}
