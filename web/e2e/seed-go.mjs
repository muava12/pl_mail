// Sign the Go server in, so the parity harness compares two inboxes instead of an
// inbox and a login form. Also pins the appearance the comparison runs at.
//
//   node web/e2e/seed-go.mjs
//
// Writes the signed-in storage state to docs/port/shots/go-state.json, which
// web/e2e/parity.mjs reuses. Safe to run twice: setup answers 409 once an owner
// exists and the script signs in instead.
//
// Env:
//   GO_BASE      default http://127.0.0.1:18200
//   GO_EMAIL     default parity@plmail.test
//   GO_PASSWORD  default parity-secret-1234
//   GO_THEME, GO_DENSITY, GO_FONT_SCALE   appearance to run the comparison at
import { mkdir, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'

const here = dirname(fileURLToPath(import.meta.url))
const repo = join(here, '..', '..')
const shots = join(repo, 'docs', 'port', 'shots')

const BASE = process.env.GO_BASE ?? 'http://127.0.0.1:18200'
const EMAIL = process.env.GO_EMAIL ?? 'parity@plmail.test'
const PASSWORD = process.env.GO_PASSWORD ?? 'parity-secret-1234'
const APPEARANCE = {
  theme: process.env.GO_THEME ?? 'default',
  density: process.env.GO_DENSITY ?? 'comfortable',
  fontScale: Number(process.env.GO_FONT_SCALE ?? 1),
}

await mkdir(shots, { recursive: true })

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, ignoreHTTPSErrors: true })

const setup = await context.request.post(`${BASE}/api/auth/setup`, {
  data: {
    email: EMAIL,
    password: PASSWORD,
    nameFirst: 'Parity',
    nameLast: 'Baseline',
    imapHost: 'imap.example.test',
    imapPort: 993,
    imapUser: EMAIL,
    imapPassword: 'unused',
  },
})
if (setup.status() === 200) {
  console.log('created the account by setup')
} else {
  const login = await context.request.post(`${BASE}/api/auth/login`, { data: { email: EMAIL, password: PASSWORD } })
  if (login.status() !== 200) {
    throw new Error(`sign in failed: setup ${setup.status()}, login ${login.status()} ${await login.text()}`)
  }
  console.log('account exists, signed in')
}

const saved = await context.request.put(`${BASE}/api/appearance`, { data: APPEARANCE })
if (saved.status() !== 200) {
  throw new Error(`could not pin the appearance: ${saved.status()} ${await saved.text()}`)
}
console.log('appearance pinned to', JSON.stringify(APPEARANCE))

// Reach the inbox itself: a baseline of a login form is worse than none.
const page = await context.newPage()
await page.goto(BASE + '/', { waitUntil: 'networkidle' })
const painted = await page.evaluate(() => ({
  theme: document.documentElement.dataset.theme,
  density: document.documentElement.dataset.density,
  fontScale: document.documentElement.dataset.fontScale,
  h1: document.querySelector('h1')?.textContent?.trim() ?? null,
}))
console.log('inbox reached:', JSON.stringify(painted))

await context.storageState({ path: join(shots, 'go-state.json') })
await writeFile(join(shots, 'go-seed.json'), JSON.stringify({ email: EMAIL, base: BASE, ...painted }, null, 2) + '\n')
await browser.close()
console.log('wrote', join(shots, 'go-state.json'))
