// Browser check for the search box: typing a query in the real app draws rows
// with the matched words marked, and nothing else changes under the reader.
//
//   node web/e2e/search.mjs
//
// Env:
//   GO_BASE        default http://127.0.0.1:18099   (the Go server)
//   SEARCH_QUERY   default "quarterly"              (a word the seeded rows hold)
//   LOGIN_EMAIL    default t08-owner@plmail.test     (the playground owner)
//   LOGIN_PASSWORD default t08-playground-only       (that owner's password)
//
// It needs a running Go server with one account and messages whose subject or
// body holds SEARCH_QUERY; the search route reads the frozen tables, so without
// rows the assertions below fail on an empty state, not on a bug.
//
// A screenshot lands in docs/port/shots/ (git-ignored) and its path is printed.
import { mkdir } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'

const here = dirname(fileURLToPath(import.meta.url))
const shots = join(here, '..', '..', 'docs', 'port', 'shots')

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:18099'
const QUERY = process.env.SEARCH_QUERY ?? 'quarterly'
const EMAIL = process.env.LOGIN_EMAIL ?? 't08-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 't08-playground-only'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 800 } })
const page = await context.newPage()
page.on('pageerror', (error) => console.log('  [pageerror]', String(error).slice(0, 160)))

await page.goto(GO + '/', { waitUntil: 'networkidle' })

// The app draws for a signed-in person only (AuthGate), so sign in first. The
// form is absent when the browser already holds a session.
if (await page.locator('form.auth-form input[name="email"]').count() > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
  await page.waitForSelector('input[aria-label="Search mail"]', { timeout: 15000 })
  console.log(`signed in as ${EMAIL}`)
}

const box = page.locator('input[aria-label="Search mail"]')
await box.fill(QUERY)

// The rows, once the answer is in. A mark on screen is the whole point: the
// server sends \x02…\x03 and React draws a <mark>.
await page.waitForSelector('.search-rows mark', { timeout: 10000 })

const drawn = await page.evaluate(() => {
  const marks = Array.from(document.querySelectorAll('.search-rows mark'))
  const rows = Array.from(document.querySelectorAll('.search-rows .mail-row'))
  return {
    marks: marks.map((mark) => mark.textContent ?? ''),
    rows: rows.length,
    text: document.body.innerText,
    active: document.activeElement?.getAttribute('aria-label') ?? document.activeElement?.tagName ?? '',
  }
})

check('rows drawn for the query', drawn.rows > 0, `${drawn.rows} rows`)
check('matched words drawn as marks', drawn.marks.length > 0, JSON.stringify(drawn.marks.slice(0, 4)))
check(
  'every mark holds the query word',
  drawn.marks.length > 0 && drawn.marks.every((text) => text.toLowerCase().includes(QUERY.toLowerCase())),
  JSON.stringify(drawn.marks.slice(0, 4)),
)
check('no sentinel byte reaches the page', !/[\u0002\u0003]/.test(drawn.text))
check('focus stays in the search box', drawn.active === 'Search mail', `activeElement=${drawn.active}`)

await mkdir(shots, { recursive: true })
const shot = join(shots, 't08-search.png')
await page.screenshot({ path: shot })
console.log('screenshot:', shot)

// Escape clears the query and puts the list back.
await box.press('Escape')
await page.waitForTimeout(150)
const afterEscape = await page.evaluate(() => ({
  value: document.querySelector('input[aria-label="Search mail"]')?.value ?? null,
  results: document.querySelectorAll('.search-rows').length,
  rows: document.querySelectorAll('.list-rows .mail-row').length,
}))
check('Escape clears the query', afterEscape.value === '', `value=${JSON.stringify(afterEscape.value)}`)
check('Escape puts the list back', afterEscape.results === 0 && afterEscape.rows > 0, `${afterEscape.rows} inbox rows`)

// A query with no hit shows the empty state, not a blank list or a stuck spinner.
await box.fill('zzz-no-such-word')
await page.waitForSelector('.search-empty', { timeout: 10000 })
const empty = await page.evaluate(() => ({
  text: document.querySelector('.search-empty')?.textContent ?? '',
  results: document.querySelectorAll('.search-rows').length,
}))
check('empty result shows the empty state', /No messages match/.test(empty.text), JSON.stringify(empty.text))
check('empty result draws no rows', empty.results === 0)

await browser.close()

if (problems.length > 0) {
  console.log('\nFAILED:', problems.join(', '))
  process.exit(1)
}
console.log('\nPASSED')
