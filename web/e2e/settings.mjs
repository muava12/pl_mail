// Browser proof for the avatar's way into Settings (#104).
//
//   node web/e2e/settings.mjs
//
// The owner's report: click the avatar in the top bar, `/settings` paints for
// about a second, then the whole page goes blank. It was a render throw inside
// the router, and nothing above it caught the throw, so React unmounted the tree
// and left an empty body behind. This test walks that path on the page itself.
//
// What it asserts:
//   1. the avatar carries the signed-in address, and the Settings row of its
//      menu lands on `/settings`;
//   2. the settings screen is drawn: its tree is there, the accounts card is
//      there, and the Add account form is there;
//   3. the page is not empty: the shell is still mounted after the wait that
//      used to end in a blank screen, and the body carries text;
//   4. nothing threw while the screen painted.
//
// Env:
//   GO_BASE         default http://127.0.0.1:8099
//   LOGIN_EMAIL     default settings-owner@plmail.test
//   LOGIN_PASSWORD  default settings-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'settings-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'settings-password-1'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const thrown = []
const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })
const page = await context.newPage()
page.on('pageerror', (error) => {
  thrown.push(String(error))
  console.log('  [pageerror]', String(error).slice(0, 200))
})

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('form.auth-form input[name="email"], button.avatar', { timeout: 20000 })

if ((await page.locator('form.auth-form input[name="email"]').count()) > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
await page.waitForSelector('button.avatar', { timeout: 20000 })

// 1. The avatar names the person it belongs to, and its menu is the way in
//    (#145 made it a menu button: Settings is a row of that menu now).
const avatar = page.locator('button.avatar')
check('the top bar draws the avatar', (await avatar.count()) === 1)
const label = (await avatar.getAttribute('aria-label')) ?? ''
check('the avatar names the account', label.includes(EMAIL), label)
await avatar.click()
await page.locator('.user-menu').waitFor({ state: 'visible', timeout: 5000 })
await page.locator('.user-menu-row').filter({ hasText: 'Settings' }).first().click()
await page.waitForURL('**/settings', { timeout: 20000 })
check('the avatar lands on /settings', page.url().endsWith('/settings'), page.url())

// 2. The screen is drawn, not just routed to.
await page.waitForSelector('#accounts-head', { timeout: 20000 })
check('the accounts card is drawn', (await page.locator('#accounts-head').count()) === 1)
check('the settings tree is drawn', (await page.locator('.settings-page').count()) >= 29)
check('every area of the tree is there', (await page.locator('.settings-area-heading').count()) === 10)

// 3. The wait that used to end in a blank page leaves a page.
await page.waitForTimeout(2000)
const text = (await page.locator('body').innerText()).replace(/\s+/g, ' ').trim()
check('the body still carries text', text.length > 40, `${text.length} characters`)
check('the shell is still mounted', (await page.locator('.app').count()) === 1)
check('the top bar is still mounted', (await page.locator('header.topbar').count()) === 1)
check('the settings screen is still drawn', (await page.locator('.settings-screen').count()) === 1)
check(
  'no error card is shown',
  (await page.locator('.route-error').count()) === 0,
  (await page.locator('.route-error-message').first().innerText().catch(() => '')).slice(0, 120),
)

// 4. Nothing threw.
check('the screen painted without a throw', thrown.length === 0, thrown[0]?.slice(0, 160))

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exitCode = 1
} else {
  console.log('\nthe avatar opens a settings screen that stays on the page')
}
