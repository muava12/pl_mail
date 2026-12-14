// Browser proof for the three defects of #165, on a running Go server.
//
//   node web/e2e/ui-slice.mjs
//
// Usually started by server/scripts/ui-slice-proof.sh, which owns the database,
// the server and the seeding. Point it elsewhere with GO_BASE, against an account
// that owns one starred Inbox message, one Sent message, and a second account
// whose outgoing password is its own.
//
// What it asserts, one block per defect:
//
//   1. /starred draws the starred message; /sent draws the sent one. Neither
//      page says "Nothing at this address.", which is what both said before the
//      routes existed.
//   2. the topbar clock is the real time: it reads like a time, it agrees with the
//      page's own clock at load, it is not the literal 8:53 am, and it moves when
//      the minute turns.
//   3. in Settings → Accounts an account with its own outgoing secret shows the
//      saved mask in the outgoing field, and the primary account, which has none,
//      still shows "Same as the incoming password".
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   LOGIN_EMAIL    default ui-slice-owner@plmail.test
//   LOGIN_PASSWORD default ui-slice-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'ui-slice-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'ui-slice-password-1'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const NOT_HERE = 'Nothing at this address.'
/** short is the first words of a list body, for a log line. */
function short(text) {
  return text.replace(/\s+/g, ' ').trim().slice(0, 70)
}


const browser = await chromium.launch()
const context = await browser.newContext({
  viewport: { width: 1280, height: 900 },
  // The zone and the clock format are the reader's own. Both are named here so
  // the reading is one this proof can know in advance.
  timezoneId: 'Asia/Makassar',
  locale: 'en-US',
})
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

// --- 1. the sidebar's Starred and Sent, which used to lead nowhere ----------
async function openRow(href) {
  const link = page.locator(`.folder-nav a[href="${href}"]`)
  if ((await link.count()) === 0) return false
  await link.click()
  await page.waitForFunction((path) => window.location.pathname === path, href, { timeout: 10000 })
  // The list has answered once it is neither empty nor still loading: a row, or
  // the screen's own empty sentence. The wildcard's sentence is what must not be
  // there, and only the assertions below decide that.
  await page
    .waitForFunction(
      () => {
        const body = document.querySelector('.list-body')
        if (body === null) return false
        const text = (body.innerText || '').trim()
        return text !== '' && text !== 'Loading…'
      },
      null,
      { timeout: 20000 },
    )
    .catch(() => {})
  return true
}

const starred = await openRow('/starred')
check('the sidebar still offers Starred', starred)
const starredBody = await page.locator('.list-body').innerText()
check('Starred is not the 404 sentence', !starredBody.includes(NOT_HERE), short(starredBody))
check('Starred draws the starred message', starredBody.includes('Starred ledger for Q4'), short(starredBody))

const sent = await openRow('/sent')
check('the sidebar still offers Sent', sent)
const sentBody = await page.locator('.list-body').innerText()
check('Sent is not the 404 sentence', !sentBody.includes(NOT_HERE), short(sentBody))
check('Sent draws the sent message', sentBody.includes('Re: Pallet on Friday'), short(sentBody))

// --- 2. the topbar clock, which was the literal string 8:53 am --------------
// The clock runs on a fake instant so the reading and its tick are both known:
// 00:41 UTC is 08:41 in Makassar, where this browser says it is, and the context's
// en-US locale makes the reading the 12-hour one. A build that paints a fixed
// string answers neither.
const clockPage = await context.newPage()
clockPage.on('pageerror', (error) => console.log('  [pageerror]', String(error).slice(0, 200)))
await clockPage.clock.install({ time: new Date('2026-02-03T00:41:00Z') })
await clockPage.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await clockPage.waitForSelector('.chip-clock', { timeout: 20000 })

const clock = clockPage.locator('.chip-clock')
const reading = (await clock.innerText()).trim()
check('the clock is the time in the reader’s zone', reading === '8:41 am', reading)

// A minute later the reading is the next minute, not the same string.
await clockPage.clock.fastForward(61_000)
const after = (await clock.innerText()).trim()
check('the clock advances when the minute turns', after === '8:42 am', `${reading} then ${after}`)
await clockPage.close()

// --- 3. the outgoing password's mask in Settings → Accounts ----------------
await page.goto(`${GO}/settings/accounts`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('.account-row', { timeout: 20000 })

async function placeholdersOf(label) {
  const row = page.locator('.account-row', { hasText: label }).first()
  await row.locator('button', { hasText: 'Edit' }).click()
  await page.waitForSelector('form.settings-form input[name="smtpPassword"]', { timeout: 10000 })
  const imap = await page.locator('input[name="imapPassword"]').getAttribute('placeholder')
  const smtp = await page.locator('input[name="smtpPassword"]').getAttribute('placeholder')
  await page.locator('form.settings-form button', { hasText: 'Cancel' }).click()
  return { imap, smtp }
}

// The account the proof added: its own outgoing secret.
const second = await placeholdersOf('Work')
check('the incoming field masks the stored secret', second.imap === '•••••••• (saved)', String(second.imap))
check('the outgoing field masks its own stored secret', second.smtp === '•••••••• (saved)', String(second.smtp))

// The primary account: no outgoing secret of its own, so the fallback sentence
// is the honest one.
const primary = await placeholdersOf('Primary')
check('an account with no outgoing secret still says it follows the incoming one', primary.smtp === 'Same as the incoming password', String(primary.smtp))

await browser.close()
console.log(problems.length === 0 ? '\nall checks passed' : `\n${problems.length} failed: ${problems.join(', ')}`)
process.exit(problems.length === 0 ? 0 : 1)
