// UI parity harness: screenshot the PHP reference and the Go shell at the same
// viewport, then report how much of the picture differs.
//
//   node web/e2e/parity.mjs
//
// Env:
//   PHP_BASE  default https://localhost:18443   (the reference stack)
//   GO_BASE   default http://127.0.0.1:18200    (the port)
//
// ignoreHTTPSErrors is why this script exists instead of the Pi browser tool:
// the reference stack serves a self-signed certificate, and Chromium inside the
// browser tool refuses it even when the system and NSS stores trust the CA.
//
// Screenshots land in docs/port/shots/ (git-ignored). Numbers land in
// docs/port/shots/report.json, which is committed by hand when it matters.

import { mkdir, writeFile } from 'node:fs/promises'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import pixelmatch from 'pixelmatch'
import { PNG } from 'pngjs'

const here = dirname(fileURLToPath(import.meta.url))
const repo = join(here, '..', '..')
const shots = join(repo, 'docs', 'port', 'shots')

const PHP = process.env.PHP_BASE ?? 'https://localhost:18443'
const GO = process.env.GO_BASE ?? 'http://127.0.0.1:18200'

const viewports = {
  desktop: { width: 1280, height: 800 },
  mobile: { width: 390, height: 844 },
}

// Each pair is the same conceptual screen on both servers, so a mismatch number
// means something. A pair whose two sides are different screens is a false
// number; keep this table honest.
const pairs = [
  { name: 'inbox', php: '/mail/inbox', go: '/' },
]

const probe = () => {
  const html = document.documentElement
  return {
    title: document.title,
    theme: html.dataset.theme ?? null,
    lang: html.lang || null,
    h1: document.querySelector('h1')?.textContent?.trim() ?? null,
    navLinks: Array.from(document.querySelectorAll('nav a')).map((a) => a.textContent.trim()),
    forms: document.querySelectorAll('form').length,
    inputs: document.querySelectorAll('input').length,
    buttons: document.querySelectorAll('button').length,
    bodyBg: getComputedStyle(document.body).backgroundColor,
  }
}

function mismatch(a, b) {
  const pa = PNG.sync.read(a)
  const pb = PNG.sync.read(b)
  if (pa.width !== pb.width || pa.height !== pb.height) {
    return { ratio: 1, note: `size differs ${pa.width}x${pa.height} vs ${pb.width}x${pb.height}` }
  }
  const diff = new PNG({ width: pa.width, height: pa.height })
  const changed = pixelmatch(pa.data, pb.data, diff.data, pa.width, pa.height, { threshold: 0.1 })
  return { ratio: changed / (pa.width * pa.height), note: `${changed} px differ` }
}

await mkdir(shots, { recursive: true })

// Signed-in state for both sides, written by web/e2e/seed-php.mjs and
// web/e2e/seed-go.mjs. Without the Go state the right-hand screenshot would be a
// login form, and the comparison would measure the login form, not the inbox.
const fs = await import('node:fs')
const phpState = join(shots, 'php-state.json')
const goState = join(shots, 'go-state.json')
const useState = fs.existsSync(phpState)
const useGoState = fs.existsSync(goState)

const browser = await chromium.launch()
const report = {
  phpBase: PHP,
  goBase: GO,
  phpSignedIn: useState,
  goSignedIn: useGoState,
  generatedAt: new Date().toISOString(),
  rows: [],
}

for (const [vpName, viewport] of Object.entries(viewports)) {
  const phpContext = await browser.newContext({
    viewport,
    ignoreHTTPSErrors: true,
    ...(useState ? { storageState: phpState } : {}),
  })
  const goContext = await browser.newContext({
    viewport,
    ignoreHTTPSErrors: true,
    ...(useGoState ? { storageState: goState } : {}),
  })
  for (const pair of pairs) {
    const shotsFor = {}
    const facts = {}
    for (const side of ['php', 'go']) {
      const context = side === 'php' ? phpContext : goContext
      const page = await context.newPage()
      const base = side === 'php' ? PHP : GO
      const path = side === 'php' ? pair.php : pair.go
      await page.goto(base + path, { waitUntil: 'networkidle', timeout: 30000 })
      facts[side] = await page.evaluate(probe)
      const file = join(shots, `${vpName}-${pair.name}-${side}.png`)
      shotsFor[side] = await page.screenshot({ fullPage: false })
      await writeFile(file, shotsFor[side])
      await page.close()
    }
    const { ratio, note } = mismatch(shotsFor.php, shotsFor.go)
    const row = {
      viewport: vpName,
      pair: pair.name,
      mismatchPercent: Number((ratio * 100).toFixed(1)),
      note,
      php: facts.php,
      go: facts.go,
    }
    report.rows.push(row)
    console.log(
      `${vpName.padEnd(8)} ${pair.name.padEnd(6)} mismatch ${String(row.mismatchPercent).padStart(5)}%  ` +
        `php[${facts.php.title} h1=${facts.php.h1} bg=${facts.php.bodyBg}]  ` +
        `go[${facts.go.title} h1=${facts.go.h1} bg=${facts.go.bodyBg}]`,
    )
  }
  await phpContext.close()
  await goContext.close()
}

await browser.close()
await writeFile(join(shots, 'report.json'), JSON.stringify(report, null, 2) + '\n')
console.log(`\nreport: ${join(shots, 'report.json')}`)
