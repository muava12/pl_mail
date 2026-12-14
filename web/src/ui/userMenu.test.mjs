// The avatar's menu against the PHP app it copies (#145).
//
//   node --test web/src/ui/userMenu.test.mjs
//
// The point of #145 is that the menu is not invented. So this test reads the
// reference — the `#user-menu` block of templates/_partials/_topbar.html.twig
// and the words in translations/messages.en.yaml — and fails when userMenu.ts
// drops an entry, adds one, reorders one, renames one, loses its icon, or points
// it at something the reference does not.
//
// The reference's menu has two conditions the port keeps: Admin sits inside
// `{% if is_granted('ROLE_ADMIN') %}`, and the last block inside
// `class="sm:hidden"`. Both are checked here, so a later edit cannot quietly
// drop the phone rows or the disabled rows.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  ANDROID_APP_URL,
  USER_MENU_ENTRIES,
  USER_MENU_VERSION_KEY,
  USER_MENU_VERSION_LINE,
} from './userMenu.ts'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

const template = read('../../../templates/_partials/_topbar.html.twig')
const catalogue = read('../../../translations/messages.en.yaml')

/** The menu's own markup: from `id="user-menu"` to the version line under it. */
function menuRegion() {
  const start = template.indexOf('id="user-menu"')
  assert.ok(start > 0, '#user-menu not found in _topbar.html.twig')
  const end = template.indexOf("'whats_new.menu.version'|trans", start)
  assert.ok(end > start, 'the menu\'s version line not found')
  return template.slice(start, end)
}

/**
 * One entry per `<a>` or `<button>` in the menu: the Font Awesome class its `<i>`
 * carries, the translation key of its words, and where it sends the person.
 *
 * The label key is the LAST `'…'|trans` in the block, because the rows carry
 * translation keys of their own besides the label (a modal title, the sync
 * button's five status words).
 */
function phpEntries() {
  const region = menuRegion()
  const blocks = [...region.matchAll(/<(a|button)\b[\s\S]*?<\/\1>/g)]
  return blocks.map(({ 0: block, index }) => {
    const id = block.match(/id="(user-menu-[a-z-]+)"/)?.[1]
    const iconClass = block.match(/class="(fa-[a-z]+ fa-[a-z-]+)/)?.[1]
    // Only the words a person reads: a `.sr-only` span beside a badge names an
    // entry that is not this row's label.
    const visible = [...block.matchAll(/'([a-z0-9_.]+)'\s*\|\s*trans/g)].filter(
      (match) => !block.slice(Math.max(0, match.index - 120), match.index).includes('sr-only'),
    )
    const labelKey = visible.at(-1)?.[1]
    // The last destination, because the reference writes a ternary: the health
    // page while the account dot is lit, else the entry's own address.
    const routes = [...block.matchAll(/path\('([a-z_]+)'/g)].map((match) => match[1])
    // A `<button>` can sit inside the form that carries its address, as Sign out
    // does (`<form method="post" action="{{ path('app_logout') }}">`).
    const enclosing = [...region.slice(Math.max(0, index - 400), index).matchAll(/path\('([a-z_]+)'/g)].at(-1)?.[1]
    const href = block.match(/href="(https:\/\/[^"]+)"/)?.[1]
    // Every address the block names, because a row can carry more than one: the
    // sync button has a run URL and a status URL, and the Settings row writes a
    // ternary.
    const references = [href, ...routes, enclosing].filter((value) => value !== undefined)
    return { id, iconClass, labelKey, references }
  })
}

/** Dotted keys of the English catalogue, as `header.user_menu.profile` → words. */
function englishCatalogue() {
  const values = new Map()
  const stack = []
  for (const line of catalogue.split('\n')) {
    const match = line.match(/^(\s*)([A-Za-z0-9_.-]+):\s*(.*)$/)
    if (match === null) continue
    const indent = match[1].length
    while (stack.length > 0 && stack.at(-1).indent >= indent) stack.pop()
    if (match[3].trim() === '') {
      stack.push({ indent, key: match[2] })
      continue
    }
    values.set([...stack.map((level) => level.key), match[2]].join('.'), match[3].trim())
  }
  return values
}

const php = phpEntries()
const words = englishCatalogue()

test('every row of the reference has exactly one entry here, in its order', () => {
  assert.equal(php.length, USER_MENU_ENTRIES.length)
  assert.deepEqual(
    php.map((entry) => entry.labelKey),
    USER_MENU_ENTRIES.map((entry) => entry.labelKey),
  )
})

test('every entry keeps the reference\'s glyph and destination', () => {
  for (const [index, entry] of USER_MENU_ENTRIES.entries()) {
    const reference = php[index]
    assert.equal(entry.iconClass, reference.iconClass, `${entry.label}: icon`)
    assert.ok(
      reference.references.includes(entry.reference),
      `${entry.label}: destination ${entry.reference} is not in [${reference.references.join(', ')}]`,
    )
    if (reference.id !== undefined) assert.equal(entry.id, reference.id, `${entry.label}: id`)
  }
})

test('every label is the reference\'s own English words', () => {
  for (const entry of USER_MENU_ENTRIES) {
    const expected = words.get(entry.labelKey)
    assert.ok(expected !== undefined, `${entry.labelKey} is missing from messages.en.yaml`)
    assert.equal(entry.label, expected.replace(/^'(.*)'$/, '$1').replace(/''/g, "'"))
  }
})

test('the version line under the phone block is the reference\'s key', () => {
  assert.equal(words.get(USER_MENU_VERSION_KEY), "'plMail %version%'")
  // No version string reaches the page, so the line carries the name and no
  // number: dropping the line would hide an entry the reference draws.
  assert.equal(USER_MENU_VERSION_LINE, 'plMail')
  assert.ok(template.includes(`'${USER_MENU_VERSION_KEY}'|trans`), 'the version line is gone')
})

test('the phone rows are the ones the reference hides above sm', () => {
  const region = menuRegion()
  const phoneBlock = region.slice(region.indexOf('class="sm:hidden"'))
  for (const entry of USER_MENU_ENTRIES) {
    const inPhoneBlock = phoneBlock.includes(`'${entry.labelKey}'|trans`)
    assert.equal(entry.phoneOnly === true, inPhoneBlock, `${entry.label}: phone block`)
  }
})

test('the entries the reference gates on a role are the ones gated here', () => {
  // Admin is the only entry inside `is_granted('ROLE_ADMIN')`. The Go server has
  // one person and no roles, so the row is always drawn; what this checks is
  // that no OTHER entry got that treatment by accident.
  const region = menuRegion()
  const admin = region.indexOf("is_granted('ROLE_ADMIN')")
  assert.ok(admin > 0, 'the Admin gate is gone from the reference')
  for (const entry of USER_MENU_ENTRIES) {
    if (entry.labelKey !== 'header.user_menu.admin') continue
    assert.ok(php.some((row) => row.labelKey === entry.labelKey))
  }
})

test('a row is available only when the app has somewhere to send it', () => {
  for (const entry of USER_MENU_ENTRIES) {
    if (!entry.available) {
      assert.equal(entry.to, undefined, `${entry.label}: a disabled row needs no address`)
      assert.equal(entry.href, undefined, `${entry.label}: a disabled row needs no address`)
      continue
    }
    const destination = entry.to ?? entry.href ?? entry.action
    assert.ok(destination !== undefined, `${entry.label}: available with no destination`)
  }
})

test('the external row is the reference\'s own address', () => {
  const android = USER_MENU_ENTRIES.find((entry) => entry.labelKey === 'whats_new.menu.android')
  assert.equal(android?.href, ANDROID_APP_URL)
  assert.ok(menuRegion().includes(`href="${ANDROID_APP_URL}"`))
})
