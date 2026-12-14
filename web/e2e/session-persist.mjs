// Browser proof that the deployed Go app opens signed in, from a stored session
// and no login form.
//
//   PLMAIL_E2E_STATE=... GO_BASE=... node web/e2e/session-persist.mjs
//
// Usually started by server/scripts/e2e-go.sh, which checks the state file first
// and says what to mint when it is missing. The state is the Playwright
// storageState server/cmd/plmail-session writes: one sealed plmail_session
// cookie, the app's own session. Nothing here types a password or a code, so a
// green run is proof the stored session is what signed the browser in.
//
// What it asserts:
//   1. the first paint is the app, not the login form, and it names the person;
//   2. the inbox draws rows, and the subjects in them are the ones the list
//      route answers for this session — not fixtures from the bundle;
//   3. a row opens its own thread;
//   4. the avatar menu opens with the reference's five rows, and Escape closes
//      it and puts focus back on the avatar;
//   5. Settings → Accounts lists the account, Add account opens the form, the
//      OAuth tab replaces the password panel, and Cancel leaves the list as it
//      was (nothing saved);
//   6. Settings → Security shows the two-factor state the API answers for this
//      session, so the screen is reading the real row.
//
// Not covered: anything that writes (a save, a delete, a send), the admin queue,
// the settings the API does not answer anonymously, and mobile widths. Those
// need a database of the run's own, which is what the proof scripts under
// server/scripts start; this one runs against a deployment that holds the
// owner's real mail.
import fs from 'node:fs'
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'https://mail.otomates.my.id'
const STATE = process.env.PLMAIL_E2E_STATE ?? '/data/home/appdata/plmail-go/ops/browser-state.json'

/** Text the retired fixtures carried. None of it may reach a real inbox. */
const FIXTURE_TEXT = ['Bookshelf dimensions', 'you@example.com', 'Hotel Aare']

/** The reference's avatar rows, in order (templates/_partials/_topbar.html.twig). */
const BAR_ROWS = ['Profile', 'Settings', 'Admin', 'Run setup again', 'Sign out']

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

if (!fs.existsSync(STATE)) {
  console.log(`FAIL: no browser state at ${STATE}`)
  console.log('  mint it with server/cmd/plmail-session (docs/port/release.md)')
  process.exit(1)
}

const thrown = []
// One launch, one context, and the stored cookie handed to it. This is the same
// seed a saved profile gives a browser after a restart.
const browser = await chromium.launch()
const context = await browser.newContext({
  viewport: { width: 1280, height: 900 },
  storageState: STATE,
})
const page = await context.newPage()
page.on('pageerror', (error) => {
  thrown.push(String(error))
  console.log('  [pageerror]', String(error).slice(0, 200))
})

const avatar = page.locator('button.avatar')
const menu = page.locator('.user-menu')

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('button.avatar, form.auth-form input[name="email"]', { timeout: 20000 })

// 1. No login. The stored cookie is what got in, and if the app wanted a form
//    this is where the run has to stop: every later check would be measuring
//    the login screen.
const loginFields = await page.locator('form.auth-form input[name="password"]').count()
check('the stored session opens the app', loginFields === 0 && (await avatar.count()) === 1,
  `${loginFields} password field(s), ${await avatar.count()} avatar(s)`)
if (loginFields > 0) {
  console.log(`\nthe browser was sent to the login form; the session in ${STATE} is not accepted`)
  await browser.close()
  process.exit(1)
}
const who = (await avatar.getAttribute('aria-label')) ?? ''
check('the top bar names the signed-in person', who.startsWith('User menu for ') && who.length > 15, who)

// 2. Rows, and rows that are this session's mail. The list route is the same one
//    the page reads, so a bundle fixture could not satisfy both.
await page.waitForSelector('.mail-row', { timeout: 20000 })
const rows = await page.locator('.mail-row').allInnerTexts()
const list = await (await context.request.get(`${GO}/api/mail/list`)).json()
const emails = Array.isArray(list.emails) ? list.emails : []
check('the inbox draws rows', rows.length > 0, `${rows.length} rows`)
check('the list route answers rows for this session', emails.length > 0, `${emails.length} emails`)
const subjects = emails.slice(0, 5).map((mail) => String(mail.subject ?? '')).filter(Boolean)
const drawn = rows.join('\n')
check('the rows carry the subjects the route answers',
  subjects.length > 0 && subjects.every((subject) => drawn.includes(subject)),
  subjects.join(' | ').slice(0, 160))
const leaked = FIXTURE_TEXT.filter((text) => drawn.includes(text))
check('no fixture text reaches a real inbox', leaked.length === 0, leaked.join(' | '))

// 3. A row opens its own thread.
const first = emails[0]
const row = page.locator('.mail-row').first()
await row.click()
let landed = page.url()
try {
  await page.waitForURL(/\/threads\/[^/]+$/, { timeout: 8000 })
  landed = page.url()
} catch {
  // The row did not open. The message below says which thread it named.
}
check('a row opens its own thread', new URL(landed).pathname === `/threads/${first?.threadId}`,
  `${new URL(landed).pathname} (row names ${first?.threadId})`)
await page.waitForSelector('.thread-head', { timeout: 20000 })
const head = (await page.locator('.thread-head').innerText()).replace(/\s+/g, ' ')
check('the thread head carries the row subject',
  head.includes(String(first?.subject ?? '')), head.slice(0, 120))

// 4. The avatar menu: the reference's rows, then Escape.
await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await avatar.click()
await menu.waitFor({ state: 'visible', timeout: 5000 })
const labels = (await page.locator('.user-menu-row').allInnerTexts())
  .map((text) => text.replace(/\s+/g, ' ').trim())
check('the avatar opens the menu',
  JSON.stringify(labels.slice(0, BAR_ROWS.length)) === JSON.stringify(BAR_ROWS),
  labels.join(' | ').slice(0, 160))
await page.keyboard.press('Escape')
let closed = true
try {
  await menu.waitFor({ state: 'detached', timeout: 3000 })
} catch {
  closed = false
}
check('Escape closes the menu', closed && (await menu.count()) === 0)
check('Escape returns focus to the avatar',
  await page.evaluate(() => document.activeElement?.classList.contains('avatar') ?? false))

// 5. Settings → Accounts, and the Add account form.
await avatar.click()
await menu.waitFor({ state: 'visible', timeout: 5000 })
await page.locator('.user-menu-row').filter({ hasText: 'Settings' }).first().click()
await page.waitForURL('**/settings', { timeout: 20000 })
await page.waitForSelector('.settings-tree', { timeout: 20000 })
// The tree groups pages under a collapsed area: open "Mail accounts" first, the
// way a person does, then follow its Accounts row.
await page.locator('.settings-area-heading').filter({ hasText: 'Mail accounts' }).first().click()
await page.locator('a.settings-page').filter({ hasText: 'Accounts' }).first().click()
await page.waitForURL('**/settings/accounts', { timeout: 20000 })
await page.waitForSelector('#accounts-head', { timeout: 20000 })
// The card paints before its fetch answers, so the rows arrive a beat later.
await page.locator('.account-row').first().waitFor({ timeout: 20000 })
const listedBefore = await page.locator('.account-row').count()
const addresses = (await page.locator('.account-address').allInnerTexts()).map((text) => text.trim())
check('Settings → Accounts lists the account', listedBefore > 0, `${listedBefore} row(s): ${addresses.join(' | ')}`)

await page.locator('button', { hasText: 'Add account' }).first().click()
await page.waitForSelector('#account-tab-oauth', { timeout: 10000 })
const addForm = page.locator('form.settings-form')
check('Add account opens the form', (await addForm.count()) === 1)
check('the form starts on the password panel',
  (await page.locator('#account-panel-password').count()) === 1 &&
  (await page.locator('#account-panel-oauth').count()) === 0)

await page.locator('#account-tab-oauth').click()
await page.waitForSelector('#account-panel-oauth', { timeout: 10000 })
const oauthText = (await page.locator('#account-panel-oauth').innerText()).replace(/\s+/g, ' ')
check('the OAuth tab replaces the password panel',
  (await page.locator('#account-panel-oauth').count()) === 1 &&
  (await page.locator('#account-panel-password').count()) === 0 &&
  (await page.locator('#account-tab-oauth').getAttribute('aria-selected')) === 'true',
  oauthText.slice(0, 140))
check('the OAuth panel says the provider holds the consent',
  /consent screen|continue with|no password/i.test(oauthText), oauthText.slice(0, 120))

// Nothing is saved: Cancel, and the list is the list the run found. This is a
// deployment with the owner's real accounts in it, so the run may open a form
// and must not add to it.
await page.locator('form.settings-form button', { hasText: 'Cancel' }).first().click()
await page.waitForSelector('form.settings-form', { state: 'detached', timeout: 10000 })
check('Cancel leaves the list as it was', (await page.locator('.account-row').count()) === listedBefore,
  `${await page.locator('.account-row').count()} row(s)`)

// 6. Security, against the API's own answer for this session.
const twoFactor = await (await context.request.get(`${GO}/api/auth/twofactor`)).json()
await page.goto(`${GO}/settings/security`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="security-screen"]', { timeout: 20000 })
await page.waitForSelector('[data-testid="two-factor-state"]', { timeout: 20000 })
// The card paints "not read yet" until its own request answers. Waiting for that
// sentence to go is what makes the comparison below mean something.
await page.waitForFunction(
  () => !document.querySelector('[data-testid="two-factor-state"]')?.textContent?.includes('not read yet'),
  undefined,
  { timeout: 20000 },
)
const state = (await page.locator('[data-testid="two-factor-state"]').innerText()).replace(/\s+/g, ' ')
const wantOn = twoFactor.enabled === true
check('Security shows the state the API answers',
  wantOn ? /\bon\b/.test(state) : /\boff\b/.test(state),
  `${state.slice(0, 90)} (api enabled=${twoFactor.enabled})`)
if (wantOn) {
  // The count lives in its own line, and it is the server's number: the state
  // line alone would still read "on" with zero codes left.
  const leftText = await page.locator('[data-testid="two-factor-codes-left"]').innerText()
  check('Security shows the recovery codes left, as the API counts them',
    leftText.includes(String(twoFactor.recoveryCodesRemaining)),
    `${twoFactor.recoveryCodesRemaining} in the API, "${leftText.replace(/\s+/g, ' ').slice(0, 90)}"`)
}

check('nothing threw while the pages painted', thrown.length === 0, thrown[0]?.slice(0, 160))

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exitCode = 1
} else {
  console.log('\nthe stored session opens the app, and every flow the owner clicks answers')
}
