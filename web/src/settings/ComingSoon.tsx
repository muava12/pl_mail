// A settings page whose feature the server does not have yet (#123).
//
// ── Why a page and not a disabled entry ────────────────────────────────────
// The failure this replaces is a menu entry that leads nowhere, and the failure
// it must not become is a fake form that fails on submit. So the page says three
// things and nothing else: what it is (the section's own name, the same words
// the navigation entry uses), what it will do (one line), and where the work is
// tracked (a link). No input, no save button, nothing that can fail.
//
// The marker is the visible difference from a broken screen: a dash of the
// accent colour, the words "Coming soon", and a page that is otherwise complete.
// Its spelling lives in sections.ts beside the status it belongs to.

import { COMING_SOON, ticketUrl, type SettingsSection } from './sections'

export function ComingSoon({ section }: { section: SettingsSection }) {
  const summary = section.summary ?? ''
  const ticket = section.ticket

  return (
    // data-coming-soon carries the slug: the browser test in web/e2e and the node
    // test both look for it, so a page that stops being a placeholder is noticed.
    <section className="pane settings-pane coming-soon" data-coming-soon={section.slug}>
      <div className="pane-head">
        {/* An h2, not an h1: the pane's band is the page's one h1, and the
            reference's cards are all h2 under it. */}
        <h2 className="pane-title">{section.label}</h2>
        <span className="coming-soon-badge">{COMING_SOON}</span>
      </div>

      {summary === '' ? null : <p className="pane-note">{summary}</p>}

      {ticket === undefined ? null : (
        <p className="pane-note coming-soon-tracker">
          Follow the work in{' '}
          <a className="coming-soon-link" href={ticketUrl(ticket)} rel="noreferrer noopener" target="_blank">
            ticket #{ticket}
          </a>
          .
        </p>
      )}
    </section>
  )
}
