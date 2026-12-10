import { chromium } from 'playwright'

const BASE = 'https://localhost:18443'
const EMAIL = 'e2e@plmail.test'
const PASSWORD = 'e2e-secret-1234'

const browser = await chromium.launch()
const ctx = await browser.newContext({ viewport: { width: 1280, height: 800 }, ignoreHTTPSErrors: true })
const page = await ctx.newPage()
page.on('console', (m) => console.log('  [console]', m.type(), m.text().slice(0, 160)))
page.on('pageerror', (e) => console.log('  [pageerror]', String(e).slice(0, 160)))
page.on('requestfailed', (r) => console.log('  [reqfail]', r.url().slice(0, 80), r.failure()?.errorText))
page.on('response', (r) => {
  if (r.request().method() === 'POST') console.log('  [POST]', r.status(), r.url())
})

await page.goto(BASE + '/login', { waitUntil: 'networkidle' })
await page.evaluate(() => (document.querySelector('#inputEmail').value = ''))
await page.locator('#inputEmail').fill(EMAIL)
await page.locator('#password').fill(PASSWORD)
await page.waitForTimeout(1500)
const pre = await page.evaluate(() => ({
  email: document.querySelector('#inputEmail').value,
  pw: document.querySelector('#password').value.length,
  authHash: document.querySelector('input[name=auth_hash]')?.value?.length ?? -1,
  unlockKey: document.querySelector('input[name=unlock_key]')?.value?.length ?? -1,
  csrf: document.querySelector('input[name=_csrf_token]')?.value?.length ?? -1,
}))
console.log('before submit:', pre)

await Promise.all([
  page.waitForNavigation({ waitUntil: 'networkidle', timeout: 20000 }).catch(() => {}),
  page.locator('form button[type=submit], form input[type=submit]').first().click(),
])
await page.waitForTimeout(1500)
console.log('after submit:', page.url(), '|', await page.title())
const body = await page.locator('body').innerText()
console.log('body:', body.replace(/\s+/g, ' ').slice(0, 300))
const cookies = await ctx.cookies()
console.log('cookies:', cookies.map((c) => `${c.name}(${c.domain})`).join(', '))

await page.goto(BASE + '/', { waitUntil: 'networkidle' })
console.log('at /:', page.url(), '|', await page.title())
await page.screenshot({ path: 'docs-before.png', fullPage: false }).catch(() => {})
await browser.close()
