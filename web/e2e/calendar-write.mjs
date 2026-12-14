// Browser proof for the calendar write surface (#119): a person clicks an empty
// day, types a title, saves, edits what they made, and deletes it — all through the
// page, not through the routes.
//
//   node web/e2e/calendar-write.mjs
//
// Usually started by server/scripts/calendar-write-proof.sh, which owns the
// database, the server, the calendar and the account. Point it elsewhere with
// GO_BASE and an account that already has at least one writable calendar.
//
// What it asserts:
//   1. the month grid is drawn, with today's cell marked;
//   2. a click on an empty day opens the editor, and a save puts a chip in that
//      cell with the title that was typed;
//   3. two events at the same hour are two lanes of one row, side by side, rather
//      than one under the other — the honest drawing of a conflict;
//   4. clicking a chip opens the editor on that event, and a second save renames
//      the chip;
//   5. Delete asks first, and only the second press takes the event away;
//   6. the month's chrome did not move: the head is still 44px and the grid is
//      still seven columns.
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   LOGIN_EMAIL    default calendar-owner@plmail.test
//   LOGIN_PASSWORD default calendar-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'calendar-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'calendar-password-1'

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
await page.goto(`${GO}/calendar`, { waitUntil: 'domcontentloaded' })

// 1. The grid, and its chrome.
await page.waitForSelector('.cal-grid .cal-cell', { timeout: 20000 })
const cells = await page.locator('.cal-cell').count()
check('the month draws whole weeks of cells', cells % 7 === 0, `${cells} cells`)
check("today's cell is marked", (await page.locator('.cal-cell-today').count()) === 1)

const headHeight = await page
  .locator('.cal-month-head')
  .evaluate((element) => Math.round(element.getBoundingClientRect().height))
check('the month head is still 44px', headHeight === 44, `${headHeight}px`)

const columns = await page
  .locator('.cal-grid')
  .evaluate((element) => getComputedStyle(element).gridTemplateColumns.split(' ').length)
check('the grid is still seven columns', columns === 7, `${columns} columns`)

const today = page.locator('.cal-cell-today')
const dialog = page.locator('[role="dialog"]')

// 2. A click on the empty part of a day opens the editor, and a save lands.
await today.click({ position: { x: 8, y: 60 } })
await dialog.waitFor({ timeout: 10000 })
check('clicking an empty day opens the editor', (await dialog.locator('.cal-form-title').innerText()) === 'New event')

await dialog.locator('input[aria-label="Title"]').fill('Quartalsplanung')
await dialog.locator('button[type="submit"]').click()
await dialog.waitFor({ state: 'detached', timeout: 10000 })

const planning = today.locator('button.cal-event', { hasText: 'Quartalsplanung' })
await planning.waitFor({ timeout: 10000 })
check('the saved event is drawn in the cell that was clicked', (await planning.count()) === 1)

// 3. A second event at the same hour is a lane beside it, not a line under it.
await today.click({ position: { x: 8, y: 60 } })
await dialog.waitFor({ timeout: 10000 })
await dialog.locator('input[aria-label="Title"]').fill('Standup')
await dialog.locator('button[type="submit"]').click()
await dialog.waitFor({ state: 'detached', timeout: 10000 })
await today.locator('button.cal-event', { hasText: 'Standup' }).waitFor({ timeout: 10000 })

const lane = today.locator('.cal-row[data-lanes="2"]')
check('two meetings at the same hour share one row of two lanes', (await lane.count()) === 1)
if ((await lane.count()) === 1) {
  const boxes = await lane.locator('button.cal-event').evaluateAll((chips) =>
    chips.map((chip) => {
      const box = chip.getBoundingClientRect()
      return { top: Math.round(box.top), left: Math.round(box.left), width: Math.round(box.width) }
    }),
  )
  check('the two lanes start at the same height', boxes[0].top === boxes[1].top, JSON.stringify(boxes))
  check('the two lanes do not overlap each other', boxes[0].left + boxes[0].width <= boxes[1].left + 1, JSON.stringify(boxes))
}

// 4. Clicking a chip opens that event, and a save renames it.
await planning.click()
await dialog.waitFor({ timeout: 10000 })
check('clicking a chip opens the editor on that event', (await dialog.locator('.cal-form-title').innerText()) === 'Edit event')
check(
  'the editor opens with the stored title',
  (await dialog.locator('input[aria-label="Title"]').inputValue()) === 'Quartalsplanung',
)
await dialog.locator('input[aria-label="Title"]').fill('Quartalsplanung Q4')
await dialog.locator('button[type="submit"]').click()
await dialog.waitFor({ state: 'detached', timeout: 10000 })
const renamed = today.locator('button.cal-event', { hasText: 'Quartalsplanung Q4' })
await renamed.waitFor({ timeout: 10000 })
check('the rename reaches the cell', (await renamed.count()) === 1)

// 5. Delete asks first.
await renamed.click()
await dialog.waitFor({ timeout: 10000 })
await dialog.locator('button.cal-delete').click()
check(
  'Delete asks before it deletes',
  (await dialog.locator('button.cal-delete').innerText()) === 'Delete this event?',
)
check('the event is still drawn while the question is open', (await today.locator('button.cal-event').count()) === 2)
await dialog.locator('button.cal-delete').click()
await dialog.waitFor({ state: 'detached', timeout: 10000 })
await page.waitForTimeout(500)
check(
  'the second press takes the event away',
  (await today.locator('button.cal-event', { hasText: 'Quartalsplanung Q4' }).count()) === 0,
)
check('the other event is still there', (await today.locator('button.cal-event', { hasText: 'Standup' }).count()) === 1)

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exit(1)
}
console.log('\nthe calendar write surface works through the page')
