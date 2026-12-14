// The shape of Settings: the areas of the tree, the pages in each, and which of
// them exist yet (#123).
//
// ── Where this list comes from ──────────────────────────────────────────────
// It is not invented and not grown screen by screen. It is the PHP app's tree,
// copied whole: `src/Service/Settings/SettingsNavigation.php` holds it in TABLE,
// its labels are `settings.nav.*` in `translations/messages.en.yaml`, and its
// icons are the Font Awesome classes beside each area in the same table. The
// route behind every page there is `/settings/{page}`
// (`SettingsController::page()`), and the order inside an area is the table's
// order. `sections.test.mjs` reads that PHP file and fails when this one drops a
// page, adds one, or lists them in another order — the reference is the source of
// truth, and a list that drifts from it is the bug #123 exists to prevent.
//
// ── Live or coming soon ─────────────────────────────────────────────────────
// A page whose feature the Go server has is `live`, and the screen it already
// had is drawn unchanged. Everything else is `coming-soon`: a real page with the
// section's name, one line on what it will do and a link to its tracker ticket,
// so a deliberate placeholder cannot be mistaken for a broken screen and a menu
// entry never leads nowhere. Both halves of that wording live here, next to the
// status they belong to, because a page that says "coming soon" and does nothing
// else is the failure this guards against.

/** One area of the tree: `fa-solid fa-user` for Account, and so on down. */
export type AreaIcon =
  | 'account'
  | 'general'
  | 'mail-accounts'
  | 'inbox'
  | 'search'
  | 'reading-writing'
  | 'calendar'
  | 'assistant'
  | 'integrations'
  | 'admin'

export type SettingsArea = {
  /** SettingsNavigation::TABLE key, e.g. 'mail_accounts'. */
  key: string
  /** `settings.nav.area.<key>`, already translated. */
  label: string
  icon: AreaIcon
  /**
   * The Font Awesome class the reference's table gives this area. Recorded here
   * although nothing loads a webfont: `sections.test.mjs` compares it with the
   * PHP table, and the class is what says which glyph `icons.tsx` stands in for.
   */
  iconClass: string
}

export type SettingsSection = {
  /** `settings.nav.<slug with _>` from the reference, and the address's last segment. */
  slug: string
  /** The area this page sits in, by SettingsArea.key. */
  area: string
  label: string
  status: 'live' | 'coming-soon'
  /** One line on what the page will do. Only a coming-soon section carries one. */
  summary?: string
  /** The tracker issue number. Only a coming-soon section carries one. */
  ticket?: number
  /**
   * True for a page the Go server has and the reference's tree does not. It is
   * listed here so a built feature keeps its screen, and kept out of the parity
   * count so the copy of the tree stays a copy.
   */
  extra?: boolean
  /**
   * True for a page the reference draws in the tree only under a condition, or
   * while it is the page being shown: Assistant (an administrator has switched
   * an AI feature on) and Account health (something needs attention).
   * `SettingsNav` decides with `holds` and the page's own slug.
   */
  conditional?: boolean
}

/**
 * One row of the reference's card index: the anchor a search result links to,
 * and the card's heading, which is the row's text in the tree (#569).
 */
export type SettingsCard = {
  /** `card-theme`: the card's id on the page, and the fragment of its link. */
  anchor: string
  /** `settings.appearance.theme.heading`, already translated. */
  heading: string
}

/** The reference's tree order: Account first, Integrations last. */
export const SETTINGS_AREAS: readonly SettingsArea[] = [
  { key: 'account', label: 'Account', icon: 'account', iconClass: 'fa-solid fa-user' },
  { key: 'general', label: 'General', icon: 'general', iconClass: 'fa-solid fa-sliders' },
  { key: 'mail_accounts', label: 'Mail accounts', icon: 'mail-accounts', iconClass: 'fa-solid fa-at' },
  { key: 'inbox', label: 'Inbox', icon: 'inbox', iconClass: 'fa-solid fa-inbox' },
  { key: 'search', label: 'Search', icon: 'search', iconClass: 'fa-solid fa-magnifying-glass' },
  { key: 'reading_writing', label: 'Reading & writing', icon: 'reading-writing', iconClass: 'fa-solid fa-pen' },
  { key: 'calendar_contacts', label: 'Calendar & contacts', icon: 'calendar', iconClass: 'fa-regular fa-calendar' },
  { key: 'assistant', label: 'Assistant & automation', icon: 'assistant', iconClass: 'fa-solid fa-wand-magic-sparkles' },
  { key: 'integrations', label: 'Integrations', icon: 'integrations', iconClass: 'fa-solid fa-plug' },
]

/**
 * The umbrella the Go port tracks itself under (#108), used by every page that
 * has no ticket of its own yet. A section links the map rather than a number
 * nobody wrote: a dead issue link would be the same lie as a dead menu entry.
 */
export const PORT_TRACKER = 108

/** Where a tracker ticket lives. The one place a URL is built. */
export function ticketUrl(issue: number): string {
  return `https://github.com/muava12/pl_mail/issues/${issue}`
}

/**
 * Every page of the tree, in the reference's order.
 *
 * Live pages: the screen the Go server already had, unchanged. Coming-soon
 * pages: the summary says what the feature does, in the words the reference's
 * own page uses, and the ticket says where the work is tracked.
 */
export const SETTINGS_SECTIONS: readonly SettingsSection[] = [
  // Account — the reference's order: Profile, Security, App passwords, Encryption.
  // Profile is the name, the picture and the handwritten signature (#159): the two
  // cards the reference always draws, and its Libravatar card only where an
  // installation serves Libravatar, which this server does not.
  { slug: 'profile', area: 'account', label: 'Profile', status: 'live' },
  // The second step at sign-in (#121). The placeholder said "Change your password
  // and switch on a second step"; the password half has no route here yet, so the
  // screen that took its place is the enrolment and nothing else (Security.tsx).
  { slug: 'security', area: 'account', label: 'Security', status: 'live' },
  { slug: 'app-passwords', area: 'account', label: 'App passwords', status: 'live' },
  // The write path's surface (#137): the keyring a person stands up and opens,
  // the keys it holds, and the recipients' keys and policies the send path
  // settles against. The screen's other four cards are its hardening, and the
  // screen says so on each.
  { slug: 'encryption', area: 'account', label: 'Encryption', status: 'live' },

  // General.
  {
    slug: 'region',
    area: 'general',
    label: 'Language & region',
    status: 'coming-soon',
    summary: 'Language, time zone, and whether the clock reads 12 or 24 hours.',
    ticket: PORT_TRACKER,
  },
  { slug: 'appearance', area: 'general', label: 'Appearance', status: 'live' },
  {
    slug: 'layout',
    area: 'general',
    label: 'Layout & controls',
    status: 'coming-soon',
    summary: 'The sidebar, the swipe actions, and the keyboard shortcuts.',
    ticket: PORT_TRACKER,
  },
  {
    slug: 'notifications',
    area: 'general',
    label: 'Notifications',
    status: 'coming-soon',
    summary: 'Which mail calls for a notification, and on which device it shows.',
    ticket: 120,
  },
  {
    slug: 'whats-new',
    area: 'general',
    label: "What's new",
    status: 'coming-soon',
    summary: 'What changed in this version, and how to stop the marker.',
    ticket: PORT_TRACKER,
  },

  // Mail accounts.
  { slug: 'accounts', area: 'mail_accounts', label: 'Accounts', status: 'live' },
  {
    slug: 'aliases',
    area: 'mail_accounts',
    label: 'Aliases',
    status: 'coming-soon',
    summary: 'Another address that lands here, and the one you send from.',
    ticket: 122,
  },
  {
    slug: 'health',
    area: 'mail_accounts',
    label: 'Account health',
    status: 'coming-soon',
    summary: 'The accounts and connections that need a look, and what went wrong.',
    ticket: PORT_TRACKER,
    conditional: true,
  },

  // Inbox.
  {
    slug: 'inboxes',
    area: 'inbox',
    label: 'Account groups',
    status: 'coming-soon',
    summary: 'Several mailboxes read as one inbox.',
    ticket: 122,
  },
  {
    slug: 'message-list',
    area: 'inbox',
    label: 'Message list',
    status: 'coming-soon',
    summary: 'How a row reads: preview, threading, markers, pinning.',
    ticket: PORT_TRACKER,
  },
  {
    slug: 'categories',
    area: 'inbox',
    label: 'Categories & sorting',
    status: 'coming-soon',
    summary: 'Where new mail is sorted to, and the tabs across the top of the inbox.',
    ticket: PORT_TRACKER,
  },
  {
    slug: 'labels',
    area: 'inbox',
    label: 'Labels',
    status: 'coming-soon',
    summary: 'Create the labels and folders, and choose which ones the sidebar draws.',
    ticket: PORT_TRACKER,
  },
  { slug: 'filters', area: 'inbox', label: 'Filters', status: 'live' },
  {
    slug: 'disposal',
    area: 'inbox',
    label: 'Disposal',
    status: 'coming-soon',
    summary: 'When mail is emptied out of the trash and out of spam.',
    ticket: PORT_TRACKER,
  },

  // Search.
  {
    slug: 'mail-search',
    area: 'search',
    label: 'Search',
    status: 'coming-soon',
    summary: 'Where search looks, and whether it also finds what you meant.',
    ticket: PORT_TRACKER,
  },

  // Reading & writing. The reference's four pages, then the responder the Go
  // server has and the reference does not (see VACATION below).
  {
    slug: 'reading',
    area: 'reading_writing',
    label: 'Reading',
    status: 'coming-soon',
    summary: 'Remote images, sender pictures, and when a message counts as read.',
    ticket: PORT_TRACKER,
  },
  {
    slug: 'compose',
    area: 'reading_writing',
    label: 'Compose',
    status: 'coming-soon',
    summary: 'Reply behaviour, read receipts, and what a new message starts with.',
    ticket: PORT_TRACKER,
  },
  { slug: 'signature', area: 'reading_writing', label: 'Signatures', status: 'live' },
  {
    slug: 'templates',
    area: 'reading_writing',
    label: 'Templates',
    status: 'coming-soon',
    summary: 'Saved replies, reused from the composer.',
    ticket: PORT_TRACKER,
  },
  // The one page here that the reference does not have: `grep -rn vacation
  // templates src/Controller` finds no settings page for it, and the Go server
  // built the responder (#89). It stays reachable rather than disappearing
  // behind a list that copies the reference exactly.
  { slug: 'vacation', area: 'reading_writing', label: 'Vacation responder', status: 'live', extra: true },

  // Calendar & contacts.
  {
    slug: 'calendars',
    area: 'calendar_contacts',
    label: 'Calendars',
    status: 'coming-soon',
    summary: 'The calendars that show here, and where each one syncs from.',
    ticket: 112,
  },
  {
    slug: 'sharing',
    area: 'calendar_contacts',
    label: 'Sharing',
    status: 'coming-soon',
    summary: 'Share a calendar, and choose who may change what in it.',
    ticket: 112,
  },
  {
    slug: 'contacts',
    area: 'calendar_contacts',
    label: 'Contacts',
    status: 'coming-soon',
    summary: 'Address books imported here, and searched as you type an address.',
    ticket: 36,
  },

  // Assistant & automation. Assistant is the AI feature of #38: the endpoint, its
  // token and the two switches, plus the summary and search-by-meaning routes the
  // same card calls. Conditional, like the reference's entry: it appears once the
  // installation has an endpoint to point at, which is what the reference asks
  // when it decides the same row.
  { slug: 'ai', area: 'assistant', label: 'Assistant', status: 'live', conditional: true },
  {
    slug: 'insights',
    area: 'assistant',
    label: 'Insights',
    status: 'coming-soon',
    summary: 'Parcels, invoices and flights picked out of the mailbox.',
    ticket: PORT_TRACKER,
  },

  // Integrations.
  { slug: 'integrations', area: 'integrations', label: 'Integrations', status: 'live' },
]

/**
 * The operator screen. It is not a settings page in either app — the reference
 * serves it at /admin, and the Go server keeps it there (#123's brief names it
 * beside the tree rather than in it).
 */
export const OUTSIDE_TREE = { label: 'Admin', path: '/admin', icon: 'admin' as AreaIcon }

/** The card index of one page, in the reference's order. */
export function cardsOf(slug: string): readonly SettingsCard[] {
  return SETTINGS_CARDS[slug] ?? []
}

/** The sections of one area, in tree order. */
export function sectionsOf(areaKey: string): SettingsSection[] {
  return SETTINGS_SECTIONS.filter((section) => section.area === areaKey)
}

/** The section behind a slug, or undefined for one the tree does not have. */
export function sectionBySlug(slug: string): SettingsSection | undefined {
  return SETTINGS_SECTIONS.find((section) => section.slug === slug)
}

/**
 * The reference's card index: every card on every page, under the page's own
 * heading, in the table's order (#569).
 *
 * The tree draws these as rows hidden under their page, which is how the filter
 * above it can find "time zone" and answer with the card rather than with a page
 * called Language & region. They are read off SettingsNavigation::TABLE; the
 * headings are the catalogue's `settings.*.heading` strings, and
 * `sections.test.mjs` compares both with the reference so this copy cannot
 * drift. One card of the reference is absent here and only from the index too:
 * the Libravatar card is drawn only on an installation that serves Libravatar.
 */
export const SETTINGS_CARDS: Readonly<Record<string, readonly SettingsCard[]>> = {
  profile: [
    { anchor: 'card-profile', heading: 'Your profile' },
    { anchor: 'card-handwriting', heading: 'Handwritten signature' },
  ],
  security: [
    { anchor: 'card-password', heading: 'Password' },
    { anchor: 'card-two-factor', heading: 'Two-factor authentication' },
  ],
  'app-passwords': [
    { anchor: 'card-app-passwords', heading: 'App passwords' },
    { anchor: 'card-app-setup', heading: 'Connecting an app' },
  ],
  encryption: [
    { anchor: 'card-encryption-status', heading: 'End-to-end encryption' },
    { anchor: 'card-encryption-keys', heading: 'Keys' },
    { anchor: 'card-smime', heading: 'S/MIME certificates' },
    { anchor: 'card-contact-keys', heading: 'Contacts\' keys' },
    { anchor: 'card-decrypted-mail', heading: 'Decrypted mail on this server' },
    { anchor: 'card-encrypted-sending', heading: 'Sending' },
    { anchor: 'card-wkd', heading: 'Web Key Directory' },
  ],
  region: [
    { anchor: 'card-language', heading: 'Language' },
    { anchor: 'card-timezone', heading: 'Time zone' },
    { anchor: 'card-clock', heading: 'Clock' },
  ],
  appearance: [
    { anchor: 'card-theme', heading: 'Theme' },
    { anchor: 'card-accent', heading: 'Accent colour' },
    { anchor: 'card-background', heading: 'Background' },
    { anchor: 'card-glass', heading: 'Glass' },
    { anchor: 'card-density', heading: 'Density' },
    { anchor: 'card-typography', heading: 'Typography' },
    { anchor: 'card-motion', heading: 'Motion' },
    { anchor: 'card-logo', heading: 'Logo' },
  ],
  layout: [
    { anchor: 'card-sidebar', heading: 'Sidebar' },
    { anchor: 'card-swipe-actions', heading: 'Swipe actions' },
    { anchor: 'card-shortcuts', heading: 'Keyboard shortcuts' },
  ],
  notifications: [
    { anchor: 'card-notifications', heading: 'Notifications' },
    { anchor: 'card-notification-rules', heading: 'Which mail notifies' },
    { anchor: 'card-tab-icon', heading: 'Browser tab icon' },
  ],
  'whats-new': [
    { anchor: 'card-whats-new', heading: 'What\'s new' },
  ],
  accounts: [
    { anchor: 'card-accounts', heading: 'Mail accounts' },
  ],
  aliases: [
    { anchor: 'card-aliases', heading: 'Email addresses' },
  ],
  health: [
    { anchor: 'card-health', heading: 'Account health' },
  ],
  inboxes: [
    { anchor: 'card-unified-inboxes', heading: 'Account groups' },
  ],
  'message-list': [
    { anchor: 'card-list-preview', heading: 'Preview' },
    { anchor: 'card-conversation-view', heading: 'Conversation view' },
    { anchor: 'card-list-layout', heading: 'Layout' },
    { anchor: 'card-list-content', heading: 'Content' },
    { anchor: 'card-list-markers', heading: 'Markers' },
    { anchor: 'card-pinning', heading: 'Pinned conversations' },
  ],
  categories: [
    { anchor: 'card-sorting', heading: 'Sorting' },
    { anchor: 'card-inbox-tabs', heading: 'Tabs' },
    { anchor: 'card-tab-counts', heading: 'Tab counts' },
  ],
  labels: [
    { anchor: 'card-label-view', heading: 'Labels in the sidebar' },
    { anchor: 'card-labels', heading: 'Labels' },
  ],
  filters: [
    { anchor: 'card-filters', heading: 'Filters' },
  ],
  disposal: [
    { anchor: 'card-disposal', heading: 'Disposal' },
  ],
  'mail-search': [
    { anchor: 'card-search-scope', heading: 'Search' },
    { anchor: 'card-search-meaning', heading: 'Search by meaning' },
  ],
  reading: [
    { anchor: 'card-images', heading: 'Images' },
    { anchor: 'card-sender-pictures', heading: 'Sender pictures' },
    { anchor: 'card-mark-read', heading: 'Marking as read' },
  ],
  compose: [
    { anchor: 'card-compose-behaviour', heading: 'Composing' },
    { anchor: 'card-read-receipts', heading: 'Compose defaults' },
  ],
  signature: [
    { anchor: 'card-signature', heading: 'Signatures' },
  ],
  templates: [
    { anchor: 'card-templates', heading: 'Templates' },
  ],
  calendars: [
    { anchor: 'card-calendars', heading: 'Calendars' },
  ],
  sharing: [
    { anchor: 'card-sharing', heading: 'Sharing' },
  ],
  contacts: [
    { anchor: 'card-contacts', heading: 'Contacts' },
  ],
  ai: [
    { anchor: 'card-ai-features', heading: 'Assistant features' },
    { anchor: 'card-ai-notes', heading: 'About you' },
    { anchor: 'card-ai-context', heading: 'How much the assistant reads' },
  ],
  insights: [
    { anchor: 'card-insights', heading: 'Insights' },
  ],
  integrations: [
    { anchor: 'card-integrations', heading: 'Integrations' },
  ],
}

/** Where the marker of a deliberate placeholder reads. One spelling, one place. */
export const COMING_SOON = 'Coming soon'

/**
 * The address of a settings page, and what is at it.
 *
 * ── Why a function and not one <Route> per page ────────────────────────────
 * The reference has one route for the whole tree: `/settings/{page}`, with the
 * allowed slugs in a requirement, and `/settings` redirecting to the first page
 * (SettingsController::index and ::page). Twenty-nine route elements would be
 * twenty-nine places to forget, and the test that matters — every entry of the
 * navigation answers with something real — would then test the router table
 * rather than the tree. One resolution function, fed by the same list the
 * navigation draws, cannot disagree with it, and it is a pure function of the
 * pathname so the test needs no browser.
 */

/**
 * Where /settings opens: the reference's own first page (`SettingsNavigation::
 * DEFAULT_PAGE`). It was `accounts` while `profile` had no screen, so a first
 * visit landed on the first page that existed rather than on a placeholder. A
 * landing page is part of the tree a person learns, so the port opens where the
 * reference opens, and the page says for itself what it has not got yet.
 */
export const DEFAULT_SECTION = 'profile'

/** The address of one page. The one place the shape of the URL is written. */
export function sectionPath(slug: string): string {
  return `/settings/${slug}`
}

export type SettingsRoute =
  /** A page that exists, and whether its feature does. */
  | { kind: 'live' | 'coming-soon'; section: SettingsSection }
  /** An address the tree does not have. The caller sends the person to the default. */
  | { kind: 'unknown'; path: string }

/**
 * What a settings address holds.
 *
 * `/settings` and `/settings/` are the same address here as they are on the
 * server; a trailing slash on a page address is tolerated for the same reason,
 * a link copied out of an address bar is not a bug.
 */
export function resolveSettingsPath(pathname: string): SettingsRoute {
  const trimmed = pathname.length > 1 ? pathname.replace(/\/+$/, '') : pathname

  if (trimmed === '' || trimmed === '/settings') {
    const section = sectionBySlug(DEFAULT_SECTION)
    if (section === undefined) {
      throw new Error(`settings default section "${DEFAULT_SECTION}" is missing from the tree`)
    }
    return { kind: section.status, section }
  }

  if (!trimmed.startsWith('/settings/')) {
    return { kind: 'unknown', path: pathname }
  }

  const section = sectionBySlug(trimmed.slice('/settings/'.length))

  if (section === undefined) {
    return { kind: 'unknown', path: pathname }
  }

  return { kind: section.status, section }
}
