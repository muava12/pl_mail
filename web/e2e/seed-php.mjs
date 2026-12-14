// Seed the disposable PHP reference stack with its first account, so the parity
// harness has a real inbox to compare against instead of the setup screen.
//
//   node web/e2e/seed-php.mjs
//
// Writes the signed-in storage state to docs/port/shots/php-state.json, which
// web/e2e/parity.mjs reuses. Safe to run twice: if an account already exists the
// script logs in instead of creating one.

import { mkdir, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'

const here = dirname(fileURLToPath(import.meta.url))
const repo = join(here, '..', '..')
const shots = join(repo, 'docs', 'port', 'shots')

const BASE = process.env.PHP_BASE ?? 'https://localhost:18443'
const EMAIL = process.env.PHP_EMAIL ?? 'e2e@plmail.test'
const PASSWORD = process.env.PHP_PASSWORD ?? 'e2e-secret-1234'

await mkdir(shots, { recursive: true })

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 800 }, ignoreHTTPSErrors: true })
const page = await context.newPage()

/**
 * A navigation that survives the reference stack's first minute. Caddy answers
 * with a closed socket while it reloads its certificate after a fresh start, and
 * a run that treats that as "the app is down" fails on the one thing this script
 * exists to do.
 */
async function visit(path, attempts = 3) {
  let lastError
  for (let attempt = 1; attempt <= attempts; attempt++) {
    try {
      return await page.goto(BASE + path, { waitUntil: 'networkidle', timeout: 30000 })
    } catch (error) {
      lastError = error
      if (!/ERR_CONNECTION|ERR_NETWORK|ERR_EMPTY_RESPONSE/.test(String(error))) throw error
      await page.waitForTimeout(2000 * attempt)
    }
  }
  throw lastError
}

await visit('/')
console.log('landed on:', await page.title())

const createHeading = page.getByRole('heading', { name: /create your account/i })
if (await createHeading.count()) {
  await page.getByLabel('First name').fill('E2E')
  await page.getByLabel('Last name').fill('Baseline')
  await page.getByLabel('Email address').fill(EMAIL)
  await page.getByLabel('Public address').fill(BASE)
  await page.locator('#first_admin_plainPassword_first').fill(PASSWORD)
  await page.locator('#first_admin_plainPassword_second').fill(PASSWORD)
  await page.getByRole('button', { name: /create|sign up|continue/i }).click()
  await page.waitForLoadState('networkidle').catch(() => {})
  console.log('after create:', page.url(), await page.title())
  // The first admin ends the install, and the install restarts the container to
  // pick up its new secrets. While it is coming back, Caddy's socket closes on
  // every request for a minute or more, so the wait swallows those closures and
  // polls the title instead of aborting: a session written during the restart
  // would be a session on a container that no longer exists.
  for (let attempt = 0; attempt < 60; attempt++) {
    try {
      await visit('/', 2)
      if (!/install|restarting/i.test(await page.title())) break
    } catch {
      // the socket is closed because the container is mid-restart, and the loop's
      // sleep is the wait
    }
    await page.waitForTimeout(3000)
  }
  console.log('install finished:', await page.title())
} else {
  console.log('account exists, logging in')
  await visit('/login')
  // The login form derives unlock_key and auth_hash in the browser from a
  // prelogin salt, so fill, then wait before submitting.
  await page.locator('#inputEmail').fill(EMAIL)
  await page.locator('#password').fill(PASSWORD)
  await page.waitForTimeout(1200)
  await Promise.all([
    page.waitForNavigation({ waitUntil: 'networkidle', timeout: 20000 }).catch(() => {}),
    page.locator('form button[type=submit], form input[type=submit]').first().click(),
  ])
  await page.waitForTimeout(800)
  console.log('after login:', page.url(), await page.title())
  if (/sign in|log in/i.test(await page.title())) {
    await page.screenshot({ path: join(shots, 'login-failed.png'), fullPage: true })
    const text = (await page.locator('body').innerText()).replace(/\s+/g, ' ').slice(0, 400)
    await page.goto(BASE + '/', { waitUntil: 'networkidle' })
    await page.screenshot({ path: join(shots, 'login-failed-root.png'), fullPage: true })
    throw new Error(`login did not take: ${text}`)
  }
}

// The inbox is the screen the port must reproduce. Refuse to write state if we
// did not reach it: a baseline of the wrong page is worse than no baseline.
await visit('/')

// The first run shows a 7-step onboarding modal over the inbox, which would
// make every screenshot a screenshot of the modal. Dismiss it once, and the
// preference sticks to the account.
const skipSetup = page.getByRole('button', { name: /^skip setup$/i })
if (await skipSetup.count()) {
  await skipSetup.first().click()
  await page.waitForLoadState('networkidle')
  console.log('onboarding dismissed')
}
const title = await page.title()
const url = page.url()
if (/log in|sign in|set up|create your account/i.test(title)) {
  await page.screenshot({ path: join(shots, 'seed-failed.png') })
  throw new Error(`still on an auth screen: ${title} at ${url}`)
}

console.log('inbox reached:', title, url)
await context.storageState({ path: join(shots, 'php-state.json') })
await writeFile(join(shots, 'seed.json'), JSON.stringify({ email: EMAIL, base: BASE, title, url }, null, 2) + '\n')
await browser.close()
console.log('wrote', join(shots, 'php-state.json'))
