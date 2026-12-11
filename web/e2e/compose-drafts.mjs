// The compose browser check: opens the dock, saves a draft through the server,
// reloads, reopens the draft, edits it, sends it and takes the send back.
//
//   PLMAIL_BASE=http://127.0.0.1:18250 node web/e2e/compose-drafts.mjs
//
// It drives the real bundle in Chromium, so a component that never mounts fails
// here and not in a type check. The session cookie is the only credential: the
// script signs in through the form the person uses.

import { chromium } from 'playwright'

const BASE = process.env.PLMAIL_BASE ?? 'http://127.0.0.1:18250'
const EMAIL = process.env.PLMAIL_E2E_EMAIL ?? 'compose@plmail.test'
const PASSWORD = process.env.PLMAIL_E2E_PASSWORD ?? 'compose-secret-1234'

let failed = 0
const check = (name, ok, detail = '') => {
  if (ok) {
    console.log(`ok: ${name}`)
  } else {
    failed += 1
    console.log(`FAIL: ${name}${detail ? ` — ${detail}` : ''}`)
  }
}

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })
const page = await context.newPage()

const pageErrors = []
page.on('pageerror', (error) => pageErrors.push(String(error)))
page.on('requestfailed', (request) => {
  if (request.url().includes('/api/')) pageErrors.push(`${request.method()} ${request.url()} failed`)
})

const json = (path, init) =>
  page.evaluate(
    async ([path, init]) => {
      const response = await fetch(path, init)
      const text = await response.text()
      return { status: response.status, body: text ? JSON.parse(text) : null }
    },
    [path, init],
  )

try {
  await page.goto(`${BASE}/`, { waitUntil: 'domcontentloaded' })

  // First run of this server: make the owner. Afterwards the same script signs
  // in, so it can be re-run against a database it already used.
  if (await page.locator('form input[name=nameFirst]').count()) {
    await page.locator('input[name=email]').fill(EMAIL)
    await page.locator('input[name=nameFirst]').fill('Compose')
    await page.locator('input[name=nameLast]').fill('Check')
    await page.locator('input[name=password]').fill(PASSWORD)
    await page.locator('input[name=imapHost]').fill('mail.example.test')
    await page.locator('input[name=imapUser]').fill(EMAIL)
    await page.locator('input[name=imapPassword]').fill('imap-secret')
    await page.locator('form button[type=submit]').click()
    check('first run: setup form created the owner', true)
  } else {
    await page.locator('input[name=email]').fill(EMAIL)
    await page.locator('input[name=password]').fill(PASSWORD)
    await page.locator('form button[type=submit]').click()
  }

  await page.getByTestId('compose-open').waitFor({ state: 'visible', timeout: 15000 })
  check('the mail list is signed in', true)

  // 1. Compose opens from the list, and saving writes a draft on the server.
  await page.getByTestId('compose-open').click()
  await page.getByTestId('composer').waitFor({ state: 'visible', timeout: 5000 })
  await page.getByTestId('compose-to').fill('priya@example.test')
  await page.getByTestId('compose-subject').fill('Quarterly numbers')
  await page.getByTestId('compose-body').fill('Here are the numbers you asked for.')
  await page.getByTestId('compose-save').click()
  await page.getByTestId('draft-saved').waitFor({ state: 'visible', timeout: 8000 })
  check('saving a draft answers "Draft saved"', true)

  const listed = await json('/api/drafts')
  const saved = listed.body?.drafts ?? []
  const first = saved.find((draft) => draft.subject === 'Quarterly numbers')
  check('the draft is listed in Drafts', Boolean(first), JSON.stringify(listed.body))
  check(
    'the draft carries its recipient and preview',
    first?.to?.[0]?.email === 'priya@example.test' && (first?.preview ?? '').includes('numbers you asked'),
    JSON.stringify(first),
  )

  // 2. It survives a reload: the row is the server's, not this page's memory.
  await page.reload({ waitUntil: 'domcontentloaded' })
  await page.getByTestId('compose-open').waitFor({ state: 'visible', timeout: 15000 })
  await page.goto(`${BASE}/drafts`, { waitUntil: 'domcontentloaded' })
  await page.getByTestId(`draft-${first?.id}`).waitFor({ state: 'visible', timeout: 10000 })
  check('the draft survives a page reload', true)

  await page.getByTestId(`draft-${first?.id}`).click()
  await page.getByTestId('composer').waitFor({ state: 'visible', timeout: 5000 })
  const reopened = await page.getByTestId('compose-body').inputValue()
  check(
    'reopening the draft shows the saved body',
    reopened === 'Here are the numbers you asked for.',
    JSON.stringify(reopened),
  )

  // 3. Editing writes the new text back to the same row.
  await page.getByTestId('compose-body').fill('Here are the numbers you asked for, revised.')
  await page.getByTestId('compose-subject').fill('Quarterly numbers, revised')
  await page.getByTestId('compose-save').click()
  await page.getByTestId('draft-saved').waitFor({ state: 'visible', timeout: 8000 })
  const reread = await json(`/api/drafts/${first?.id}`)
  check(
    'the edit is stored on the same draft',
    reread.body?.draft?.subject === 'Quarterly numbers, revised' &&
      reread.body?.draft?.body === 'Here are the numbers you asked for, revised.',
    JSON.stringify(reread.body),
  )

  // 4. Send opens a real window: the server holds a deadline, and undo cancels
  // the submission rather than hiding the banner.
  await page.getByTestId('compose-send').click()
  await page.getByTestId('undo-window').waitFor({ state: 'visible', timeout: 8000 })
  const seconds = Number(await page.getByTestId('undo-seconds').textContent())
  check('the undo window is shown before the message leaves', seconds >= 8 && seconds <= 10, `seconds=${seconds}`)

  await page.getByTestId('undo-send').click()
  await page.getByTestId('undo-cancelled').waitFor({ state: 'visible', timeout: 8000 })
  check('undo answers with a cancelled send', true)

  const again = await json(`/api/drafts/${first?.id}/send`, { method: 'DELETE' })
  check(
    'the server has nothing left to cancel, so the undo was real',
    again.status === 409,
    `status=${again.status} body=${JSON.stringify(again.body)}`,
  )

  check('no page errors', pageErrors.length === 0, pageErrors.join(' | '))
} catch (error) {
  failed += 1
  console.log(`FAIL: the check stopped — ${String(error).split('\n')[0]}`)
} finally {
  await browser.close()
}

if (failed > 0) {
  console.log(`\n${failed} check(s) failed`)
  process.exit(1)
}
console.log('\nall compose checks passed')
