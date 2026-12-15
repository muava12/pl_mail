// Browser proof for the form-label convention (#210): a required field carries no
// marker, an optional one says "optional", in that case and in that place.
//
//   node web/e2e/form-labels.mjs
//
// Three different forms, because the point of the rule is that it is the same on
// every screen, not that one screen got it right: the Add account form (the widest,
// and the one the asterisk used to live in), the signature (one optional field and
// nothing else) and the filters (one required field, five optional ones).
//
// What it asserts, on the DOM and not on a screenshot:
//   1. no label anywhere on those three screens carries an asterisk;
//   2. every field's text goes through the shared `.field-label`, and the word
//      beside it is exactly "optional", rendered small;
//   3. the required fields of each screen carry no marker at all, and the optional
//      ones carry it — the lists are the inventory of issue #210.
//
// Env:
//   GO_BASE         default http://127.0.0.1:8099
//   LOGIN_EMAIL     default form-labels-owner@plmail.test
//   LOGIN_PASSWORD  default form-labels-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'form-labels-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'form-labels-password-1'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const thrown = []
const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 1000 } })
const page = await context.newPage()
page.on('pageerror', (error) => {
  thrown.push(String(error))
  console.log('  [pageerror]', String(error).slice(0, 200))
})

/**
 * Every field of the screen, as the page draws it: the label's own text, the marker
 * beside it, the marker's size, and whether an asterisk crept in.
 */
function fields() {
  return page.evaluate(() =>
    [...document.querySelectorAll('label.auth-field, label.composer-field, label.cal-field')].map(
      (label) => {
        const shared = label.querySelector(':scope > .field-label')
        const marker = label.querySelector(':scope > .field-label > .field-optional')
        const text = shared ? shared.cloneNode(true) : null
        if (text) {
          text.querySelectorAll('.field-optional').forEach((node) => node.remove())
        }
        return {
          text: (text ? text.textContent : label.textContent).replace(/\s+/g, ' ').trim(),
          marker: marker ? marker.textContent.trim() : '',
          markerSize: marker ? getComputedStyle(marker).fontSize : '',
          shared: shared !== null,
          asterisk: (label.textContent ?? '').includes('*'),
        }
      },
    ),
  )
}

/** The field named `text`, or undefined when the screen does not draw it. */
function field(all, text) {
  return all.find((entry) => entry.text === text)
}

/** Asserts the state of one field: marked or not, and never with an asterisk. */
function expect(all, screen, text, marked) {
  const found = field(all, text)
  if (found === undefined) {
    check(`${screen}: "${text}" is drawn`, false, 'no such field')
    return
  }
  check(
    `${screen}: "${text}" ${marked ? 'says optional' : 'carries no marker'}`,
    marked ? found.marker === 'optional' : found.marker === '',
    found.marker === '' ? 'nothing' : found.marker,
  )
  check(`${screen}: "${text}" has no asterisk`, !found.asterisk)
}

// ── Sign in ─────────────────────────────────────────────────────────────────
await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('form.auth-form input[name="email"], button.avatar', { timeout: 20000 })
if ((await page.locator('form.auth-form input[name="email"]').count()) > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
await page.waitForSelector('button.avatar', { timeout: 20000 })

// ── 1. The Add account form, the widest one ─────────────────────────────────
await page.goto(`${GO}/settings/accounts`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('#accounts-head', { timeout: 20000 })
await page.getByRole('button', { name: 'Add account' }).click()
await page.waitForSelector('#account-panel-password [name="imapHost"]', { timeout: 10000 })
// The two sending fields are drawn only after this offer is taken up, which is how
// a person meets them: the screen keeps one line until somebody needs two.
await page.getByRole('button', { name: 'Use a different username or password for sending' }).click()
await page.waitForSelector('#account-panel-password [name="smtpUsername"]', { timeout: 10000 })

let all = await fields()
check('accounts: the form draws its fields', all.length >= 14, `${all.length} fields`)
for (const text of ['Email address', 'Username', 'Host', 'SMTP host']) {
  expect(all, 'accounts', text, false)
}
for (const text of [
  'Label',
  'Port',
  'Encryption',
  'Password',
  'SMTP port',
  'SMTP encryption',
  'Sending username',
  'Sending password',
  'Does Gmail also receive this account\'s mail?',
]) {
  expect(all, 'accounts', text, true)
}
check(
  'accounts: no label on the screen carries an asterisk',
  all.every((entry) => !entry.asterisk),
  all.filter((entry) => entry.asterisk).map((entry) => entry.text).join(', '),
)
check('accounts: every label goes through the shared component', all.every((entry) => entry.shared))
const sized = all.filter((entry) => entry.marker === 'optional')
check(
  'accounts: the marker is small',
  sized.length > 0 && sized.every((entry) => entry.markerSize === '11px'),
  sized.map((entry) => entry.markerSize).join(', '),
)

// ── 2. The signature: one field, and it may be skipped ─────────────────────
await page.goto(`${GO}/settings/signature`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="signature-text"]', { timeout: 20000 })
all = await fields()
check('signature: the form draws its field', all.length >= 1, `${all.length} fields`)
expect(all, 'signature', 'Sign-off', true)
check(
  'signature: no label on the screen carries an asterisk',
  all.every((entry) => !entry.asterisk),
)

// ── 3. The filters: one required field beside five optional ones ───────────
await page.goto(`${GO}/settings/filters`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="filter-name"]', { timeout: 20000 })
all = await fields()
check('filters: the form draws its fields', all.length >= 6, `${all.length} fields`)
expect(all, 'filters', 'Name', false)
for (const text of ['Sender contains', 'Subject contains', 'Attachments', 'Move to', 'Add label']) {
  expect(all, 'filters', text, true)
}
check(
  'filters: no label on the screen carries an asterisk',
  all.every((entry) => !entry.asterisk),
)

check('the three screens painted without a throw', thrown.length === 0, thrown[0]?.slice(0, 160))

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exitCode = 1
} else {
  console.log('\nthree forms: no asterisk on a required field, "optional" on every optional one')
}
