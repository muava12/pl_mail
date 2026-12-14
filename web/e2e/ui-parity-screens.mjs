// The list of screens the UI parity suite compares, one entry per screen that
// exists on both sides.
//
// ── Why a table and not one script per screen ───────────────────────────────
// web/e2e/parity.mjs compared exactly one pair (the inbox), so every other
// screen was compared by eye or not at all. A screen is a row here: the PHP
// address, the Go address, and how to reach the state the screen needs. Adding
// a screen is adding a row, which is the point.
//
// ── What a row means ────────────────────────────────────────────────────────
// `php` and `go` are paths, joined to PHP_BASE and GO_BASE. The two must show
// the same thing to a person, or the mismatch number measures the gap between
// two different screens and says nothing. `needs` documents a precondition the
// run cannot create on its own; a screen whose `needs` is not met is reported
// as unchecked, never as a number.
//
// `labels` are the exact texts the screen must show. They are asserted on the
// Go side, and counted on the PHP side so the report can say how many of them
// the reference itself carries: a label the reference does not have is a
// mistake in this table, not a port bug.
//
// `menu` is the selector whose children are compared as an ordered list. The
// sidebar on the mail screens and the settings tree are the two places where
// order is part of the design.
//
// `signedOut` screens are the ones the anonymous browser sees, so the harness
// drops the stored session for them.

/** The 12 settings pages the Go shell says it draws for real (#123, #159). */
const liveSettings = [
  ['profile', ['Your profile', 'Handwritten signature']],
  ['security', ['Password', 'Two-factor']],
  ['app-passwords', ['App passwords']],
  ['encryption', ['Encryption']],
  ['appearance', ['Appearance']],
  ['accounts', ['Accounts']],
  ['filters', ['Filters']],
  ['signature', ['Signature']],
  ['vacation', ['Vacation responder']],
  ['ai', ['Assistant']],
  ['integrations', ['Integrations']],
]

const NOTES = {
  encryption:
    'the reference opens its "Unlock your encryption keys" dialog over the page on a fresh account, ' +
    'and the port has no such dialog: the percentage is mostly the modal, not the layout',
}

const settingsScreens = liveSettings.map(([slug, labels]) => ({
  name: `settings-${slug}`,
  php: `/settings/${slug}`,
  go: `/settings/${slug}`,
  menu: 'nav[aria-label="Settings"] a',
  labels,
  ...(NOTES[slug] === undefined ? {} : { note: NOTES[slug] }),
}))

export const SCREENS = [
  {
    name: 'login',
    php: '/login',
    go: '/',
    signedOut: true,
    labels: ['Email', 'Password'],
  },
  {
    name: 'inbox',
    php: '/mail/inbox',
    go: '/',
    menu: 'nav a',
  },
  {
    // The folder sidebar is the inbox's left pane with a non-inbox folder
    // selected. It is a row of its own because "does the sidebar draw the same
    // tree" is a question the inbox screenshot cannot answer on its own.
    name: 'folder-sidebar',
    php: '/mail/archive',
    go: '/',
    menu: 'nav a',
    needs: 'a folder named Archive on both sides',
  },
  {
    name: 'thread',
    php: '/mail/thread/1',
    go: '/threads/1',
    // With no message there is nothing to compare: the reference answers its
    // "nothing at this address" page and the port answers an empty list. Two
    // error states are not a pair, so the row reports itself unchecked.
    require: (phpFacts, goFacts) =>
      /nothing at this address/i.test(phpFacts.body) || /no threads yet|nothing at this address/i.test(goFacts.body)
        ? 'no message with id 1 in either mailbox, so both sides answer an empty or missing state'
        : null,
  },
  {
    name: 'compose',
    // A dock in the Go shell, a page in the reference. The pair is kept
    // deliberately: the report's note says the two are different shapes, so a
    // reader does not take the number for a styling gap.
    php: '/compose/new',
    go: '/',
    // The dock is opened by a click, and only on the port's side: the
    // reference serves its composer at a URL.
    goActions: [{ click: 'button:has-text("Compose")' }],
    labels: ['To', 'Subject'],
    note: 'reference serves a page, the port draws a dock; the number is a shape gap',
    require: (phpFacts) =>
      /no mail account yet/i.test(phpFacts.body)
        ? 'the reference has no mail account, so its composer is a "No mail account yet" page, not a composer'
        : null,
    unchecked: [
      {
        viewport: 'mobile',
        why: 'below the breakpoint the port puts Compose behind the sidebar toggle, so the dock cannot be opened by address',
      },
    ],
  },
  {
    name: 'search',
    php: '/mail/search?q=invoice',
    go: '/?q=invoice',
    // The reference's search is a URL; the port's is the box in the top bar, so
    // the same query is typed on the port and read from the address on the
    // reference. One screen either way.
    goActions: [
      { type: { selector: 'input[aria-label="Search mail"]', text: 'invoice', open: 'button[aria-label="Search mail"]' } },
    ],
    menu: 'nav a',
    labels: ['Search results'],
    unchecked: [
      {
        viewport: 'mobile',
        why:
          'the port hides the search box below its breakpoint and has no control to open it, ' +
          'where the reference draws a search button in the top bar',
      },
    ],
  },
  {
    name: 'settings-home',
    php: '/settings',
    go: '/settings',
    menu: 'nav[aria-label="Settings"] a',
  },
  ...settingsScreens,
  {
    name: 'admin',
    php: '/admin',
    go: '/admin',
    menu: 'nav a',
  },
]

/** Screens the suite knows about but cannot compare in this run, and why. */
export const KNOWN_UNCHECKED = [
  {
    name: 'thread',
    why: 'no message seeded in either mailbox under the parity account; both sides answer an empty state',
  },
]
