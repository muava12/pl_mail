// Appearance end-to-end check: the settings screen saves, a reload keeps the
// choice, and a second browser signing in as the same person gets it too.
//
//   node web/e2e/appearance.mjs
//
// Env:
//   GO_BASE       default http://127.0.0.1:18200  (the Go server under test)
//   GO_EMAIL      default appearance@plmail.test
//   GO_PASSWORD   default appearance-secret-1234 (MinPasswordLen or longer)
//
// The server paints data-theme, data-density and data-font-scale into index.html,
// so the proof is read off the served HTML: the browser has not run the bundle yet
// when those attributes are already right.
import { chromium } from 'playwright'

const BASE = process.env.GO_BASE ?? 'http://127.0.0.1:18200'
const EMAIL = process.env.GO_EMAIL ?? 'appearance@plmail.test'
const PASSWORD = process.env.GO_PASSWORD ?? 'appearance-secret-1234'

let failed = 0
const ok = (what) => console.log(`ok: ${what}`)
const fail = (what) => {
  failed += 1
  console.log(`FAIL: ${what}`)
}

/** signIn leaves a session cookie in this context: setup on a fresh install, login after it. */
async function signIn(context) {
  const setup = await context.request.post(`${BASE}/api/auth/setup`, {
    data: {
      email: EMAIL,
      password: PASSWORD,
      nameFirst: 'Appearance',
      nameLast: 'Check',
      imapHost: 'imap.example.test',
      imapPort: 993,
      imapUser: EMAIL,
      imapPassword: 'unused',
    },
  })
  if (setup.status() === 200) return 'setup'
  const login = await context.request.post(`${BASE}/api/auth/login`, {
    data: { email: EMAIL, password: PASSWORD },
  })
  if (login.status() !== 200) {
    throw new Error(`sign in failed: setup ${setup.status()}, login ${login.status()} ${await login.text()}`)
  }
  return 'login'
}

const browser = await chromium.launch()

// --- one person, first browser -------------------------------------------------
const first = await browser.newContext({ viewport: { width: 1280, height: 800 } })
console.log(`signed in by ${await signIn(first)}`)

// Start from a known state, so a second run of this script changes something.
const reset = await first.request.put(`${BASE}/api/appearance`, {
  data: { theme: 'default', density: 'comfortable', fontScale: 1 },
})
if (reset.status() !== 200) fail(`could not reset the appearance: ${reset.status()} ${await reset.text()}`)

const page = await first.newPage()
const served = []
page.on('response', async (response) => {
  if (response.request().resourceType() === 'document') {
    served.push({ url: response.url(), html: await response.text() })
  }
})

await page.goto(`${BASE}/settings/appearance`, { waitUntil: 'networkidle' })
if (await page.getByRole('heading', { name: 'Appearance' }).count()) {
  ok('the settings page carries the appearance section')
} else {
  fail('no Appearance section on /settings')
}

const before = served.at(-1)
const beforeTheme = /data-theme="([^"]+)"/.exec(before?.html ?? '')?.[1]
console.log(`served /settings/appearance with data-theme=${beforeTheme} before any script ran`)

// Change all three, one click each: the screen has no save button.
const put = page.waitForResponse(
  (r) => r.url().endsWith('/api/appearance') && r.request().method() === 'PUT' && r.status() === 200,
)
await page.getByRole('radio', { name: 'Dark' }).check()
await put
ok('choosing Dark saved 200')

const putDensity = page.waitForResponse(
  (r) => r.url().endsWith('/api/appearance') && r.request().method() === 'PUT' && r.status() === 200,
)
await page.getByRole('radio', { name: 'Compact' }).check()
await putDensity

const putScale = page.waitForResponse(
  (r) => r.url().endsWith('/api/appearance') && r.request().method() === 'PUT' && r.status() === 200,
)
await page.getByRole('radio', { name: 'Large', exact: true }).check()
await putScale
ok('choosing Compact and Large saved 200')

const painted = await page.evaluate(() => ({
  theme: document.documentElement.dataset.theme,
  density: document.documentElement.dataset.density,
  fontScale: document.documentElement.dataset.fontScale,
}))
if (painted.theme === 'dark' && painted.density === 'compact' && painted.fontScale === '1.125') {
  ok(`the page paints ${JSON.stringify(painted)} without a reload`)
} else {
  fail(`after the click the page paints ${JSON.stringify(painted)}`)
}

// --- the same browser after a reload ------------------------------------------
await page.reload({ waitUntil: 'networkidle' })
const reloaded = served.at(-1)
const reloadedHtml = reloaded?.html ?? ''
for (const want of ['data-theme="dark"', 'data-density="compact"', 'data-font-scale="1.125"']) {
  if (reloadedHtml.includes(want)) {
    ok(`a reload is served with ${want}`)
  } else {
    fail(`the reloaded page is missing ${want}`)
  }
}
if (await page.getByRole('radio', { name: 'Dark' }).isChecked()) {
  ok('the reloaded screen shows Dark as the chosen theme')
} else {
  fail('the reloaded screen does not show Dark as chosen')
}

// --- a second browser, same person -------------------------------------------
const second = await browser.newContext({ viewport: { width: 390, height: 844 } })
await signIn(second)
const phone = await second.newPage()
await phone.goto(`${BASE}/settings/appearance`, { waitUntil: 'networkidle' })
const onPhone = await phone.evaluate(() => document.documentElement.dataset.theme)
if (onPhone === 'dark') {
  ok('a fresh browser signing in as the same person paints the stored theme')
} else {
  fail(`a fresh browser painted ${onPhone}, want dark: the setting is not per user`)
}

await browser.close()

if (failed > 0) {
  console.log(`\nAPPEARANCE CHECK FAILED (${failed})`)
  process.exit(1)
}
console.log('\nAPPEARANCE CHECK PASSED')
