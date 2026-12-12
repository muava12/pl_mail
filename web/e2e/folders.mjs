// Browser proof for the folder tree (#88): a person makes a folder, makes one
// inside it, files a message into the nested one, renames it, and deletes it —
// all through the page, not through the routes.
//
//   node web/e2e/folders.mjs
//
// Usually started by server/scripts/folders-ui-proof.sh, which owns the database,
// the server and the seeding. Point it elsewhere with GO_BASE and an account that
// already holds one unread message in its Inbox.
//
// What it asserts:
//   1. the sidebar draws the Folders section, and a new folder appears in it;
//   2. a folder made inside it is drawn indented, which is the tree;
//   3. the measured chrome beside the tree did not move: the sidebar is 212px,
//      the four fixed rows are 33px, and the tree's own rows are 30px;
//   4. the tree carries the unread counter the mailbox row stores;
//   5. the row's move menu files the message into the nested folder: the row
//      leaves the Inbox, and the nested folder's list shows it;
//   6. a rename reaches the tree;
//   7. a delete asks first, says how many messages will go, and takes the folder
//      and its message away.
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   LOGIN_EMAIL    default folders-owner@plmail.test
//   LOGIN_PASSWORD default folders-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'folders-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'folders-password-1'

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

// The Inbox has one unread message and one read one, so the tree's counter and
// the list's rows are both real.
await page.waitForSelector('.mail-row', { timeout: 20000 })

// 1. The section, and a folder made through it.
const tree = page.locator('section[aria-label="Folders"]')
check('the sidebar draws the Folders section', (await tree.count()) === 1)
check('an account with no folders says so', (await tree.locator('.side-empty').count()) === 1)

await tree.locator('button[aria-label="New folder"]').click()
await tree.locator('input[aria-label="Folder name"]').fill('Work')
await tree.locator('button[type="submit"]').click()
await tree.locator('.tree-row', { hasText: 'Work' }).waitFor({ timeout: 10000 })
check('the new folder appears in the tree', (await tree.locator('.tree-row').count()) === 1)

// 2. A folder inside it, from the folder's own menu.
await tree.locator('button[aria-label="Actions for Work"]').click()
await tree.locator('button[role="menuitem"]', { hasText: 'New subfolder' }).click()
await tree.locator('input[aria-label="Folder name"]').fill('Invoices')
await tree.locator('button[type="submit"]').click()
await tree.locator('.tree-row', { hasText: 'Invoices' }).waitFor({ timeout: 10000 })

const invoicesItem = tree.locator('.tree-item', { hasText: 'Invoices' }).first()
const indent = await invoicesItem.evaluate((element) => getComputedStyle(element).paddingLeft)
check('the nested folder is drawn indented', indent === '12px', indent)

// 3. The chrome beside the tree.
const sidebarWidth = await page.locator('.sidebar').evaluate((element) => Math.round(element.getBoundingClientRect().width))
check('the sidebar is still 212px', sidebarWidth === 212, `${sidebarWidth}px`)

const fixedRowHeights = await page.locator('.folder-nav .folder').evaluateAll((rows) =>
  rows.map((row) => Math.round(row.getBoundingClientRect().height)),
)
check(
  'the fixed rows keep their 33px height',
  fixedRowHeights.length >= 4 && fixedRowHeights.every((height) => height === 33),
  fixedRowHeights.join(','),
)

const treeRowHeight = await tree
  .locator('.tree-row', { hasText: 'Work' })
  .evaluate((row) => Math.round(row.getBoundingClientRect().height))
check('a tree row is the 30px the sheet gives it', treeRowHeight === 30, `${treeRowHeight}px`)

// 5. Filing the unread message into the nested folder.
const inboxRows = await page.locator('.mail-row').count()
await page.locator('.mail-row', { hasText: 'Ledger for Q4' }).hover()
await page.locator('button[aria-label^="Move Ledger for Q4"]').click()
const menu = page.locator('.move-menu')
await menu.waitFor({ timeout: 5000 })
check('the move menu lists both folders', (await menu.locator('.move-item').count()) === 2)
const nestedIndent = await menu
  .locator('.move-item', { hasText: 'Invoices' })
  .evaluate((item) => getComputedStyle(item).paddingLeft)
check('the nested folder is indented in the menu too', nestedIndent === '22px', nestedIndent)

await menu.locator('.move-item', { hasText: 'Invoices' }).click()
await page.locator('.mail-row', { hasText: 'Ledger for Q4' }).waitFor({ state: 'detached', timeout: 10000 })
check('the moved row left the Inbox', (await page.locator('.mail-row').count()) === inboxRows - 1)

// 4. The counter, from the mailbox row the server refreshed.
const count = tree.locator('.tree-item', { hasText: 'Invoices' }).first().locator('.tree-count')
await count.waitFor({ timeout: 10000 })
check('the nested folder shows its unread counter', (await count.textContent()) === '1')

// 6. The nested folder's own list, and a rename.
await tree.locator('.tree-row', { hasText: 'Invoices' }).click()
await page.locator('.mail-row', { hasText: 'Ledger for Q4' }).waitFor({ timeout: 10000 })
check('the nested folder lists the message filed into it', (await page.locator('.mail-row').count()) === 1)

// The address of the folder's own list, kept for the last check.
const folderURL = page.url()
check('the folder has an address of its own', /\/folders\/\d+$/.test(folderURL), folderURL)

await tree.locator('button[aria-label="Actions for Invoices"]').click()
await tree.locator('button[role="menuitem"]', { hasText: 'Rename' }).click()
await tree.locator('input[aria-label="New name for Invoices"]').fill('Bills')
await tree.locator('button[type="submit"]').click()
await tree.locator('.tree-row', { hasText: 'Bills' }).waitFor({ timeout: 10000 })
check('the rename reaches the tree', (await tree.locator('.tree-row', { hasText: 'Invoices' }).count()) === 0)

// 7. The delete, which asks first and says what goes with it.
await tree.locator('button[aria-label="Actions for Bills"]').click()
await tree.locator('button[role="menuitem"]', { hasText: 'Delete' }).click()
const confirm = tree.locator('.tree-confirm-box')
await confirm.waitFor({ timeout: 5000 })
const sentence = (await confirm.locator('p').textContent()) ?? ''
check('the delete asks first and counts the messages', sentence.includes('1 message'), sentence.trim())

await confirm.locator('button', { hasText: 'Delete' }).click()
await tree.locator('.tree-row', { hasText: 'Bills' }).waitFor({ state: 'detached', timeout: 10000 })
check('the folder is gone after the delete', (await tree.locator('.tree-row').count()) === 1)

await page.goto(folderURL, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('.list-body', { timeout: 20000 })
check('the emptied folder no longer holds the message', (await page.locator('.mail-row').count()) === 0)

await browser.close()

console.log('')
if (problems.length > 0) {
  console.log(`FOLDERS UI PROOF FAILED: ${problems.join('; ')}`)
  process.exit(1)
}
console.log('FOLDERS UI PROOF PASSED')
