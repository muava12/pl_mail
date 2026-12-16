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
//      follows it after a reload;
//   4. the chevron opens that account's folders and leaves the other account
//      closed — and the folders are read when it is pressed, not before;
//   5. the open state is the server's, not this tab's: a reload draws the same two
//      accounts open, and a second browser sees them open too;
//   6. a keyboard alone reaches both controls: the name is a link, the chevron is a
//      button with a name of its own, and Tab then Enter (or Space) is all it takes.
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

// 4. The chevron opens that account's folders, and only that account's.
const folderRequests = []
page.on('request', (request) => {
  if (request.url().includes('/api/mail/folders')) folderRequests.push(request.url())
})

const ownerRow = section.locator('.account-item', { hasText: 'Sidebar Owner' }).first()
const workRow = section.locator('.account-item', { hasText: 'Sidebar Work' }).first()
const ownerToggle = ownerRow.locator('button.account-toggle')
const workToggle = workRow.locator('button.account-toggle')

check('each account has its own chevron', (await section.locator('button.account-toggle').count()) === 2)
check('the chevron is a button with the account in its name', (await workToggle.getAttribute('aria-label')) === 'Show the folders of Sidebar Work', await workToggle.getAttribute('aria-label'))
check('the chevron says which list it controls', (await workToggle.getAttribute('aria-controls')) === 'account-folders-2', await workToggle.getAttribute('aria-controls'))
check('both accounts start closed', (await workToggle.getAttribute('aria-expanded')) === 'false' && (await ownerToggle.getAttribute('aria-expanded')) === 'false')

folderRequests.length = 0
await workToggle.click()
await workRow.locator('ul.account-folders li').first().waitFor({ timeout: 10000 })

check('pressing the chevron opens it', (await workToggle.getAttribute('aria-expanded')) === 'true')
const workFolders = await workRow.locator('ul.account-folders .tree-name').allInnerTexts()
check('the opened account draws its own folders', workFolders.includes('Archive'), workFolders.join('|'))

const ownerFolders = await ownerRow.locator('ul.account-folders').evaluate((element) => element.hidden)
check('the other account stays closed', ownerFolders === true)
check('the other account is still expanded=false', (await ownerToggle.getAttribute('aria-expanded')) === 'false')

check(
  'only the opened account\'s folders were read',
  folderRequests.length === 1 && folderRequests[0].includes('account=2'),
  folderRequests.join(' '),
)

// The other account opens its own list, and the first one stays open: the
// reference keeps several accounts expanded at once.
folderRequests.length = 0
await ownerToggle.click()
await ownerRow.locator('ul.account-folders li').first().waitFor({ timeout: 10000 })
const ownerNames = await ownerRow.locator('ul.account-folders .tree-name').allInnerTexts()
check('the second account draws its own folders', ownerNames.length > 0, ownerNames.join('|'))
check('its folders were read for its own account', folderRequests.length === 1 && folderRequests[0].includes('account=1'), folderRequests.join(' '))
check('the first account is still open', (await workToggle.getAttribute('aria-expanded')) === 'true')
check('one account\'s folders never appear under the other', (await workRow.locator('ul.account-folders .tree-name').allInnerTexts()).join('|') !== ownerNames.join('|'))

// 5. The state is the server's: a reload draws both accounts open without a press.
const stored = await page.evaluate(async () => {
  const answer = await fetch('/api/mail/sidebar/accounts', { credentials: 'same-origin' })
  const body = await answer.json()
  return body.accounts.map((account) => `${account.id}:${account.expanded}`).join(',')
})
check('the server stores both accounts open', stored === '1:true,2:true', stored)

await page.reload({ waitUntil: 'domcontentloaded' })
await section.locator('.account-row').first().waitFor({ timeout: 20000 })
await section.locator('#account-folders-2 .tree-row').first().waitFor({ timeout: 10000 })
check('a reload draws the first account open', (await section.locator('button[data-account-toggle="1"]').getAttribute('aria-expanded')) === 'true')
check('a reload draws the second account open', (await section.locator('button[data-account-toggle="2"]').getAttribute('aria-expanded')) === 'true')
check(
  'the open account draws its folders without another press',
  (await section.locator('#account-folders-2 .tree-name').allInnerTexts()).includes('Archive'),
)

// Another browser, no local state of its own: the same two accounts are open,
// because the state lives on the person's row rather than in this tab.
const other = await (await browser.newContext({ viewport: { width: 1280, height: 900 } })).newPage()
await other.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await other.waitForSelector('form.auth-form input[name="email"], input[aria-label="Search mail"]', { timeout: 20000 })
if ((await other.locator('form.auth-form input[name="email"]').count()) > 0) {
  await other.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await other.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await other.locator('form.auth-form button[type="submit"]').click()
}
await other.waitForSelector('section[aria-label="Accounts"] .account-row', { timeout: 20000 })
check('a second browser draws them open too', (await other.locator('button[data-account-toggle="2"]').getAttribute('aria-expanded')) === 'true')
await other.close()

// Closing is remembered the same way.
await section.locator('button[data-account-toggle="2"]').click()
await page.waitForTimeout(300)
const closed = await page.evaluate(async () => {
  const answer = await fetch('/api/mail/sidebar/accounts', { credentials: 'same-origin' })
  const body = await answer.json()
  return body.accounts.map((account) => `${account.id}:${account.expanded}`).join(',')
})
check('closing one account is stored, and leaves the other open', closed === '1:true,2:false', closed)

// 6. Keyboard only. Nothing here uses the mouse: Tab moves the focus, Enter follows
// the name, Space presses the chevron.
await page.goto(`${GO}/?account=1`, { waitUntil: 'domcontentloaded' })
await section.locator('.account-row').first().waitFor({ timeout: 20000 })

/** tabUntil presses Tab until the focused element names `match`. */
async function tabUntil(match, limit = 150) {
  for (let press = 0; press < limit; press++) {
    await page.keyboard.press('Tab')
    const named = await page.evaluate((wanted) => {
      const element = document.activeElement
      if (element === null) return false
      const label = element.getAttribute('aria-label') ?? element.textContent ?? ''
      return label.includes(wanted)
    }, match)
    if (named) return true
  }
  return false
}

/** focused is what the page's focus is on, as the attributes a reader would hear. */
const focused = () =>
  page.evaluate(() => {
    const element = document.activeElement
    if (element === null) return { role: '', label: '', outline: '', tag: '' }
    const style = getComputedStyle(element)
    return {
      role: element.getAttribute('role') ?? element.tagName.toLowerCase(),
      label: element.getAttribute('aria-label') ?? element.textContent ?? '',
      outline: style.outlineStyle === 'none' ? '0px' : style.outlineWidth,
      tag: element.tagName.toLowerCase(),
    }
  })

check('the row is a link a screen reader finds by its name', (await page.getByRole('link', { name: 'Open the mail of Sidebar Work' }).count()) === 1)
check('the chevron is a button with a name of its own', (await page.getByRole('button', { name: 'Show the folders of Sidebar Work' }).count()) === 1)

check('Tab reaches the account name', await tabUntil('Open the mail of Sidebar Work'))
const onName = await focused()
check('the name is an anchor, not a button', onName.tag === 'a', onName.tag)
check('the focused row shows a focus ring', onName.outline !== '0px', onName.outline)

await page.keyboard.press('Enter')
await page.waitForFunction(() => new URLSearchParams(location.search).get('account') === '2', null, { timeout: 10000 })
check('Enter on the name opens that account', new URL(page.url()).search.includes('account=2'), page.url())

await section.locator('.account-row').first().waitFor({ timeout: 20000 })
check('Tab reaches the chevron after it', await tabUntil('Show the folders of Sidebar Work'))
const onToggle = await focused()
check('the chevron is a button, and is a different control from the name', onToggle.tag === 'button', onToggle.tag)
check('the focused chevron shows a focus ring', onToggle.outline !== '0px', onToggle.outline)

await page.keyboard.press('Space')
await section.locator('#account-folders-2 .tree-row, #account-folders-2 .side-empty').first().waitFor({ timeout: 10000 })
check('Space presses the chevron', (await page.locator('button[data-account-toggle="2"]').getAttribute('aria-expanded')) === 'true')
check(
  'the button says what pressing it again does',
  (await page.locator('button[data-account-toggle="2"]').getAttribute('aria-label')) === 'Hide the folders of Sidebar Work',
)

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exit(1)
}
console.log('\nall sidebar account assertions passed')
