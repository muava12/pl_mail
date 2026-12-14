// Browser proof for Settings → Profile (#159).
//
//   node web/e2e/profile.mjs
//
// The screen has four things a person can do, and each one is a round trip that a
// unit test cannot make: save a name, upload a picture, draw and save a
// handwritten signature, and remove either. This walks the page a person actually
// gets, at the address the tree points at.
//
// What it asserts:
//   1. `/settings` lands on the Profile screen, with the reference's two headings
//      and neither of them a Coming soon page;
//   2. the two names are saved and read back from the server, not from this visit;
//   3. a picture is stored, served back to this browser, and removed again;
//   4. a signature drawn on the pad is stored, served back, and removed again.
//
// Env:
//   GO_BASE      default http://127.0.0.1:18200
//   GO_EMAIL     default profile-owner@plmail.test
//   GO_PASSWORD  default profile-password-1
//
// The account is created by setup when the database has no owner of it yet, and
// signed into afterwards, the same way seed-go.mjs does it.
import { chromium } from 'playwright'

const BASE = process.env.GO_BASE ?? 'http://127.0.0.1:18200'
const EMAIL = process.env.GO_EMAIL ?? 'profile-owner@plmail.test'
const PASSWORD = process.env.GO_PASSWORD ?? 'profile-password-1'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 }, ignoreHTTPSErrors: true })

// The account this run works on. Setup answers 409 once an owner exists, and then
// signing in with the same credentials is the same account.
const setup = await context.request.post(`${BASE}/api/auth/setup`, {
  data: {
    email: EMAIL,
    password: PASSWORD,
    nameFirst: 'Ada',
    nameLast: 'Lovelace',
    imapHost: 'imap.example.test',
    imapPort: 993,
    imapUser: EMAIL,
    imapPassword: 'unused',
  },
})
if (setup.status() !== 200) {
  const login = await context.request.post(`${BASE}/api/auth/login`, { data: { email: EMAIL, password: PASSWORD } })
  if (login.status() !== 200) {
    throw new Error(`sign in failed: setup ${setup.status()}, login ${login.status()} ${await login.text()}`)
  }
}

const page = await context.newPage()
const thrown = []
page.on('pageerror', (error) => thrown.push(error.message))

// 1. The tree's first page is this screen, not its placeholder.
await page.goto(BASE + '/settings', { waitUntil: 'networkidle' })
await page.waitForSelector('[data-testid="profile-screen"]', { timeout: 20000 })
check('the port answers /settings with the Profile screen', (await page.locator('[data-coming-soon="profile"]').count()) === 0)
check(
  'both of the reference\'s cards are drawn',
  (await page.getByRole('heading', { name: 'Your profile', exact: true }).count()) === 1 &&
    (await page.getByRole('heading', { name: 'Handwritten signature', exact: true }).count()) === 1,
)

// 2. The two names.
await page.getByLabel('First name').fill('Ada')
await page.getByLabel('Last name').fill('Byron')
await page.getByRole('button', { name: 'Save profile' }).click()
await page.waitForSelector('[data-testid="profile-saved"]', { timeout: 20000 })
const stored = await (await context.request.get(`${BASE}/api/profile`)).json()
check('the name is what the server kept', stored.nameFirst === 'Ada' && stored.nameLast === 'Byron', JSON.stringify(stored))

// 3. A picture: uploaded through the field, drawn back from the route that serves
// it, then removed by the tick of its own.
const png = Buffer.from(
  'iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg==',
  'base64',
)
await page.getByTestId('profile-picture-field').setInputFiles({ name: 'me.png', mimeType: 'image/png', buffer: png })
await page.getByRole('button', { name: 'Save profile' }).click()
await page.waitForSelector('.profile-picture-image', { timeout: 20000 })
const painted = await page.evaluate(async () => {
  const img = document.querySelector('.profile-picture-image')
  if (!(img instanceof HTMLImageElement)) return { status: 0, width: 0 }
  const response = await fetch(img.src)
  return { status: response.status, width: img.naturalWidth }
})
check('the picture is stored and served back', painted.status === 200 && painted.width > 0, JSON.stringify(painted))

await page.getByLabel('Remove the current picture').check()
await page.getByRole('button', { name: 'Save profile' }).click()
await page.waitForSelector('.profile-picture-image', { state: 'detached', timeout: 20000 })
check('the picture can be removed again', (await page.locator('.profile-picture-image').count()) === 0)

// 4. A handwritten signature: drawn on the pad with a real pointer, saved by its
// own button, and removed by its own.
const pad = page.getByTestId('signature-pad')
const box = await pad.boundingBox()
if (box === null) throw new Error('the pad has no box')
await page.mouse.move(box.x + 24, box.y + box.height / 2)
await page.mouse.down()
await page.mouse.move(box.x + 80, box.y + box.height / 2 - 20, { steps: 8 })
await page.mouse.move(box.x + 160, box.y + box.height / 2 + 10, { steps: 8 })
await page.mouse.up()

await page.getByTestId('signature-save').click()
await page.waitForSelector('.profile-signature-image', { timeout: 20000 })
const saved = await (await context.request.get(`${BASE}/api/profile`)).json()
check('the signature is what the server kept', saved.hasSignature === true, JSON.stringify(saved))

await page.getByTestId('signature-remove').click()
await page.waitForSelector('.profile-signature-image', { state: 'detached', timeout: 20000 })
check('the signature can be removed again', (await page.locator('.profile-signature-image').count()) === 0)

check('nothing threw while the screen painted', thrown.length === 0, thrown[0])

await browser.close()
if (problems.length > 0) {
  console.log(`${problems.length} check(s) failed`)
  process.exit(1)
}
console.log('all checks passed')
