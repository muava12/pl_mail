// The settings tree against the PHP app it copies (#123).
//
//   node --test web/src/settings/sections.test.mjs
//
// The point of #123 is that the list is not invented. So this test reads the
// reference — SettingsNavigation::TABLE and PAGE_REQUIREMENT, and the labels in
// translations/messages.en.yaml — and fails when sections.ts drops a page, adds
// one, reorders one, renames one, loses an icon, or marks a page live without a
// screen, or coming-soon without the sentence and the ticket that make the
// placeholder look deliberate instead of broken.
//
// The second half tests the router: every entry of the tree has an address, the
// address answers with the right kind of page, and an address the tree does not
// have is named `unknown` rather than drawn blank.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  COMING_SOON,
  DEFAULT_SECTION,
  SETTINGS_CARDS,
  cardsOf,
  OUTSIDE_TREE,
  PORT_TRACKER,
  SETTINGS_AREAS,
  SETTINGS_SECTIONS,
  resolveSettingsPath,
  sectionPath,
  sectionsOf,
  ticketUrl,
} from './sections.ts'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

const php = read('../../../src/Service/Settings/SettingsNavigation.php')
const catalogue = read('../../../translations/messages.en.yaml')

/** The slugs the PHP controller accepts, in the order that constant lists them. */
function phpPageRequirement() {
  const match = php.match(/PAGE_REQUIREMENT = ([\s\S]*?);/)
  assert.ok(match, 'PAGE_REQUIREMENT not found in SettingsNavigation.php')
  // The constant is a set of quoted strings joined with `|`; split each one.
  // Each segment starts or ends with the `|` that joins it to the next one, so a
  // split leaves empty strings behind.
  return [...match[1].matchAll(/'([^']*)'/g)]
    .flatMap((m) => m[1].split('|'))
    .map((slug) => slug.trim())
    .filter((slug) => slug !== '')
}

/**
 * Every card of TABLE, page by page: the anchor, and the heading key's text from
 * the catalogue. The index the tree's filter reads (#569).
 */
function phpCards() {
  const table = php.match(/private const array TABLE = \[([\s\S]*?)\n    \];/)
  assert.ok(table, 'TABLE not found in SettingsNavigation.php')

  const pages = new Map()
  let slug = null

  for (const line of table[1].split('\n')) {
    const page = line.match(/^ {12}'([a-z-]+)' => \[$/)
    if (page) {
      slug = page[1]
      pages.set(slug, [])
      continue
    }
    const card = line.match(/^ {16}\['([a-z0-9-]+)', '([^']+)', (?:null|'[^']+')\],?$/)
    if (card && slug !== null) {
      pages.get(slug).push({ anchor: card[1], headingKey: card[2] })
    }
  }

  // The Libravatar card is drawn only on an installation that serves Libravatar,
  // and the index leaves it out for the same reason the page does.
  for (const [key, cards] of pages) {
    pages.set(
      key,
      cards.filter((card) => card.anchor !== 'card-libravatar'),
    )
  }

  return pages
}

/** The area rows of TABLE: key, icon class, and the slugs under each, in order. */
function phpTable() {
  const table = php.match(/private const array TABLE = \[([\s\S]*?)\n    \];/)
  assert.ok(table, 'TABLE not found in SettingsNavigation.php')

  const areas = []
  let current = null

  for (const line of table[1].split('\n')) {
    const area = line.match(/^ {8}'([a-z_]+)' => \['(fa-[^']+)', \[$/)
    if (area) {
      current = { key: area[1], iconClass: area[2], slugs: [] }
      areas.push(current)
      continue
    }
    // A page row: twelve spaces, the slug, then `=> [`.
    const page = line.match(/^ {12}'([a-z-]+)' => \[$/)
    if (page && current) {
      current.slugs.push(page[1])
    }
  }

  return areas
}

/** `settings.nav.*` and `settings.nav.area.*` from the English catalogue. */
function phpLabels() {
  const start = catalogue.indexOf('\nsettings:\n')
  assert.ok(start > 0, 'settings block not found in messages.en.yaml')
  const block = catalogue.slice(start)
  const nav = block.match(/\n {4}nav:\n([\s\S]*?)\n {4}search:\n/)
  assert.ok(nav, 'settings.nav block not found in messages.en.yaml')

  const labels = new Map()
  const areas = new Map()

  for (const line of nav[1].split('\n')) {
    const area = line.match(/^ {12}([a-z_]+): ["']?(.*?)["']?$/)
    if (area) {
      areas.set(area[1], area[2])
      continue
    }
    const page = line.match(/^ {8}([a-z_]+): ["']?(.*?)["']?$/)
    if (page) {
      labels.set(page[1], page[2])
    }
  }

  return { labels, areas }
}

/**
 * The text of any `settings.*` key, from the catalogue's block. The card headings
 * live under the same `settings:` umbrella as the tree's own labels, so one
 * reader serves both.
 */
function catalogueText(key) {
  // From the top of the file: a card's heading key may sit under settings (most
  // do) or under its own top-level block (encryption.status.heading, for one).
  const lines = catalogue.split('\n')
  let depth = 0
  let from = 0

  for (const part of key.split('.')) {
    const indent = '    '.repeat(depth)
    let found = null
    for (let i = from; i < lines.length; i++) {
      const line = lines[i]
      if (line.trim() === '' || line.trim().startsWith('#')) continue
      const indentOf = line.length - line.trimStart().length
      if (indentOf < indent.length) break
      const match = line.match(new RegExp('^' + indent + '([A-Za-z0-9_]+):\\s*(.*)$'))
      if (match === null || match[1] !== part) continue
      found = { value: match[2].trim(), line: i }
      break
    }
    if (found === null) return null
    if (found.value === '') {
      depth += 1
      from = found.line + 1
      continue
    }
    const value = found.value
    if (value.startsWith('"') && value.endsWith('"')) return JSON.parse(value)
    if (value.startsWith("'") && value.endsWith("'")) return value.slice(1, -1).replaceAll("''", "'")
    return value
  }

  return null
}

const phpSlugs = phpPageRequirement()
const phpAreas = phpTable()
const { labels, areas } = phpLabels()

/** The pages of the tree proper: the reference's, without the Go-only extra. */
const treeSections = SETTINGS_SECTIONS.filter((section) => section.extra !== true)

test('the tree holds every page the reference accepts, once each, in its order', () => {
  assert.deepEqual(
    treeSections.map((section) => section.slug),
    phpSlugs,
    'sections.ts and SettingsNavigation::PAGE_REQUIREMENT disagree',
  )
  assert.equal(new Set(SETTINGS_SECTIONS.map((s) => s.slug)).size, SETTINGS_SECTIONS.length, 'a slug is listed twice')
  assert.equal(phpSlugs.length, 29, 'the reference has 29 pages; a change there must be read, not assumed')
})

test('areas, their order and their icons are the reference table', () => {
  assert.deepEqual(
    SETTINGS_AREAS.map((area) => ({ key: area.key, iconClass: area.iconClass })),
    phpAreas.map((area) => ({ key: area.key, iconClass: area.iconClass })),
  )
})

test('each area holds exactly the pages the table puts under it', () => {
  for (const area of phpAreas) {
    assert.deepEqual(
      sectionsOf(area.key)
        .filter((section) => section.extra !== true)
        .map((section) => section.slug),
      area.slugs,
      `area "${area.key}" and the reference table disagree`,
    )
  }
})

test('every page and every area is named the way the catalogue names it', () => {
  for (const section of treeSections) {
    const key = section.slug.replaceAll('-', '_')
    assert.equal(labels.get(key), section.label, `label of "${section.slug}" is not settings.nav.${key}`)
  }

  for (const area of SETTINGS_AREAS) {
    assert.equal(areas.get(area.key), area.label, `label of area "${area.key}" is not settings.nav.area.${area.key}`)
  }
})

test('a page marked live has no placeholder copy, and one marked coming soon has both', () => {
  for (const section of SETTINGS_SECTIONS) {
    if (section.status === 'live') {
      assert.equal(section.summary, undefined, `live page "${section.slug}" carries a coming-soon summary`)
      assert.equal(section.ticket, undefined, `live page "${section.slug}" carries a coming-soon ticket`)
      continue
    }

    // The three things that make a placeholder look deliberate: a sentence that
    // says what the page will do, one period in it, and a real issue number.
    assert.ok(section.summary, `coming-soon page "${section.slug}" says nothing about the feature`)
    assert.ok(section.summary.length <= 90, `summary of "${section.slug}" is a paragraph, not a line`)
    assert.ok(section.summary.endsWith('.'), `summary of "${section.slug}" is not a sentence`)
    assert.equal(section.summary.split('.').length, 2, `summary of "${section.slug}" is more than one sentence`)
    assert.ok(Number.isInteger(section.ticket) && section.ticket > 0, `coming-soon page "${section.slug}" has no ticket`)
  }
})

test('every tracker link is an issue of this repository', () => {
  for (const section of SETTINGS_SECTIONS.filter((s) => s.ticket !== undefined)) {
    assert.equal(ticketUrl(section.ticket), `https://github.com/muava12/pl_mail/issues/${section.ticket}`)
  }

  assert.ok(PORT_TRACKER > 0)
})

test('the marker a placeholder shows is the one the pages use', () => {
  assert.equal(COMING_SOON, 'Coming soon')
})

test('every page of the tree has an address, and the address answers with its own kind', () => {
  for (const section of SETTINGS_SECTIONS) {
    const path = sectionPath(section.slug)
    assert.equal(path, `/settings/${section.slug}`)

    const route = resolveSettingsPath(path)
    assert.equal(route.kind, section.status, `${path} does not answer as ${section.status}`)
    assert.equal(route.section?.slug, section.slug)

    // A trailing slash is the same page, in both spellings.
    assert.equal(resolveSettingsPath(`${path}/`).kind, section.status)
  }
})

test('/settings opens the page the reference opens', () => {
  // SettingsNavigation::DEFAULT_PAGE, and the first page of the table: a landing
  // page is part of a tree people learn, so the port opens where the reference
  // opens rather than on the first page whose feature happens to be built.
  const phpDefault = php.match(/DEFAULT_PAGE = '([a-z-]+)'/)
  assert.ok(phpDefault, 'DEFAULT_PAGE not found in SettingsNavigation.php')
  assert.equal(DEFAULT_SECTION, phpDefault[1])

  const route = resolveSettingsPath('/settings')
  assert.equal(route.kind, SETTINGS_SECTIONS.find((s) => s.slug === DEFAULT_SECTION)?.status)
  assert.equal(route.section?.slug, DEFAULT_SECTION)
})

test('an address the tree does not have is unknown, never a blank page', () => {
  for (const path of ['/settings/nowhere', '/settings/profile/extra', '/mail']) {
    assert.equal(resolveSettingsPath(path).kind, 'unknown', path)
  }
})

test('the card index is the reference table: same anchors, same headings, same order', () => {
  const reference = phpCards()

  for (const [slug, cards] of reference) {
    const mine = cardsOf(slug)
    assert.deepEqual(
      mine.map((card) => card.anchor),
      cards.map((card) => card.anchor),
      `the card index of "${slug}" is not SettingsNavigation::TABLE's`,
    )
    assert.deepEqual(
      mine.map((card) => card.heading),
      cards.map((card) => catalogueText(card.headingKey)),
      `a card heading of "${slug}" is not the catalogue's settings.*.heading`,
    )
  }

  // And nothing is indexed that the table does not have: a card row for a card
  // the reference does not list would be a filter result that leads nowhere.
  const extra = Object.keys(SETTINGS_CARDS).filter((slug) => !reference.has(slug) && cardsOf(slug).length > 0)
  assert.deepEqual(extra, [], 'a page carries cards the reference table does not')
})

test('only the reference entries that wait on a condition are conditional', () => {
  // Assistant and Account health are the two rows the reference's template leaves
  // out until something is true (an AI switch, an attention count). A third one
  // appearing here would be a row the tree hides without the reference hiding it.
  assert.deepEqual(
    SETTINGS_SECTIONS.filter((section) => section.conditional === true)
      .map((section) => section.slug)
      .sort(),
    ['ai', 'health'],
  )
})

test('the operator screen stays outside the tree, where the reference keeps it', () => {
  assert.equal(OUTSIDE_TREE.path, '/admin')
  assert.equal(
    SETTINGS_SECTIONS.some((section) => section.slug === 'admin'),
    false,
    'admin is a route of its own in both apps, not a settings page',
  )
})
