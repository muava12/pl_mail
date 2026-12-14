// Browser proof for the thread view: a row of the list opens that message, and
// the page then reads what the server holds — subject, sender, date, body, the
// folded reply history, the inline image and the attachment.
//
//   node web/e2e/thread.mjs
//
// Usually started by server/scripts/thread-proof.sh, which owns the database, the
// server and the seeding. Point it at another server with GO_BASE and a mailbox
// that already holds mail.
//
// What it asserts:
//   1. clicking the first row leaves the list for that row's own thread, and the
//      address it lands on is the thread the row names;
//   2. the thread the page draws is the one /api/mail/thread answers, down to the
//      subject, so nothing here is a demo row;
//   3. the message reads: sender, date, and the body the server stored;
//   4. the reply history is folded behind the toggle, and opens when clicked;
//   5. the image the body references loads (200, not 401): the browser holds a
//      session cookie, and that is what the route must accept;
//   6. the attachment is listed and downloads.
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   LOGIN_EMAIL    default proof-owner@plmail.test
//   LOGIN_PASSWORD default proof-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'proof-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'proof-password-1'

// Text the seed put in the message. Each one is asserted in a different place,
// so a page that draws the wrong part cannot pass on one of them.
const BODY_TEXT = 'Die Leiter steht am Freitag ab acht im Hof.'
const QUOTE_TEXT = 'Fruehere Zusage aus dem Februar.'
const ATTACHMENT = 'Leihschein.pdf'
const IMAGE_ALT = 'Hof'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })
const page = await context.newPage()

// Everything the browser complained about, and every answer the thread view got.
// A failure prints both, so a red run says what happened rather than only that
// an assertion missed.
const consoleErrors = []
const network = []
page.on('pageerror', (error) => {
  consoleErrors.push(String(error).slice(0, 300))
  console.log('  [pageerror]', String(error).slice(0, 300))
})
page.on('console', (message) => {
  if (message.type() === 'error') consoleErrors.push(message.text().slice(0, 300))
})
page.on('response', (response) => {
  const url = new URL(response.url())
  if (url.pathname.startsWith('/api/mail/') || url.pathname.startsWith('/mail/attachment/')) {
    network.push(`${response.status()} ${url.pathname}${url.search}`)
  }
})

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('form.auth-form input[name="email"], input[aria-label="Search mail"]', { timeout: 20000 })

// A real sign-in through the form: the session cookie is the server's own.
if (await page.locator('form.auth-form input[name="email"]').count() > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
await page.waitForSelector('input[aria-label="Search mail"]', { timeout: 20000 })
console.log(`signed in as ${EMAIL}`)

await page.waitForSelector('.mail-row', { timeout: 20000 })

// The row the person would click, and the thread it names, read from the route
// the list itself used. The click must land on that thread, not on a fixture.
const list = await context.request.get(`${GO}/api/mail/list`)
const inbox = await list.json()
const first = inbox.emails?.[0]
check('the list answered a row', Boolean(first), first ? `${first.id} ${first.threadId}` : JSON.stringify(inbox).slice(0, 160))
if (!first) {
  console.log(`\nnetwork: ${network.join(' | ') || 'none'}`)
  await browser.close()
  process.exit(1)
}

const threadUrl = `${GO}/api/mail/thread?threadId=${first.threadId}`
const threadResponse = await context.request.get(threadUrl)
const thread = await threadResponse.json()
check(
  'the thread route answers the row its thread',
  threadResponse.status() === 200 && (thread.messages ?? []).length > 0,
  `${threadResponse.status()} ${JSON.stringify(thread).slice(0, 200)}`,
)

// The click. Before the fix it changed nothing at all: the row carried no link.
const row = page.locator('.mail-row').first()
await row.click()
let landed = page.url()
try {
  await page.waitForURL(/\/threads\/[^/]+$/, { timeout: 5000 })
  landed = page.url()
} catch {
  // Stays on the list. The message is what the browser shows, plus the row the
  // click was on.
}
check('the row opens its thread', new URL(landed).pathname === `/threads/${first.threadId}`,
  `${landed} (row names ${first.threadId})`)

// The row did not open it, so the view is read at its own address: what the page
// draws for that message is the second half of the bug, and it must be visible
// even when the click already failed.
if (new URL(landed).pathname !== `/threads/${first.threadId}`) {
  console.log('  [landing] the row left the page on the list; opening the address directly')
  await page.goto(`${GO}/threads/${first.threadId}`, { waitUntil: 'domcontentloaded' })
}

console.log(`  api message: ${JSON.stringify(thread.messages?.[0] ?? {}).slice(0, 400)}`)

// The view itself: the route's answer is what the page must draw.
await page.waitForSelector('.thread-subject, .list-body .empty', { timeout: 20000 })
const subjectShown = (await page.locator('.thread-subject').allInnerTexts()).join(' ').trim()
check('the opened view carries the thread subject', subjectShown === (thread.subject ?? ''),
  `${JSON.stringify(subjectShown)} vs api ${JSON.stringify(thread.subject ?? '')}`)

const message = thread.messages?.[0] ?? {}
check('the view names the sender', (await page.locator('.message-from').allInnerTexts()).join(' ').includes(message.sender ?? '\u0000'),
  `${JSON.stringify(await page.locator('.message-from').allInnerTexts())} vs api ${JSON.stringify(message.sender ?? null)}`)
check('the view prints the date', (await page.locator('.message-time').allInnerTexts()).join(' ').trim() !== '')
check('the server answered a body', (message.bodyHtml ?? '') !== '', `${(message.bodyHtml ?? '').length} chars`)
check('the server answered the folded history', (message.quoteHtml ?? '') !== '', `${(message.quoteHtml ?? '').length} chars`)

const bodyText = (await page.locator('.message-body').allInnerTexts()).join('\n')
console.log(`  body: ${JSON.stringify(bodyText.slice(0, 200))}`)
check('the body is readable', bodyText.includes(BODY_TEXT), `want ${JSON.stringify(BODY_TEXT)}`)

// The reply history is behind its toggle: closed first, open after a click.
const quote = page.locator('.message-quote')
const toggle = page.locator('.quote-toggle').first()
check('the quote starts folded', (await toggle.count()) === 1 && (await quote.count()) === 0,
  `toggle ${await toggle.count()}, quote ${await quote.count()}`)
if ((await toggle.count()) === 1) {
  await toggle.click()
  await page.waitForTimeout(100)
  const open = (await quote.allInnerTexts()).join('\n')
  check('the folded history opens', open.includes(QUOTE_TEXT), JSON.stringify(open.slice(0, 120)))
}

// The inline image: the body names /mail/attachment/{id} after the cid rewrite,
// and the browser sends the session cookie there. No cookie, no image.
const image = page.locator('.message-body img').first()
const imageCount = await page.locator('.message-body img').count()
check('the body draws its inline image', imageCount === 1, `${imageCount} images, alt ${IMAGE_ALT}`)
if (imageCount === 1) {
  await page.waitForTimeout(300)
  const loaded = await image.evaluate((node) => ({ src: node.getAttribute('src'), width: node.naturalWidth }))
  check('the inline image loaded', loaded.width > 0, JSON.stringify(loaded))
  const status = network.find((line) => line.includes(loaded.src ?? '\u0000')) ?? 'no request'
  check('the image route answered 200', status.startsWith('200'), status)
}

// The attachment the seed stored beside the body.
const attachments = (await page.locator('.message-attachments a').allInnerTexts()).join(' ')
check('the attachment is listed', attachments.includes(ATTACHMENT), JSON.stringify(attachments))
const attachment = thread.messages?.[0]?.attachments?.[0]
check('the route names the attachment', attachment?.name === ATTACHMENT, JSON.stringify(attachment ?? null))
if (attachment) {
  const download = await context.request.get(`${GO}${attachment.url}`)
  check('the attachment downloads', download.status() === 200, `${download.status()} ${attachment.url}`)
}

check('the page raised no console error', consoleErrors.length === 0, consoleErrors.join(' | ') || 'none')

if (problems.length > 0) {
  console.log(`\nnetwork: ${network.join(' | ') || 'none'}`)
  console.log(`landed on: ${landed}`)
}

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} FAILED: ${problems.join(', ')}`)
  process.exit(1)
}
console.log('\nthread view: all checks passed')
