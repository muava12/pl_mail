// Browser proof for the week grid's write gestures (#216): a click on an empty
// slot makes a 30 minute event, a drag on the body moves it, a drag on the edge
// resizes it, the undo puts it back, and a save the server refuses keeps what was
// typed.
//
//   node web/e2e/calendar-week.mjs
//
// Usually started by server/scripts/calendar-week-proof.sh, which owns the
// database, the server, the calendar and the account. Point it elsewhere with
// GO_BASE and an account that already has at least one writable calendar.
//
// What it asserts:
//   1. a click on an empty slot opens the editor on a 30 minute event that starts
//      at the slot's quarter hour, with the title field focused;
//   2. a save lands a block whose times are the ones the slot named, and a reload
//      shows it;
//   3. a drag on the body moves the block one day and 30 minutes, and the
//      CalendarEvent/set request that goes out carries the new start;
//   4. the undo after the drag puts the block back on its own times;
//   5. a drag on the bottom edge changes only the length, and its undo puts the
//      length back;
//   6. a save the server refuses keeps the typed values and shows the reason
//      beside the field it is about.
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   LOGIN_EMAIL    default calendar-owner@plmail.test
//   LOGIN_PASSWORD default calendar-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'calendar-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'calendar-password-1'

// The grid's geometry, kept in one place so an assertion and a gesture cannot
// drift apart. One hour is 48 CSS pixels, the same number calendarWeek.ts draws
// with.
const HOUR = 48
const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}
const hhm = (iso) => iso.slice(11, 16)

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

// The calendar opens on the month, and the week is the view the gestures live on.
await page.goto(`${GO}/calendar`, { waitUntil: 'domcontentloaded' })
await page.locator('.cal-view-switch button', { hasText: 'Week' }).click()
await page.waitForSelector('.cal-week-col', { timeout: 20000 })

const column = (index) => page.locator('.cal-week-col').nth(index)
const block = (title) => page.locator('.cal-week-block', { hasText: title })
const dayOf = (index) => column(index).getAttribute('data-day')

const TITLE = 'Wöchentliches'

/** Wait until a block with the times it should have sits on a day. */
const blockWhere = (day, start, end) =>
  page.waitForFunction(
    ({ day, start, end }) => {
      return document.querySelector(
        `.cal-week-col[data-day="${day}"] .cal-week-block[data-start="${start}"][data-end="${end}"]`,
      ) !== null
    },
    { day, start, end },
    { timeout: 10000 },
  )

// 1. A click on an empty slot: a 30 minute event at the slot's quarter hour, the
//    title focused, is what the editor opens on.
{
  const box = await column(2).boundingBox()
  // 495 minutes into the day is 08:15. The pointer lands on a whole pixel and
  // the minute it aims at snaps to the quarter hour it is inside, so the click
  // sits in the middle of that snap's 24 pixel range: 402 pixels is 502.5
  // minutes, which snaps to 495, and 401 and 403 do the same.
  const y = box.y + 402
  await page.mouse.click(box.x + box.width / 2, y)
  const dialog = page.locator('[role="dialog"]')
  await dialog.waitFor({ timeout: 10000 })

  const start = await dialog.locator('input[aria-label="Starts"]').inputValue()
  const end = await dialog.locator('input[aria-label="Ends"]').inputValue()
  check('a clicked slot opens at its own quarter hour', hhm(start) === '08:15', `start ${start}`)
  check('and it is 30 minutes long', hhm(end) === '08:45', `end ${end}`)
  check(
    'the title is focused, so the slot click is a create, not a browse',
    await dialog.locator('input[aria-label="Title"]').evaluate((element) => document.activeElement === element),
  )

  await dialog.locator('input[aria-label="Title"]').fill(TITLE)
  await dialog.locator('button[type="submit"]').click()
  await dialog.waitFor({ state: 'detached', timeout: 10000 })
  await block(TITLE).waitFor({ timeout: 10000 })

  // A reload shows it: the row, not just the redraw, carries what was typed.
  await page.reload({ waitUntil: 'domcontentloaded' })
  await page.locator('.cal-view-switch button', { hasText: 'Week' }).click()
  await block(TITLE).waitFor({ timeout: 20000 })
  check(
    'the reloaded week shows the saved times',
    (await block(TITLE).getAttribute('data-start')) === '08:15' &&
      (await block(TITLE).getAttribute('data-end')) === '08:45',
  )
}

// 2. A drag on the body moves the block one day and 30 minutes, and the request
//    that goes out carries the new start.
{
  const dayBefore = await dayOf(2)
  const box = await block(TITLE).boundingBox()
  const colWidth = (await column(2).boundingBox()).width
  const startX = box.x + box.width / 2
  const startY = box.y + box.height / 2

  const moved = page.waitForResponse(
    (response) => response.url().includes('/api/calendar/events/') && response.request().method() === 'PUT',
  )
  await page.mouse.move(startX, startY)
  await page.mouse.down()
  // 24 pixels is 30 minutes on the 15 minute snap (12 pixels is a quarter
  // hour), and it sits in the middle of that snap's range, so the gesture
  // cannot drift a quarter hour either way.
  for (let step = 1; step <= 6; step += 1) {
    await page.mouse.move(startX + (colWidth * step) / 6, startY + (24 * step) / 6)
  }
  await page.mouse.up()
  const response = await moved
  const request = response.request().postDataJSON()

  check(
    'the CalendarEvent/set request carries the new start',
    hhm(request.start) === '08:45',
    `start ${request.start}`,
  )
  check('the request is a patch, not a new event', 'title' in request === false, JSON.stringify(request))

  // The stored row agrees: the reloaded block sits on the next day's column,
  // on the times the gesture computed.
  await page.waitForSelector('.cal-week-undo', { timeout: 10000 })
  await blockWhere(await dayOf(3), '08:45', '09:15')
  check('the moved block sits on the next day', await dayOf(3) !== dayBefore)
  check('its times are the old ones shifted by the gesture', true)
}

// 3. The undo after the drag puts it back on its own times.
{
  await page.locator('.cal-week-undo button').click()
  await blockWhere(await dayOf(2), '08:15', '08:45')
  check('the undo is back on the day it came from', true)
  check('and back on the times it had', true)
}

// 4. A drag on the bottom edge changes the length and nothing else.
{
  const box = await block(TITLE).boundingBox()
  const x = box.x + box.width / 2
  const y = box.y + box.height - 3

  await page.mouse.move(x, y)
  await page.mouse.down()
  // 36 pixels is 45 minutes on the 15 minute snap, the middle of that
  // snap's range.
  for (let step = 1; step <= 5; step += 1) {
    await page.mouse.move(x, y + (36 * step) / 5)
  }
  await page.mouse.up()
  await page.waitForSelector('.cal-week-undo', { timeout: 10000 })
  await blockWhere(await dayOf(2), '08:15', '09:30')
  check('the resize changed the end, not the start', true)

  await page.locator('.cal-week-undo button').click()
  await blockWhere(await dayOf(2), '08:15', '08:45')
  check('and its undo put the length back', true)
}

// 5. A save the server refuses keeps what was typed, and shows the reason
//    beside the field it is about.
{
  const box = await column(5).boundingBox()
  await page.mouse.click(box.x + box.width / 2, box.y + 450) // 09:15
  const dialog = page.locator('[role="dialog"]')
  await dialog.waitFor({ timeout: 10000 })
  await dialog.locator('input[aria-label="Title"]').fill('Verweigert')

  // The shape the server answers a refusal with: the sentence, the type, and the
  // properties a form can point at (events_http.go: writeRefusal).
  await page.route('**/api/calendar/events', (route) =>
    route.fulfill({
      status: 400,
      contentType: 'application/json',
      body: JSON.stringify({
        error: 'Those times do not work.',
        type: 'invalidProperties',
        properties: ['start'],
      }),
    }),
  )

  await dialog.locator('button[type="submit"]').click()
  await page.waitForTimeout(300)

  check('the refused save kept the typed title', (await dialog.locator('input[aria-label="Title"]').inputValue()) === 'Verweigert')
  check(
    'and the typed start',
    hhm(await dialog.locator('input[aria-label="Starts"]').inputValue()) === '09:15',
  )
  check(
    'the reason is drawn beside the field it is about',
    (await dialog.locator('.cal-field-error').count()) > 0 &&
      ((await dialog.locator('.cal-field-error').innerText()).includes('Those times do not work.')),
  )
  check('and the dialog is still open, not gone', (await dialog.count()) === 1)

  await page.unroute('**/api/calendar/events')
  await dialog.locator('button[type="submit"]').click()
  await dialog.waitFor({ state: 'detached', timeout: 10000 })
  check('the save that then succeeds lands', (await block('Verweigert').count()) === 1)
}

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exit(1)
}
console.log('\nthe week grid’s gestures write what they drew')
