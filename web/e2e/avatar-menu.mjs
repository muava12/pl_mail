// Browser proof for the avatar's menu (#145).
//
//   node web/e2e/avatar-menu.mjs
//
// The avatar was a link straight to /settings, so the reference's user menu —
// Profile, Settings, Admin, Run setup again, Sign out, and the phone block under
// them — could not be reached at all. This walks the menu on the page itself.
//
// What it asserts:
//   1. the avatar is a button, not a link, and it names the account;
//   2. a click opens the menu, and the rows are the reference's, in its order;
//   3. Enter opens it from the keyboard, the arrow keys walk the rows, and a row
//      that has a screen lands on it (`/settings/profile`, then `/settings`);
//   4. Escape closes it and puts focus back on the avatar, and a click outside
//      closes it too;
//   5. at 390px the menu is inside the viewport, every row still reads, and the
//      phone block the reference hides above `sm` is drawn.
//
// Env:
//   GO_BASE         default http://127.0.0.1:8099
//   LOGIN_EMAIL     default menu-owner@plmail.test
//   LOGIN_PASSWORD  default menu-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'menu-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'menu-password-1'

/** The reference's rows above `sm`, in order (templates/_partials/_topbar.html.twig). */
const BAR_ROWS = ['Profile', 'Settings', 'Admin', 'Run setup again', 'Sign out']
/** The rows the reference renders only on a phone, and the version line under them. */
const PHONE_ROWS = ['Sync now', "What's new", 'Send feedback', 'plMail for Android']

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

const menu = page.locator('.user-menu')
const avatar = page.locator('button.avatar')
const rows = page.locator('.user-menu-row')

const rowLabels = async () =>
  (await rows.allInnerTexts()).map((text) => text.replace(/\s+/g, ' ').trim())

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('form.auth-form input[name="email"], button.avatar', { timeout: 20000 })
if ((await page.locator('form.auth-form input[name="email"]').count()) > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
await page.waitForSelector('button.avatar', { timeout: 20000 })

// 1. The avatar is a button now, and it names the account.
check('the avatar is a button, not a link', (await avatar.count()) === 1, `${await page.locator('a.avatar').count()} links`)
const label = (await avatar.getAttribute('aria-label')) ?? ''
check('the avatar names the account', label.includes(EMAIL), label)
check('the menu starts closed', (await menu.count()) === 0)

// 2. A click opens it, and the rows are the reference's.
await avatar.click()
await menu.waitFor({ state: 'visible', timeout: 5000 })
const labels = await rowLabels()
check('the menu opens', await menu.isVisible())
check('the menu names itself', (await menu.getAttribute('aria-label')) === 'User menu')
check(
  'the rows are the reference\'s, in its order',
  JSON.stringify(labels.slice(0, BAR_ROWS.length)) === JSON.stringify(BAR_ROWS),
  labels.join(' | '),
)
check('the signed-in address is above the rows', (await page.locator('.user-menu-head').innerText()).includes(EMAIL))
// `sm:hidden` in the reference: at desk width the bar already carries Sync now
// and the help menu, so the block under the bar's rows is not drawn.
check('the phone block is hidden at 1280px', !(await page.locator('.user-menu-phone').isVisible()))

// 3a. A row with a screen lands on it.
await rows.filter({ hasText: 'Profile' }).first().click()
await page.waitForURL('**/settings/profile', { timeout: 20000 })
check('Profile lands on /settings/profile', page.url().endsWith('/settings/profile'), page.url())

// 3b. Settings still lands on /settings, the address the avatar used to open.
await avatar.click()
await menu.waitFor({ state: 'visible', timeout: 5000 })
await rows.filter({ hasText: 'Settings' }).first().click()
await page.waitForURL('**/settings', { timeout: 20000 })
check('Settings lands on /settings', page.url().endsWith('/settings'), page.url())

// 3c. The keyboard opens it, and the arrows walk the rows.
await avatar.focus()
check('the avatar takes focus', await avatar.evaluate((node) => node === document.activeElement))
await page.keyboard.press('Enter')
await menu.waitFor({ state: 'visible', timeout: 5000 })
check('Enter opens the menu', await menu.isVisible())
/** Waits for the row a key should land on. Radix moves focus in its own tick. */
const focusedRow = (label) =>
  page
    .waitForFunction(
      (expected) => document.activeElement?.textContent?.trim() === expected,
      label,
      { timeout: 2000 },
    )
    .then(() => label)
    .catch(() => page.evaluate(() => document.activeElement?.textContent?.trim() ?? ''))

const firstFocused = await focusedRow(BAR_ROWS[0])
check('the first row is focused on open', firstFocused === BAR_ROWS[0], firstFocused)
await page.keyboard.press('ArrowDown')
const secondFocused = await focusedRow(BAR_ROWS[1])
check('ArrowDown moves to the second row', secondFocused === BAR_ROWS[1], secondFocused)
await page.keyboard.press('ArrowUp')
const backFocused = await focusedRow(BAR_ROWS[0])
check('ArrowUp moves back', backFocused === BAR_ROWS[0], backFocused)

// 4. Escape closes it and hands focus back to the avatar.
await page.keyboard.press('Escape')
await menu.waitFor({ state: 'detached', timeout: 5000 })
check('Escape closes the menu', (await menu.count()) === 0)
check(
  'focus returns to the avatar',
  await avatar.evaluate((node) => node === document.activeElement),
  await page.evaluate(() => document.activeElement?.className ?? ''),
)

// A click outside closes it too.
await avatar.click()
await menu.waitFor({ state: 'visible', timeout: 5000 })
await page.locator('.brand').click()
await menu.waitFor({ state: 'detached', timeout: 5000 })
check('a click outside closes the menu', (await menu.count()) === 0)

// 5. A phone's width: inside the viewport, every row readable, the phone block drawn.
await page.setViewportSize({ width: 390, height: 844 })
await avatar.click()
await menu.waitFor({ state: 'visible', timeout: 5000 })
const box = await menu.boundingBox()
check('the menu is inside a 390px viewport', box !== null && box.x >= 0 && box.x + box.width <= 390, JSON.stringify(box))
const phoneLabels = await rowLabels()
check(
  'the phone block is drawn at 390px',
  JSON.stringify(phoneLabels.slice(BAR_ROWS.length)) === JSON.stringify(PHONE_ROWS),
  phoneLabels.join(' | '),
)
check('the phone block is visible at 390px', await page.locator('.user-menu-phone').isVisible())
check('the version line is under the phone rows', (await page.locator('.user-menu-version').innerText()).startsWith('plMail'))
const clipped = await page.evaluate(() =>
  [...document.querySelectorAll('.user-menu-row')].filter((row) => row.scrollWidth > row.clientWidth + 1).length,
)
check('no row is clipped at 390px', clipped === 0, `${clipped} clipped`)
await page.keyboard.press('Escape')
await menu.waitFor({ state: 'detached', timeout: 5000 })

// Nothing threw on any of it.
check('the page painted without a throw', thrown.length === 0, thrown[0]?.slice(0, 160))

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exitCode = 1
} else {
  console.log('\nthe avatar opens the reference\'s menu, by mouse and by keyboard')
}
