// Browser proof for the signature badge in the thread view: a signed message
// says who signed it, a tampered one says so, and an unsigned one says nothing.
//
//   node web/e2e/thread-signature.mjs
//
// Usually started by server/scripts/signature-proof.sh, which owns the database,
// the server, the seeding and a throwaway key. Point it elsewhere with GO_BASE
// and a thread id that already has the three messages.
//
// What it asserts:
//   1. the thread route answers each message's signature verdict, so the page
//      draws what the server recorded rather than what the mail claims;
//   2. the verified message carries a valid badge naming the sender's address;
//   3. the tampered message carries an invalid badge, not a verified one;
//   4. the unsigned message carries no badge at all;
//   5. the badge's title carries the signing key, grouped for reading.
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   THREAD_ID      the thread to open; the first thread of the mailbox by default
//   LOGIN_EMAIL    default proof-owner@plmail.test
//   LOGIN_PASSWORD default proof-password-1
//   SHOT_DIR       where the screenshot goes, default /tmp
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'proof-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'proof-password-1'
const SHOT_DIR = process.env.SHOT_DIR ?? '/tmp'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const browser = await chromium.launch()
// A phone, because the badge shares its row with the sender, the recipients and
// the time: a layout that only works at 1280px is not a badge that works.
const context = await browser.newContext({ viewport: { width: 420, height: 900 } })
const page = await context.newPage()
page.on('pageerror', (error) => console.log('  [pageerror]', String(error).slice(0, 200)))

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })

// The shell asks the server before it draws: either the sign-in form or the
// mailbox. Waiting for one of the two is what makes the check below safe.
await page.waitForSelector('form.auth-form input[name="email"], input[aria-label="Search mail"]', {
  timeout: 20000,
})

// A real sign-in through the form: the session cookie is the server's.
if ((await page.locator('form.auth-form input[name="email"]').count()) > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
// The search box is hidden on a phone, so the first row is what says the
// mailbox is drawn.
await page.waitForSelector('.mail-row', { timeout: 20000 })
console.log(`signed in as ${EMAIL}`)

// The thread to open comes from the thread route's own answer, unless the
// caller names one: nothing here guesses an id.
let threadId = process.env.THREAD_ID ?? ''
if (!threadId) {
  const list = await context.request.get(`${GO}/api/mail/list`)
  const answer = await list.json()
  threadId = answer.emails?.[0]?.threadId ?? ''
}
check('a thread id is known', threadId !== '', threadId)

const threadResponse = await context.request.get(`${GO}/api/mail/thread?threadId=${encodeURIComponent(threadId)}`)
const thread = await threadResponse.json()
const messages = thread.messages ?? []
check('the thread route answers the thread', threadResponse.status() === 200 && messages.length > 0,
  `${threadResponse.status()}, ${messages.length} messages`)

const states = messages.map((message) => message.signatureState)
check('the route answers each verdict', states.filter(Boolean).length >= 2, JSON.stringify(states))

await page.goto(`${GO}/threads/${encodeURIComponent(threadId)}`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('.thread-body .message', { timeout: 20000 })

const badges = page.locator('.message-signature')
const drawn = await badges.evaluateAll((nodes) =>
  nodes.map((node) => ({ state: node.dataset.state, text: node.textContent.trim(), title: node.title })))

const valid = drawn.find((badge) => badge.state === 'valid')
check('the verified message draws a valid badge', Boolean(valid), JSON.stringify(drawn))
if (valid) {
  const sender = messages.find((message) => message.signatureState === 'valid')?.senderAddress ?? ''
  check('the badge names the verified signer address', valid.text === `Signed by ${sender}`, valid.text)
  check('the badge carries the signing key in its title', /([0-9A-F]{4} ){3}/.test(valid.title), valid.title)
}

const invalid = drawn.find((badge) => badge.state === 'invalid')
check('the tampered message draws an invalid badge', Boolean(invalid), invalid?.text)
if (invalid) {
  check('the invalid badge says the signature does not match', /does not match/i.test(invalid.text), invalid.text)
}

const unsignedRow = page.locator('.thread-body .message').nth(messages.findIndex((message) => !message.signatureState))
if (messages.some((message) => !message.signatureState)) {
  check('the unsigned message draws no badge',
    (await unsignedRow.locator('.message-signature').count()) === 0)
} else {
  check('the unsigned message draws no badge', false, 'the thread holds no unsigned message')
}

await page.screenshot({ path: `${SHOT_DIR}/thread-signature.png`, fullPage: true })
console.log(`screenshot: ${SHOT_DIR}/thread-signature.png`)

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} FAILED: ${problems.join(', ')}`)
  process.exit(1)
}
console.log('\nall checks passed')
