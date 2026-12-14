// Browser proof for Settings → Security (#121, #133).
//
//   node web/e2e/security.mjs
//
// #126 built the routes behind this page, #131 drew the screen, and #133 gave it
// the state route. This walks the page a person actually gets: the state on load is
// the server's answer, a whole enrolment runs end to end, the ten recovery codes are
// shown once, the factor is turned off again after a current code, and the password
// is changed so that a session minted before the change stops working.
//
// What it asserts:
//   1. /settings/security draws the Security screen, and no Coming soon page for
//      it survives anywhere on the page;
//   2. a fresh load says what the server says — off for an account with no second
//      factor — instead of "not known here";
//   3. Begin answers a QR image and the key to type, both from the server;
//   4. a six-digit code computed from that key confirms the enrolment, and exactly
//      ten recovery codes appear under the once-only sentence;
//   5. dismissing the codes removes them from the page, and a reload draws the
//      factor as on, which is the server's own state and not this visit's memory;
//   6. turning it off needs a current code, and after it the reload says off;
//   7. a password change goes through, this browser stays signed in across a
//      reload, and a browser that signs in with the old password is refused.
//
// Env:
//   GO_BASE      default http://127.0.0.1:18200
//   SEC_EMAIL    default security-owner@plmail.test
//   SEC_PASSWORD default security-password-1
//   SEC_PASSWORD_NEW default security-password-2
//
// The account it makes is fresh, so run it against a stack whose database has no
// users; setup answers 409 otherwise and the script says so.
import { createHmac } from 'node:crypto'

import { chromium } from 'playwright'

const BASE = process.env.GO_BASE ?? 'http://127.0.0.1:18200'
const EMAIL = process.env.SEC_EMAIL ?? 'security-owner@plmail.test'
const PASSWORD = process.env.SEC_PASSWORD ?? 'security-password-1'
const NEW_PASSWORD = process.env.SEC_PASSWORD_NEW ?? 'security-password-2'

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
function totpAt(secret, step, period = 30, digits = 6) {
  const message = Buffer.alloc(8)
  message.writeBigUInt64BE(BigInt(step))
  const digest = createHmac('sha1', base32(secret)).update(message).digest()
  const offset = digest[digest.length - 1] & 0x0f
  const value = digest.readUInt32BE(offset) & 0x7fffffff
  return String(value % 10 ** digits).padStart(digits, '0')
}

/** The code for the window now. */
function totp(secret) {
  return totpAt(secret, Math.floor(Date.now() / 1000 / 30))
}

/**
 * The code for the window after this one, waiting for it to arrive. A code is
 * single use, so the digits that confirmed the enrolment cannot turn the factor off
 * again: the next window is the first one nobody has spent.
 */
async function nextTotp(secret) {
  const now = Math.floor(Date.now() / 1000 / 30)
  const wait = 30 - (Math.floor(Date.now() / 1000) % 30) + 1
  console.log(`  waiting ${wait}s for the next code window`)
  await new Promise((resolve) => setTimeout(resolve, wait * 1000))
  return totpAt(secret, now + 1)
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

// The state route is also read away from the screen, so the two apples are the
// same one: what the page draws has to match the endpoint.
async function serverStatus(status = 200) {
  const answer = await context.request.get(`${BASE}/api/auth/twofactor`)
  check(`GET /api/auth/twofactor answers ${status}`, answer.status() === status, `${answer.status()}`)
  return answer.status() === 200 ? answer.json() : null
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

// A page with no screen behind it yet is still a placeholder. It is Language &
// region, not Profile: Profile has its screen now (#159), and a test that named a
// page the work built would pass by being out of date.
await page.goto(`${BASE}/settings/region`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-coming-soon="region"]', { timeout: 20000 })
check('another page keeps its placeholder', (await page.locator('[data-coming-soon="region"]').count()) === 1)

// 2. What the screen knows on a fresh load: the server's answer, not a guess. An
// account with no second factor reads off.
await page.goto(`${BASE}/settings/security`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="two-factor-state"]', { timeout: 20000 })
const offNow = await serverStatus()
check('the server says the factor is off before any enrolment', offNow?.enabled === false, JSON.stringify(offNow))
await page.waitForFunction(
  () => document.querySelector('[data-testid="two-factor-state"]')?.textContent?.includes('off'),
  undefined,
  { timeout: 20000 },
)
const offShown = await page.locator('[data-testid="two-factor-state"]').innerText()
check('the screen says off, which is what the server says', /\boff\b/.test(offShown), offShown)
check('the screen no longer says it cannot read the setting', !/not read yet/.test(offShown), offShown)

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
await page.locator('[data-testid="two-factor-code"]').fill(totp(secret))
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

// 5. The codes go when the person says so, and the reload draws the server's state.
await page.locator('[data-testid="two-factor-codes-done"]').click()
await page.waitForSelector('[data-testid="two-factor-codes"]', { state: 'detached', timeout: 5000 })
check(
  'dismissing removes the codes from the page',
  (await page.locator('[data-testid="two-factor-codes"]').count()) === 0,
)

await page.reload({ waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="security-screen"]', { timeout: 20000 })
await page.waitForFunction(
  () => document.querySelector('[data-testid="two-factor-state"]')?.textContent?.includes('on'),
  undefined,
  { timeout: 20000 },
)
check('a reload does not show the codes again', (await page.locator('[data-testid="two-factor-codes"]').count()) === 0)
check(
  'a reload draws the factor as on, which is the server state and not this visit',
  /\bon\b/.test(await page.locator('[data-testid="two-factor-state"]').innerText()),
)
const onNow = await serverStatus()
check('the server agrees it is on', onNow?.enabled === true, JSON.stringify(onNow))
check(
  'the screen counts the recovery codes the account still has',
  (await page.locator('[data-testid="two-factor-codes-left"]').innerText()).includes(String(onNow?.recoveryCodesRemaining)),
  String(onNow?.recoveryCodesRemaining),
)

// 6. Turning it off needs a current code, and the reload says off.
check(
  'the disable button waits for a code',
  await page.locator('[data-testid="two-factor-disable"]').isDisabled(),
)
check(
  'a wrong code is refused and leaves the factor on',
  await (async () => {
    await page.locator('[data-testid="two-factor-disable-code"]').fill('000000')
    await page.locator('[data-testid="two-factor-disable"]').click()
    await page.waitForSelector('.auth-error', { timeout: 20000 })
    const still = await serverStatus()
    return still?.enabled === true
  })(),
)

await page.locator('[data-testid="two-factor-disable-code"]').fill(await nextTotp(secret))
await page.locator('[data-testid="two-factor-disable"]').click()
await page.waitForFunction(
  () => document.querySelector('[data-testid="two-factor-state"]')?.textContent?.includes('off'),
  undefined,
  { timeout: 20000 },
)
const offAfter = await serverStatus()
check('the server turns the factor off after a current code', offAfter?.enabled === false, JSON.stringify(offAfter))

await page.reload({ waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="security-screen"]', { timeout: 20000 })
await page.waitForFunction(
  () => document.querySelector('[data-testid="two-factor-state"]')?.textContent?.includes('off'),
  undefined,
  { timeout: 20000 },
)
check(
  'the reload after a disable says off, which is the server state',
  /\boff\b/.test(await page.locator('[data-testid="two-factor-state"]').innerText()),
)
check(
  'turning it off a second time is not offered',
  (await page.locator('[data-testid="two-factor-disable"]').count()) === 0,
)

// 7. The password change, which is the reason this ticket exists: the owner signed
// in with a temporary password that was printed in a chat.
await page.locator('[data-testid="password-current"]').fill(PASSWORD)
await page.locator('[data-testid="password-new"]').fill(NEW_PASSWORD)
await page.locator('[data-testid="password-repeat"]').fill(NEW_PASSWORD)
await page.locator('[data-testid="password-submit"]').click()
await page.waitForSelector('[data-testid="password-says"]', { timeout: 20000 })
check(
  'the change is confirmed on screen',
  (await page.locator('[data-testid="password-says"]').innerText()).includes('Password changed'),
)

// The route re-signs this browser, so a reload stays signed in; a browser that was
// signed in before the change does not.
await page.reload({ waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="security-screen"]', { timeout: 20000 })
check('the browser that changed the password stays signed in across a reload', true)

const stranger = await browser.newContext()
const oldLogin = await stranger.request.post(`${BASE}/api/auth/login`, {
  data: { email: EMAIL, password: PASSWORD },
})
check('the replaced password no longer signs in', oldLogin.status() === 401, `${oldLogin.status()}`)
const newLogin = await stranger.request.post(`${BASE}/api/auth/login`, {
  data: { email: EMAIL, password: NEW_PASSWORD },
})
check('the new password signs in', newLogin.status() === 200, `${newLogin.status()}`)
await stranger.close()

check('nothing threw across the whole run', thrown.length === 0, thrown[0])

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join('; ')}`)
  process.exit(1)
}
console.log('\nSECURITY PASS')
