// Browser proof for the sidebar's ACCOUNTS section (#246).
//
//   node web/e2e/sidebar-accounts.mjs
//
// Usually started by server/scripts/sidebar-accounts-proof.sh, which owns the
// database, the server and the two accounts. Point it elsewhere with GO_BASE and a
// person who owns both accounts the script names.
//
// The reference is templates/_partials/_account_list.html.twig: every account is a
// row in the sidebar's own pill, the name opens that account with the account in
// the URL, the active row is the account the address names, and a chevron opens
// that account's folders — which load when the chevron is pressed, not before.
//
// What it asserts:
//   1. every account of the person is a row, in the sidebar's own pill;
//   2. the row the address names is the highlighted one, and only that one;
//   3. the name goes to that account, so the URL carries it and the highlight
//      follows it after a reload.
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   LOGIN_EMAIL    default sidebar-owner@plmail.test
//   LOGIN_PASSWORD default sidebar-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'sidebar-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'sidebar-password-1'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })
const page = await context.newPage()
page.on('pageerror', (error) => console.log('  [pageerror]', String(error).slice(0, 200)))

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('form.auth-form input[name="email"], input[aria-label="Search mail"]', { timeout: 20000 })

if ((await page.locator('form.auth-form input[name="email"]').count()) > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
await page.waitForSelector('input[aria-label="Search mail"]', { timeout: 20000 })

// 1. One row per account, in the section the reference draws.
const section = page.locator('section[aria-label="Accounts"]')
check('the sidebar draws the Accounts section', (await section.count()) === 1)
await section.locator('.account-row').first().waitFor({ timeout: 20000 })

const rows = section.locator('.account-row')
const count = await rows.count()
check('both accounts of the person are rows', count === 2, `${count} rows`)

const names = await section.locator('.account-name').allInnerTexts()
check('each row reads its account name', names.join('|') === 'Sidebar Owner|Sidebar Work', names.join('|'))

// The pill: a rounded box on the row, not on the link inside it, so the highlight
// covers the chevron too (the partial says why).
const radius = await rows.first().evaluate((element) => getComputedStyle(element).borderRadius)
check('the row wears the sidebar pill', radius !== '0px', radius)

// 2. The active row is the account the address names. Nothing named: the primary
// account, which is the account the server answers with.
const activeNames = async () =>
  (await section.locator('.account-row.active .account-name').allInnerTexts()).join('|')
check('with no account named, the primary one is highlighted', (await activeNames()) === 'Sidebar Owner', await activeNames())

// 3. The name goes to that account, and the URL carries it.
const second = section.locator('.account-row', { hasText: 'Sidebar Work' }).first()
const href = await second.locator('a.account-open').getAttribute('href')
check('the second account\'s name carries the account in the URL', (href ?? '').includes('account=2'), href ?? '')

await second.locator('a.account-open').click()
await page.waitForFunction(() => new URLSearchParams(location.search).get('account') === '2', null, { timeout: 10000 })
check('clicking the name opens that account', new URL(page.url()).search.includes('account=2'), page.url())
await section.locator('.account-row.active', { hasText: 'Sidebar Work' }).first().waitFor({ timeout: 10000 })
check('the row it opened is the highlighted one', (await activeNames()) === 'Sidebar Work', await activeNames())

// A reload reads the highlight from the address again, not from a remembered
// place: the server answers the account the URL names on every view route.
const asked = []
page.on('request', (request) => {
  if (request.url().includes('/api/mail/list')) asked.push(request.url())
})
await page.reload({ waitUntil: 'domcontentloaded' })
await section.locator('.account-row.active').first().waitFor({ timeout: 20000 })
check('the highlight survives a reload with the account in the URL', (await activeNames()) === 'Sidebar Work', await activeNames())

await page.waitForTimeout(500)
check(
  'the list beside it reads the same account',
  asked.length > 0 && asked.every((url) => url.includes('account=2')),
  asked.join(' '),
)

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exit(1)
}
console.log('\nall sidebar account assertions passed')
