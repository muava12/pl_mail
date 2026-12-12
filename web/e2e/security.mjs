// Browser proof for Settings → Security (#121).
//
//   node web/e2e/security.mjs
//
// PR #125 left this page as a Coming soon placeholder and #126 built the routes
// behind it. This walks the page a person actually gets: the placeholder is gone,
// the real screen is drawn at /settings/security, a whole enrolment runs end to
// end, and the ten recovery codes are shown once and then are gone.
//
// What it asserts:
//   1. /settings/security draws the Security screen, and no Coming soon page for
//      it survives anywhere on the page;
//   2. the screen says what it knows: a fresh load cannot read the setting, so it
//      does not claim the factor is off;
//   3. Begin answers a QR image and the key to type, both from the server;
//   4. a six-digit code computed from that key confirms the enrolment, and exactly
//      ten recovery codes appear under the once-only sentence;
//   5. dismissing the codes removes them from the page, and no reload brings them
//      back — the state is `on` for this visit and the codes are gone;
//   6. the disable panel asks for a current code and says why its button cannot
//      work yet.
//
// Env:
//   GO_BASE      default http://127.0.0.1:18200
//   SEC_EMAIL    default security-owner@plmail.test
//   SEC_PASSWORD default security-password-1
//
// The account it makes is fresh, so run it against a stack whose database has no
// users; setup answers 409 otherwise and the script says so.
import { createHmac } from 'node:crypto'

import { chromium } from 'playwright'

const BASE = process.env.GO_BASE ?? 'http://127.0.0.1:18200'
const EMAIL = process.env.SEC_EMAIL ?? 'security-owner@plmail.test'
const PASSWORD = process.env.SEC_PASSWORD ?? 'security-password-1'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

/** Base32 without padding, the alphabet an authenticator key uses. */
function base32(input) {
  const alphabet = 'ABCDEFGHIJKLMNOPQRSTUVWXYZ234567'
  const clean = input.toUpperCase().replace(/[^A-Z2-7]/g, '')
  let bits = 0
  let value = 0
  const out = []
  for (const char of clean) {
    value = (value << 5) | alphabet.indexOf(char)
    bits += 5
    if (bits >= 8) {
      out.push((value >>> (bits - 8)) & 0xff)
      bits -= 8
    }
  }
  return Buffer.from(out)
}

/** RFC 6238, SHA-1, six digits, thirty seconds: what the server checks. */
function totp(secret, period = 30, digits = 6) {
  const counter = Math.floor(Date.now() / 1000 / period)
  const message = Buffer.alloc(8)
  message.writeBigUInt64BE(BigInt(counter))
  const digest = createHmac('sha1', base32(secret)).update(message).digest()
  const offset = digest[digest.length - 1] & 0x0f
  const value = digest.readUInt32BE(offset) & 0x7fffffff
  return String(value % 10 ** digits).padStart(digits, '0')
}

const thrown = []
const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })
const page = await context.newPage()
page.on('pageerror', (error) => {
  thrown.push(String(error))
  console.log('  [pageerror]', String(error).slice(0, 200))
})

// A fresh owner, through the route the first-run form posts to. The cookie lands
// in this browser context, so the page below is a signed-in session.
const setup = await context.request.post(`${BASE}/api/auth/setup`, {
  data: {
    email: EMAIL,
    password: PASSWORD,
    nameFirst: 'Security',
    nameLast: 'Owner',
    imapHost: 'imap.example.test',
    imapPort: 993,
    imapUser: EMAIL,
    imapPassword: 'not-used-by-this-test',
  },
})
check('a fresh account was made', setup.ok(), `${setup.status()}`)
if (!setup.ok()) {
  console.log(await setup.text())
  await browser.close()
  process.exit(1)
}

// 1. The placeholder is gone and the real screen is drawn.
await page.goto(`${BASE}/settings/security`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="security-screen"]', { timeout: 20000 })

check('the Security screen is drawn', (await page.locator('[data-testid="security-screen"]').count()) === 1)
check(
  'the Coming soon page for Security is gone',
  (await page.locator('[data-coming-soon="security"]').count()) === 0,
)
check('nothing threw while the screen painted', thrown.length === 0, thrown[0])
check(
  'the tree marks Security as the open page',
  (await page.locator('a.settings-page.current').innerText()) === 'Security',
)

// A neighbouring placeholder is untouched: this change edited one page.
await page.goto(`${BASE}/settings/profile`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-coming-soon="profile"]', { timeout: 20000 })
check('another page keeps its placeholder', (await page.locator('[data-coming-soon="profile"]').count()) === 1)

// 2. What the screen knows on a fresh load.
await page.goto(`${BASE}/settings/security`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="two-factor-status"]', { timeout: 20000 })
const status = await page.locator('[data-testid="two-factor-status"]').innerText()
check('the status says it cannot read the setting', status.includes('not known here'), status.split('\n')[0])
check(
  'the status does not claim the factor is off',
  !/\boff\b/i.test(status.replace(/cannot read/gi, '')),
  status.split('\n')[0],
)

// 3. Begin answers the QR and the key.
await page.locator('[data-testid="two-factor-begin"]').click()
await page.waitForSelector('[data-testid="two-factor-qr"]', { timeout: 20000 })

const qr = await page.locator('[data-testid="two-factor-qr"]').getAttribute('src')
check(
  'the QR is a PNG data URI from the server',
  (qr ?? '').startsWith('data:image/png;base64,'),
  (qr ?? '').slice(0, 24),
)

await page.locator('.two-factor-key summary').click()
const secret = (await page.locator('[data-testid="two-factor-secret"]').innerText()).trim()
check('the key to type is shown, and is base32', /^[A-Z2-7]{16,}$/.test(secret), `${secret.length} characters`)

// 4. A real code confirms, and the ten codes appear once.
const code = totp(secret)
await page.locator('[data-testid="two-factor-code"]').fill(code)
await page.locator('[data-testid="two-factor-confirm"]').click()
await page.waitForSelector('[data-testid="two-factor-codes"]', { timeout: 20000 })

const codes = await page.locator('[data-testid="two-factor-codes"] code').allInnerTexts()
check('ten recovery codes are on screen', codes.length === 10, `${codes.length}`)
check('the codes are distinct', new Set(codes).size === 10)
check(
  'the once-only sentence is what the panel says',
  (await page.locator('[data-testid="two-factor-codes"] .secret-head').innerText()).includes('only copy'),
)
check('the codes have a copy button', (await page.locator('[data-testid="two-factor-copy"]').count()) === 1)

const afterConfirm = await page.locator('[data-testid="two-factor-status"]').innerText()
check(
  'the status says the factor is on, for this visit',
  /on/i.test(afterConfirm.split('\n')[0]),
  afterConfirm.split('\n')[0],
)

// 6. The disable panel asks for a code and says it cannot work yet.
check(
  'the disable panel asks for a current code',
  (await page.locator('[data-testid="two-factor-disable-code"]').count()) === 1,
)
check(
  'the disable button is off, not a submit that fails',
  await page.locator('[data-testid="two-factor-disable"]').isDisabled(),
)

// 5. The codes go when the person says so, and a reload does not bring them back.
await page.locator('[data-testid="two-factor-codes-done"]').click()
await page.waitForSelector('[data-testid="two-factor-codes"]', { state: 'detached', timeout: 5000 })
check(
  'dismissing removes the codes from the page',
  (await page.locator('[data-testid="two-factor-codes"]').count()) === 0,
)

await page.reload({ waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="security-screen"]', { timeout: 20000 })
check('a reload does not show the codes again', (await page.locator('[data-testid="two-factor-codes"]').count()) === 0)
check(
  'a reload does not claim the factor is off',
  (await page.locator('[data-testid="two-factor-status"]').innerText()).includes('not known here'),
)
check('nothing threw across the whole run', thrown.length === 0, thrown[0])

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join('; ')}`)
  process.exit(1)
}
console.log('\nSECURITY PASS')
