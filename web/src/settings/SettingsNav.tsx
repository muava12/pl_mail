// The settings tree (#123): the reference's areas, pages and card index.
//
// ── What it copies ─────────────────────────────────────────────────────────
// `templates/settings/_nav.html.twig` and `assets/controllers/settings/
// nav_controller.js`, row for row: a filter above the tree, areas that fold open
// around the page you are on, the pages under them, and every card of those pages
// as a hidden row the filter can find (#569). Folding is a native <details>, so
// the tree is a tree with no script and thirty rows do not push the page off a
// phone; below the breakpoint the whole thing is a panel behind one button that
// names where you are, because a phone has room for one column.
//
// ── Why the card rows are here and not fetched ────────────────────────────
// The filter answers with the card, not with the page it lives on: somebody
// looking for "time zone" gets the Time zone row, not a page called Language &
// region they would have had to guess. Sixty-five rows are cheaper than a request
// per keystroke, and they are the same rows the reference renders.
//
// ── Why an entry carries no "coming soon" tag ──────────────────────────────
// The reference has no such tag and it would sit on twenty-three of thirty
// entries, which reads as a broken app rather than an unfinished one. The page
// says it once, plainly, where the person is: heading, marker, one sentence, one
// link (ComingSoon.tsx). What an entry must never do is lead nowhere, and it
// cannot: every slug here has a page behind it.
//
// ── What the reference leaves out, and this does too ──────────────────────
// Assistant appears once the installation has an endpoint to configure — the
// question `ai_settings_available()` asks on the reference's own tree — and
// Account health appears while something needs attention, or while it is the page
// being shown. Both keep their route either way, like the reference's.
//
// The vacation responder is a page the Go server has and the reference's tree
// does not, so it has no row here: a tree that lists it stops being a copy of a
// tree. Its address still answers (#89), and the parity report carries it as a
// difference rather than as a row this list forgot.

import { NavLink } from 'react-router-dom'
import { useEffect, useState } from 'react'
import { Icons } from '../ui/icons'
import { SettingsIcons } from './icons'
import {
  SETTINGS_AREAS,
  cardsOf,
  sectionBySlug,
  sectionPath,
  sectionsOf,
  type SettingsArea,
  type SettingsCard,
  type SettingsSection,
} from './sections'

/** Case, accents and ß folded away: `assets/settings_search.js`, same rule. */
export function normalise(text: string): string {
  return String(text)
    .normalize('NFD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/ß/g, 'ss')
}

/**
 * The label with the matching letters marked, and the text itself when it does
 * not match. Built from text nodes, so a label with a "<" in it is text.
 */
function Highlighted({ text, query }: { text: string; query: string }) {
  const at = query === '' ? -1 : normalise(text).indexOf(query)
  if (at === -1 || at + query.length > text.length) return <>{text}</>
  return (
    <>
      {text.slice(0, at)}
      <mark>{text.slice(at, at + query.length)}</mark>
      {text.slice(at + query.length)}
    </>
  )
}

/** Whether the tree shows a page, given the page it is standing on. */
function isListed(section: SettingsSection, current: string, aiConfigured: boolean): boolean {
  if (section.extra === true) return false
  if (section.slug === current) return true
  if (section.slug === 'ai') return aiConfigured
  if (section.slug === 'health') return false
  return true
}

export function SettingsNav({ current }: { current: string }) {
  const [query, setQuery] = useState('')
  const [panelOpen, setPanelOpen] = useState(false)
  const [folded, setFolded] = useState<Record<string, boolean>>({})
  const [aiConfigured, setAiConfigured] = useState(false)

  // The reference asks the server whether an administrator switched an AI feature
  // on. The port asks its own AI settings for the same fact: an endpoint to
  // configure. A server without AI settings at all answers 503, and then there is
  // nothing on that page, so it stays out of the tree.
  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const response = await fetch('/api/settings/ai')
        if (!response.ok) return
        const body = (await response.json()) as { config?: { baseUrl?: string } }
        if (!cancelled && (body.config?.baseUrl ?? '') !== '') setAiConfigured(true)
      } catch {
        // A tree that cannot ask keeps its rows: a missing fetch must not hide a
        // page whose address still answers.
        if (!cancelled) setAiConfigured(false)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  const needle = normalise(query.trim())
  const filtering = needle !== ''
  const currentSection = sectionBySlug(current)
  const currentArea: SettingsArea =
    SETTINGS_AREAS.find((area) => area.key === currentSection?.area) ?? (SETTINGS_AREAS[0] as SettingsArea)

  /** The rows of one area, as the filter leaves them. */
  function rowsOf(area: SettingsArea): { page: SettingsSection; cards: readonly SettingsCard[]; pageHit: boolean }[] {
    return sectionsOf(area.key)
      .filter((section) => isListed(section, current, aiConfigured))
      .map((page) => {
        const cards = cardsOf(page.slug)
        const pageHit = !filtering || normalise(page.label).includes(needle)
        // Not filtering: every card row is drawn, hidden, exactly as the reference
        // draws them, so the filter has an index to read on the first keystroke.
        const shown = filtering ? cards.filter((card) => normalise(card.heading).includes(needle)) : cards
        return { page, pageHit, cards: shown }
      })
      .filter((row) => row.pageHit || row.cards.length > 0)
  }

  const areas = SETTINGS_AREAS.map((area) => ({ area, rows: rowsOf(area) })).filter(
    (entry) => entry.rows.length > 0,
  )
  const anything = areas.length > 0

  function open(area: SettingsArea, holdsCurrent: boolean): boolean {
    if (filtering) return true
    return folded[area.key] ?? holdsCurrent
  }

  const ToggleIcon = SettingsIcons[currentArea.icon]

  return (
    <div className="settings-nav">
      {/* Below the breakpoint the tree is a panel behind this button, which names
          where you are. The reference does the same; its old navigation was a
          strip of twenty-nine wrapping pills there. */}
      <button
        type="button"
        className="settings-nav-toggle"
        aria-expanded={panelOpen}
        aria-controls="settings-tree"
        onClick={() => setPanelOpen((was) => !was)}
      >
        <ToggleIcon size={14} />
        <span className="settings-nav-toggle-name">
          {currentArea.label} › <strong>{currentSection?.label ?? ''}</strong>
        </span>
        <Icons.ChevronDown size={12} />
      </button>

      <div id="settings-tree" className={panelOpen ? 'settings-nav-panel is-open' : 'settings-nav-panel'}>
        <div className="settings-nav-search">
          <Icons.Search size={12} className="settings-nav-search-icon" />
          <label className="sr-only" htmlFor="settings-filter">
            Search settings
          </label>
          <input
            id="settings-filter"
            type="search"
            autoComplete="off"
            spellCheck={false}
            placeholder="Search settings"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
            onKeyDown={(event) => {
              if (event.key === 'Escape' && query !== '') {
                event.preventDefault()
                setQuery('')
              }
            }}
          />
          <kbd>Ctrl K</kbd>
        </div>

        <nav className="settings-tree" aria-label="Settings">
          <ul className="settings-areas">
            {areas.map(({ area, rows }) => {
              const holdsCurrent = rows.some((row) => row.page.slug === current)
              const Icon = SettingsIcons[area.icon]
              return (
                <li key={area.key} className="settings-area">
                  <details
                    open={open(area, holdsCurrent)}
                    onToggle={(event) => {
                      if (filtering) return
                      const isOpen = event.currentTarget.open
                      if (isOpen === (folded[area.key] ?? holdsCurrent)) return
                      setFolded((was) => ({ ...was, [area.key]: isOpen }))
                    }}
                  >
                    <summary className="settings-area-heading">
                      <Icons.ChevronRight size={10} className="settings-area-chevron" />
                      <Icon size={14} />
                      <span>{area.label}</span>
                    </summary>
                    <ul className="settings-pages">
                      {rows.map(({ page, cards }) => (
                        <li key={page.slug} className="settings-page-row">
                          <NavLink
                            to={sectionPath(page.slug)}
                            className={({ isActive }) =>
                              isActive ? 'settings-page current' : 'settings-page'
                            }
                            aria-current={page.slug === current ? 'page' : undefined}
                          >
                            <span className="settings-page-label">
                              <Highlighted text={page.label} query={needle} />
                            </span>
                          </NavLink>
                          <ul>
                            {cards.map((card) => (
                              <li key={card.anchor} hidden={!filtering}>
                                <a className="settings-card-row" href={`${sectionPath(page.slug)}#${card.anchor}`}>
                                  <Highlighted text={card.heading} query={needle} />
                                </a>
                              </li>
                            ))}
                          </ul>
                        </li>
                      ))}
                    </ul>
                  </details>
                </li>
              )
            })}
          </ul>
        </nav>

        <p className="settings-nav-empty" hidden={!filtering || anything}>
          Nothing found. Search looks through page names and card headings.
        </p>
      </div>
    </div>
  )
}
