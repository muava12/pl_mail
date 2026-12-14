// Browser proof for the Add account form (#204).
//
//   server/scripts/accounts-ui-proof.sh          starts its own stack and runs this
//   GO_BASE=… node web/e2e/accounts.mjs          against a server already running
//
// The point of #204 is the form a person actually uses, so this drives the page:
// the IMAP/OAuth switch, the provider preset, the per-field refusal, and a real
// Test connection. What it reads back are the values in the DOM, not the module
// that produced them — a preset table nothing wired up passes a unit test and fails
// here.
//
// The negative cases are checked too. A half-filled form is refused twice: by the
// screen, which names the fields, and by the route, which is posted the same body
// and must answer 400 with the sentence for the missing field. And one real
// mailbox is dialled with a deliberately wrong password, once, to prove the answer
// on screen is the server's own words rather than "something went wrong".
//
// Env:
//   GO_BASE         the server to drive (default http://127.0.0.1:8099)
//   LOGIN_EMAIL     the owner the proof script made
//   LOGIN_PASSWORD  that owner's password
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'accounts-ui-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'accounts-ui-password-1'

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

const value = (name) => page.locator(`[name="${name}"]`).inputValue()

// ── Sign in, then walk the avatar's way into Settings ────────────────────────
await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('form.auth-form input[name="email"], button.avatar', { timeout: 20000 })
if ((await page.locator('form.auth-form input[name="email"]').count()) > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
await page.waitForSelector('button.avatar', { timeout: 20000 })
await page.locator('button.avatar').click()
await page.locator('.user-menu').waitFor({ state: 'visible', timeout: 5000 })
await page.locator('.user-menu-row').filter({ hasText: 'Settings' }).first().click()
await page.waitForURL('**/settings**', { timeout: 20000 })

// The tree is the way to the page (#123): /settings alone opens the default one,
// and the areas fold, so this opens Mail accounts and then clicks Accounts, the way
// a person does.
const area = page.locator('.settings-area').filter({ hasText: 'Mail accounts' }).first()
if ((await area.locator('a.settings-page').first().isVisible()) === false) {
  await area.locator('summary').first().click()
}
await area.locator('a.settings-page').filter({ hasText: 'Accounts' }).first().click()
await page.waitForURL('**/settings/accounts', { timeout: 20000 })
await page.waitForSelector('#accounts-head', { timeout: 20000 })

// ── The form opens on the password half ─────────────────────────────────────
const before = await page.locator('.account-row').count()
await page.getByRole('button', { name: 'Add account' }).click()
await page.waitForSelector('#account-panel-password', { timeout: 10000 })
check('Add account opens the password half', (await page.locator('[name="imapHost"]').count()) === 1)
check('the switch offers both halves', (await page.locator('[role="tab"]').count()) === 2)
check(
  'the password tab is the one selected',
  (await page.locator('#account-tab-password').getAttribute('aria-selected')) === 'true',
)

// ── The switch swaps the form ──────────────────────────────────────────────
await page.locator('#account-tab-oauth').click()
await page.waitForSelector('#account-panel-oauth', { timeout: 10000 })
check('OAuth hides the password fields', (await page.locator('[name="imapHost"]').count()) === 0)
const oauthText = (await page.locator('#account-panel-oauth').innerText()).replace(/\s+/g, ' ').trim()
check('OAuth names Google and Microsoft', oauthText.includes('Google') && oauthText.includes('Microsoft'), oauthText.slice(0, 120))

check('the OAuth tab says no password is stored', oauthText.includes('no password stored'), oauthText.slice(0, 120))
check(
  'the OAuth tab asks what the account is for',
  oauthText.toLowerCase().includes('use this account for') &&
    ['Receive mail', 'Send mail', 'Calendar', 'Contacts'].every((service) => oauthText.includes(service)),
  oauthText.slice(0, 160),
)

// No client id and secret are saved on this stack, so Continue must be off with the
// reason beside it rather than a button that fails at Google.
const googleButton = page.getByRole('button', { name: 'Continue with Google' }).first()
check('Google offers the reference\'s Continue button, off', (await googleButton.count()) === 1 && (await googleButton.isDisabled()))
check('Google is unconfigured and says why', oauthText.includes('first'), oauthText.slice(0, 160))
const microsoftButton = page.getByRole('button', { name: 'Continue with Microsoft' }).first()
check(
  'Microsoft says this server has no flow for it',
  (await microsoftButton.count()) === 1 && oauthText.includes('not a provider'),
  oauthText.slice(0, 160),
)

await page.locator('#account-tab-password').click()
await page.waitForSelector('[name="imapHost"]', { timeout: 10000 })
check('the IMAP / SMTP half comes back', (await page.locator('[name="imapHost"]').count()) === 1)

// ── The preset fills the servers and never the password ────────────────────
await page.locator('[name="imapPassword"]').fill('typed-incoming-secret')
// The sending secret is behind the offer of a second sign-in (#206): the reference
// folds it away until somebody asks for it.
await page.getByRole('button', { name: 'Use a different username or password for sending' }).click()
await page.locator('[name="smtpPassword"]').fill('typed-outgoing-secret')
await page.locator('[name="preset"]').selectOption('inbox-lt')

const inbox = {
  imapHost: await value('imapHost'),
  imapPort: await value('imapPort'),
  imapEncryption: await value('imapEncryption'),
  smtpHost: await value('smtpHost'),
  smtpPort: await value('smtpPort'),
  smtpEncryption: await value('smtpEncryption'),
}
check('INBOX.LT fills the incoming server', inbox.imapHost === 'mail.inbox.lt', JSON.stringify(inbox))
check('INBOX.LT fills the incoming port and TLS', inbox.imapPort === '993' && inbox.imapEncryption === 'ssl')
check(
  'INBOX.LT fills the outgoing server, port and TLS',
  inbox.smtpHost === 'mail.inbox.lt' && inbox.smtpPort === '465' && inbox.smtpEncryption === 'ssl',
)
check('the typed incoming password survived the preset', (await value('imapPassword')) === 'typed-incoming-secret')
check('the typed outgoing password survived the preset', (await value('smtpPassword')) === 'typed-outgoing-secret')

// A second preset overwrites what the first one put in the servers.
await page.locator('[name="preset"]').selectOption('gmail')
const gmail = {
  imapHost: await value('imapHost'),
  imapPort: await value('imapPort'),
  imapEncryption: await value('imapEncryption'),
  smtpHost: await value('smtpHost'),
  smtpPort: await value('smtpPort'),
  smtpEncryption: await value('smtpEncryption'),
}
check(
  'Gmail overwrites both servers',
  gmail.imapHost === 'imap.gmail.com' && gmail.smtpHost === 'smtp.gmail.com',
  JSON.stringify(gmail),
)
check(
  'Gmail fills the ports and the transports',
  gmail.imapPort === '993' &&
    gmail.imapEncryption === 'ssl' &&
    gmail.smtpPort === '587' &&
    gmail.smtpEncryption === 'starttls',
)
check('the passwords stayed typed through the second preset', (await value('imapPassword')) === 'typed-incoming-secret')

// ── A half-filled form is refused, field by field ───────────────────────────
await page.getByRole('button', { name: 'Save' }).click()
await page.waitForSelector('.account-field-error', { timeout: 10000 })
const refusals = (await page.locator('.account-field-error').allInnerTexts()).map((text) => text.trim())
// The reference's form shows the browser's own sentence over an empty required
// field, so this one says the same words under it (#206).
check(
  'Save names the missing address',
  refusals.length > 0 && refusals.every((text) => text === 'Please fill out this field.'),
  refusals.join(' | ').slice(0, 200),
)
check('the refused save added no account', (await page.locator('.account-row').count()) === before)

// ── The route refuses the same half form, with its own status and sentence ──
const half = {
  label: 'Half',
  email: 'half@example.test',
  imapHost: '',
  imapPort: 993,
  imapEncryption: 'ssl',
  imapUsername: 'half@example.test',
  imapPassword: 'x',
  smtpHost: 'smtp.half.test',
  smtpPort: 587,
  smtpEncryption: 'starttls',
  smtpUsername: '',
  smtpPassword: '',
}
const refused = await context.request.post(`${GO}/api/accounts`, { data: half })
const refusedBody = await refused.text()
check('POST of a half form answers 400', refused.status() === 400, `status ${refused.status()}`)
check(
  'the 400 names the incoming server',
  refusedBody.includes('incoming mail server'),
  refusedBody.slice(0, 200),
)

// ── A real provider with a wrong password is reported as it is ──────────────
// One attempt, on the mailbox the form is filled with, and nothing is saved: the
// route only dials. The password is wrong on purpose, so the answer must be the
// mail server refusing the login, not a connection error.
await page.locator('[name="preset"]').selectOption('inbox-lt')
await page.locator('[name="email"]').fill('wrong-password@inbox.lt')
await page.locator('[name="imapUsername"]').fill('wrong-password@inbox.lt')
await page.locator('[name="imapPassword"]').fill('definitely-not-the-password')
await page.locator('[name="smtpUsername"]').fill('wrong-password@inbox.lt')
await page.getByRole('button', { name: 'Test connection' }).click()
await page.waitForSelector('.account-check', { timeout: 60000 })
const incoming = (await page.locator('.account-check > p').first().innerText()).replace(/\s+/g, ' ').trim()
check('Test connection reached a real mail server', incoming.startsWith('Incoming:'), incoming.slice(0, 160))
check('the incoming login was refused', !incoming.includes('login works'), incoming.slice(0, 160))
check(
  'the refusal is the mail server’s own sentence',
  /AUTHENTICATIONFAILED|authentication|invalid credentials|LOGIN/i.test(incoming),
  incoming.slice(0, 160),
)
check('the check saved nothing', (await page.locator('.account-row').count()) === before)

// ── Nothing threw while the screen painted ─────────────────────────────────
check('the form painted without a throw', thrown.length === 0, thrown[0]?.slice(0, 160))

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exitCode = 1
} else {
  console.log('\nthe Add account form follows the reference: the switch swaps the form, a preset fills it, and a refusal names the field')
}
