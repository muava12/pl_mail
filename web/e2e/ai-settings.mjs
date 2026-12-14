// Browser proof for Settings → Assistant (#129).
//
//   node web/e2e/ai-settings.mjs
//
// PR #127 shipped the AI card and its routes and wired neither, so the page
// under Settings → Assistant said "Coming soon" and no request could reach the
// feature. This walks the page a person actually opens and checks that:
//
//   1. `/settings/ai` paints the AI card, not the placeholder, so the "Coming
//      soon" marker is gone for this page;
//   2. the card has its fields: a row per feature with its switch, and the
//      sentence that says why a feature cannot run;
//   3. the endpoint form is absent for a signed-in person who is not the
//      operator, because the write route refuses them (403) and a form that can
//      only answer 403 is a form that lies;
//   4. nothing threw while the page painted;
//   5. the request behind the card is the wired route: 200, not 404.
//
// Env:
//   GO_BASE         default http://127.0.0.1:8099
//   LOGIN_EMAIL     default ai-settings@plmail.test
//   LOGIN_PASSWORD  default ai-settings-password-1
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'ai-settings@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'ai-settings-password-1'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const thrown = []
const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })

// First run creates the owner; a second run finds one and signs in instead.
// Through the API rather than the form: the same way web/e2e/seed-go.mjs signs
// in, so the browser context carries the cookie the page then uses.
const setup = await context.request.post(`${GO}/api/auth/setup`, {
  data: {
    email: EMAIL,
    password: PASSWORD,
    nameFirst: 'AI',
    nameLast: 'Settings',
    imapHost: 'imap.example.test',
    imapPort: 993,
    imapUser: EMAIL,
    imapPassword: 'unused',
  },
})
if (setup.status() !== 200) {
  const login = await context.request.post(`${GO}/api/auth/login`, { data: { email: EMAIL, password: PASSWORD } })
  if (login.status() !== 200) {
    throw new Error(`sign in failed: setup ${setup.status()}, login ${login.status()} ${await login.text()}`)
  }
}

const page = await context.newPage()
page.on('pageerror', (error) => {
  thrown.push(String(error))
  console.log('  [pageerror]', String(error).slice(0, 200))
})

await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('button.avatar', { timeout: 20000 })

// The route behind the card, called with the browser's own cookie.
const answer = await page.request.get(`${GO}/api/settings/ai`)
check('the AI settings route is mounted', answer.status() === 200, `status ${answer.status()}`)
const body = await answer.json()
check('the answer carries both features', Array.isArray(body.features) && body.features.length === 2, `${body.features?.length} features`)

// The page itself.
await page.goto(`${GO}/settings/ai`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-testid="ai-switch-search"]', { timeout: 20000 })

const bodyText = await page.locator('.settings-page-body').innerText()
check(
  'the AI card paints, not the placeholder',
  !bodyText.toLowerCase().includes('coming soon'),
  bodyText.slice(0, 80),
)
check(
  'the page no longer carries the coming-soon marker',
  (await page.locator('[data-coming-soon="ai"]').count()) === 0,
)
check('the card is titled', (await page.locator('h2#ai-head').innerText()).trim() === 'AI')
check('the search switch is there', (await page.locator('[data-testid="ai-switch-search"]').count()) === 1)
check('the summary switch is there', (await page.locator('[data-testid="ai-switch-summary"]').count()) === 1)
check(
  'each unusable feature says why',
  (await page.locator('[data-testid^="ai-switch-note-"]').count()) === 2,
)
check(
  'the endpoint form is drawn exactly for the operator',
  (await page.locator('[data-testid="ai-endpoint"]').count()) === (body.operator ? 1 : 0),
  `operator=${body.operator}`,
)

// The tree marks the page a person is on, and the entry is the reference's.
const current = page.locator('a.settings-page[aria-current="page"]')
check('the tree marks the open page', (await current.innerText()).trim() === 'Assistant')

// The placeholder is gone for this page, and only this one: a neighbour still
// carries it, so the check above is about the page and not about a list.
await page.goto(`${GO}/settings/insights`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('[data-coming-soon="insights"]', { timeout: 20000 })
check(
  'the placeholder is still drawn for a page that has no screen',
  (await page.locator('[data-coming-soon="insights"]').innerText()).toLowerCase().includes('coming soon'),
)

check('nothing threw while the pages painted', thrown.length === 0, thrown[0])

await browser.close()

console.log(problems.length === 0 ? '\nAI settings wiring PASS' : `\nAI settings wiring FAIL: ${problems.join(', ')}`)
process.exit(problems.length === 0 ? 0 : 1)
