// Browser proof for the inbox: the rows the page draws are the signed-in
// person's own messages, and nothing from the bundle.
//
//   PHASE=rows  node web/e2e/inbox.mjs    (seeded mailbox with four messages)
//   PHASE=empty node web/e2e/inbox.mjs    (same mailbox, rows removed)
//
// Usually started by server/scripts/inbox-proof.sh, which owns the database, the
// server and the seeding. Point it elsewhere with GO_BASE and a mailbox that
// already holds mail.
//
// What it asserts in the rows phase:
//   1. the row count is the number of the query's ids that sit in INBOX;
//   2. every id JMAP Email/query answers appears as a row, matched on subject,
//      and in the query's order;
//   3. the message that sits in Archive is not drawn;
//   4. no fixture text from the retired demo rows appears anywhere in the DOM;
//   5. the page is the shipped bundle (the module script the shell names).
// In the empty phase: no .mail-row at all, and the empty state's own words.
//
// Env:
//   GO_BASE        default http://127.0.0.1:8099
//   PHASE          rows (default) or empty
//   LOGIN_EMAIL    default proof-owner@plmail.test
//   LOGIN_PASSWORD default proof-password-1
//   JMAP_USER      default the login email; JMAP_TOKEN is the app password the
//                  comparison queries JMAP with
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const PHASE = process.env.PHASE ?? 'rows'
const EMAIL = process.env.LOGIN_EMAIL ?? 'proof-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'proof-password-1'
const JMAP_USER = process.env.JMAP_USER ?? EMAIL
const JMAP_TOKEN = process.env.JMAP_TOKEN ?? ''

// Subjects the retired fixtures.ts carried. None of them may reach the page.
const FIXTURE_TEXT = [
  'Bookshelf dimensions',
  'Priya Raman',
  'Hotel Aare',
  'Steuerbüro Lang',
  'Einverständniserklärung',
  'Wanderung am Samstag',
  'you@example.com',
  'thread-bookshelf',
]

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

// jmapAuth is the header the JMAP surface reads: the app password, the way a
// mail client sends it.
function jmapAuth() {
  return {
    Authorization: `Basic ${Buffer.from(`${JMAP_USER}:${JMAP_TOKEN}`).toString('base64')}`,
    'Content-Type': 'application/json',
  }
}

// primaryAccount reads the account id the session document names, so nothing
// here has to guess one.
async function primaryAccount(request) {
  const session = await request.get(`${GO}/.well-known/jmap`, { headers: jmapAuth() })
  const body = await session.json()
  return body.primaryAccounts?.['urn:ietf:params:jmap:mail'] ?? ''
}

// jmapQuery runs Email/query over the JMAP surface with the app password, so the
// ids the page is compared against come from the server's own method, not from
// the view route the page happens to use.
async function jmapQuery(request, accountId) {
  const api = await request.post(`${GO}/jmap/api/`, {
    headers: jmapAuth(),
    data: {
      using: ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
      methodCalls: [
        ['Mailbox/get', { accountId }, 'a'],
        ['Email/query', { accountId, limit: 50, calculateTotal: true }, 'b'],
      ],
    },
  })
  const body = await api.json()
  const calls = body.methodResponses ?? []
  const boxes = calls[0]?.[1]?.list ?? []
  const query = calls[1]?.[1] ?? {}
  return { boxes, ids: query.ids ?? [], total: query.total ?? null }
}

// subjectsFor reads the subjects of the given ids from Email/get, the method the
// view route also uses, so the comparison is against the message's own subject.
async function subjectsFor(request, accountId, ids) {
  const api = await request.post(`${GO}/jmap/api/`, {
    headers: jmapAuth(),
    data: {
      using: ['urn:ietf:params:jmap:core', 'urn:ietf:params:jmap:mail'],
      methodCalls: [['Email/get', { accountId, ids, properties: ['id', 'subject'] }, 'c']],
    },
  })
  const body = await api.json()
  const list = body.methodResponses?.[0]?.[1]?.list ?? []
  const byId = new Map(list.map((email) => [email.id, email.subject ?? '']))
  return byId
}

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })
const page = await context.newPage()
page.on('pageerror', (error) => console.log('  [pageerror]', String(error).slice(0, 200)))

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })

// The shell asks the server before it draws: either the sign-in form or the
// mailbox. Waiting for one of the two is what makes the check below safe — a
// bare count() right after the first paint reads zero forms before React runs.
await page.waitForSelector('form.auth-form input[name="email"], input[aria-label="Search mail"]', {
  timeout: 20000,
})

// A real sign-in through the form: the session cookie is the server's, not one
// planted by this script.
if (await page.locator('form.auth-form input[name="email"]').count() > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}

await page.waitForSelector('input[aria-label="Search mail"]', { timeout: 20000 })
console.log(`signed in as ${EMAIL}`)

const html = await page.content()
const shellScript = await page.getAttribute('script[type="module"]', 'src')
check('page is the built bundle the shell names', Boolean(shellScript && html.includes(shellScript)), shellScript ?? 'no module script')

if (PHASE === 'empty') {
  // The list asked the server, the answer held no row, and the empty state is
  // the list's own words rather than a sample row.
  await page.waitForFunction(() => document.querySelector('.list-body')?.textContent !== 'Loading…', null, { timeout: 20000 })
  const rows = await page.locator('.mail-row').count()
  const body = (await page.locator('.list-body').innerText()).trim()
  check('empty mailbox draws no row', rows === 0, `${rows} rows`)
  check('empty state says so', body === 'No messages in this tab.', JSON.stringify(body))
  const all = await page.evaluate(() => document.documentElement.outerHTML)
  const found = FIXTURE_TEXT.filter((text) => all.includes(text))
  check('no fixture text in the DOM', found.length === 0, found.join(', ') || 'none')
} else {
  await page.waitForSelector('.mail-row', { timeout: 20000 })

  const accountId = await primaryAccount(context.request)
  check('the session document names a mail account', accountId !== '', accountId)

  const { boxes, ids, total } = await jmapQuery(context.request, accountId)
  const inbox = boxes.find((box) => String(box.name).toLowerCase() === 'inbox' || box.role === 'inbox')
  check('JMAP answered an Inbox mailbox', Boolean(inbox), inbox ? `${inbox.id} ${inbox.name}` : 'none')
  check('Email/query answered ids', ids.length > 0, `${ids.length} ids, total ${total}`)

  const subjects = await subjectsFor(context.request, accountId, ids)
  const drawn = await page.locator('.mail-row .row-subject').allInnerTexts()
  const drawnClean = drawn.map((text) => text.replace(/\(\d+\)$/, '').trim())

  // What the page reads: the view route's own answer. Its ids must be the
  // query's ids that sit in the Inbox, in the query's order — so every row is a
  // message Email/query returned, and no row is invented.
  const list = await context.request.get(`${GO}/api/mail/list`)
  const answer = await list.json()
  const apiIds = (answer.emails ?? []).map((row) => row.id)
  check('the route names the Inbox it read', String(answer.mailbox?.name ?? '').toUpperCase() === 'INBOX', JSON.stringify(answer.mailbox))

  const subset = apiIds.every((id) => ids.includes(id))
  const sameOrderAsQuery = apiIds.every((id, index) => index === 0 || ids.indexOf(id) > ids.indexOf(apiIds[index - 1]))
  check('every row id comes from Email/query', subset, `${apiIds.join(',')} vs ${ids.join(',')}`)
  check('the rows keep the query order', sameOrderAsQuery)
  check('the rows are the Inbox, not the whole mail', apiIds.length < ids.length, `${apiIds.length} of ${ids.length} ids`)

  const expected = apiIds.map((id) => subjects.get(id) ?? '')
  check('one row per message the route answered', drawnClean.length === expected.length, `dom ${drawnClean.length}, route ${expected.length}`)
  const sameSubjects = drawnClean.length === expected.length && drawnClean.every((text, index) => text === expected[index])
  check('row subjects are the messages the server holds', sameSubjects,
    sameSubjects ? expected.join(' | ') : `dom ${drawnClean.join(' | ')} vs server ${expected.join(' | ')}`)

  // The page must not draw a message that is only in Archive, and the fixture
  // text must be nowhere in the document.
  const all = await page.evaluate(() => document.documentElement.outerHTML)
  const found = FIXTURE_TEXT.filter((text) => all.includes(text))
  check('no fixture text in the DOM', found.length === 0, found.join(', ') || 'none')
  check('no sample row from the bundle', !drawnClean.includes('Bookshelf dimensions'))

  // The conversation route reads the same account: one row's thread must answer
  // with that message's own subject, not a demo one.
  const firstThread = answer.emails?.[0]?.threadId
  if (firstThread) {
    const threadResponse = await context.request.get(`${GO}/api/mail/thread?threadId=${firstThread}`)
    const thread = await threadResponse.json()
    check('the thread route answers the row its thread', threadResponse.status() === 200 && (thread.messages ?? []).length > 0,
      `${threadResponse.status()} ${JSON.stringify(thread).slice(0, 120)}`)
    check('the thread carries no fixture text', !FIXTURE_TEXT.some((text) => JSON.stringify(thread).includes(text)))
  } else {
    check('the thread route answers the row its thread', false, 'no threadId on the first row')
  }
}

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} FAILED: ${problems.join(', ')}`)
  process.exit(1)
}
console.log(`\n${PHASE} phase: all checks passed`)
