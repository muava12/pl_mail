// UI parity harness: for each named screen, screenshot the PHP reference and
// the Go port at the same viewport, diff them with pixelmatch, and assert the
// things a picture cannot show (label texts, menu order, heading order, the
// first five tab stops, no placeholder text).
//
//   node web/e2e/ui-parity.mjs                      every screen, both viewports
//   node web/e2e/ui-parity.mjs --screen inbox        one screen
//   node web/e2e/ui-parity.mjs --screen inbox --viewport mobile
//   node web/e2e/ui-parity.mjs --list                the screen names, nothing else
//
// Env:
//   PHP_BASE   default https://127.0.0.1:28443   (the reference stack)
//   GO_BASE    default http://127.0.0.1:18200    (the port)
//   REPORT     default docs/port/ui-parity.md    where the markdown report lands
//   STRICT     1 to exit non-zero when a DOM assertion fails (for CI); default 0
//
// ── Why the two origins live in one browser ─────────────────────────────────
// The reference stack is HTTPS with a certificate signed by its own CA, so a
// Chromium outside this process refuses it (the reason web/e2e/parity.mjs sets
// ignoreHTTPSErrors). Both sides are driven from here for that reason, and for
// one more: a comparison is only worth its number if both shots come from the
// same browser build at the same viewport and device scale.
//
// ── What the number is, and what it is not ─────────────────────────────────
// The percentage is pixels that differ, over the whole viewport, after both
// sides are signed in and painted. It says nothing about taste, and it says a
// lot when the two screens are the same screen. A pair that carries a `note` in
// ui-parity-screens.mjs is a pair of two different shapes (the compose dock
// against the compose page); read its number as a gap, not as a regression.
//
// ── Region breakdown ───────────────────────────────────────────────────────
// A single number cannot say where the picture differs, so the diff is also cut
// into a 3x4 grid and the three worst cells are named. That is what "the three
// biggest visual differences" means here: measured, not remembered.
//
// Screenshots land in docs/port/shots/ui/, which is git-ignored; the report
// links to them so a reader who ran the suite can open the pair.

import { mkdir, readFile, writeFile } from 'node:fs/promises'
import { existsSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'
import pixelmatch from 'pixelmatch'
import { PNG } from 'pngjs'
import { SCREENS, KNOWN_UNCHECKED } from './ui-parity-screens.mjs'

const here = dirname(fileURLToPath(import.meta.url))
const repo = join(here, '..', '..')
const shots = join(repo, 'docs', 'port', 'shots')
const shotDir = join(shots, 'ui')

const PHP = process.env.PHP_BASE ?? 'https://127.0.0.1:28443'
const GO = process.env.GO_BASE ?? 'http://127.0.0.1:18200'
const REPORT = process.env.REPORT ?? join(repo, 'docs', 'port', 'ui-parity.md')
const STRICT = process.env.STRICT === '1'

/** The two viewports the port is judged at: a laptop and a phone. */
const VIEWPORTS = {
  desktop: { width: 1280, height: 900 },
  mobile: { width: 390, height: 844 },
}

const args = process.argv.slice(2)
const flag = (name) => {
  const i = args.indexOf(`--${name}`)
  return i === -1 ? null : (args[i + 1] ?? '')
}
const has = (name) => args.includes(`--${name}`)

if (has('list')) {
  for (const s of SCREENS) console.log(s.name)
  process.exit(0)
}

const only = flag('screen')
const onlyViewport = flag('viewport')
const chosen = only === null ? SCREENS : SCREENS.filter((s) => s.name === only)
if (chosen.length === 0) {
  console.error(`no screen named ${only}; --list shows them`)
  process.exit(2)
}
const viewports = onlyViewport === null ? VIEWPORTS : { [onlyViewport]: VIEWPORTS[onlyViewport] }
if (viewports[undefined]) {
  console.error(`no viewport named ${onlyViewport}; desktop or mobile`)
  process.exit(2)
}

// ── What one side shows, gathered as data ──────────────────────────────────
// One function, run inside each page, so the two sides are read the same way
// and a difference in the result is a difference in the page. Everything here
// is text a person can see or a control a keyboard can reach; nothing reaches
// into React state or the PHP session.
const probe = () => {
  const clean = (value) => (value ?? '').replace(/\s+/g, ' ').trim()
  const visible = (el) => {
    const box = el.getBoundingClientRect()
    const style = getComputedStyle(el)
    return box.width > 0 && box.height > 0 && style.visibility !== 'hidden' && style.display !== 'none'
  }
  const headings = Array.from(document.querySelectorAll('h1, h2, h3'))
    .filter(visible)
    .map((el) => `${el.tagName.toLowerCase()} ${clean(el.textContent)}`)
  const allHeadings = Array.from(document.querySelectorAll('h1, h2, h3, h4, h5, h6')).filter(visible)
  // The menu's words as a person reads them: the counts and hints the reference
  // puts in a screen-reader-only span are on both sides, and comparing them as
  // part of the item's text would report a styling difference as a label one.
  const visibleText = (el) => {
    const copy = el.cloneNode(true)
    for (const hidden of copy.querySelectorAll(
      '[class*="sr-only"], [class*="visually-hidden"], [hidden], [aria-hidden="true"]',
    )) {
      hidden.remove()
    }
    return clean(copy.textContent)
  }
  const menuFor = (selector) => {
    if (!selector) return null
    return Array.from(document.querySelectorAll(selector))
      .filter(visible)
      .map((el) => clean(el.textContent))
  }
  const body = clean(document.body.innerText)
  return {
    title: document.title,
    headings,
    // The biggest heading on the page, as a level and a text: the one thing a
    // reader uses to know where they are.
    top: allHeadings.length
      ? { level: Number(allHeadings[0].tagName.slice(1)), text: clean(allHeadings[0].textContent) }
      : null,
    body,
    controls: {
      buttons: Array.from(document.querySelectorAll('button')).filter(visible).length,
      links: Array.from(document.querySelectorAll('a')).filter(visible).length,
      inputs: Array.from(document.querySelectorAll('input, textarea, select')).filter(visible).length,
    },
    font: getComputedStyle(document.body).fontFamily,
    theme: document.documentElement.dataset.theme ?? null,
  }
}

/** The text on a control, for the focus-order line. */
const describeFocus = () => {
  const el = document.activeElement
  if (!el || el === document.body) return 'body'
  const clean = (value) => (value ?? '').replace(/\s+/g, ' ').trim()
  const name =
    el.getAttribute('aria-label') ||
    clean(el.innerText).slice(0, 40) ||
    el.getAttribute('placeholder') ||
    el.getAttribute('name') ||
    el.getAttribute('title') ||
    ''
  return `${el.tagName.toLowerCase()}${el.getAttribute('role') ? `[${el.getAttribute('role')}]` : ''} ${name}`.trim()
}

/**
 * Placeholder text: what a scaffolding commit leaves behind, and what must never
 * reach a screen a person uses. It is a small list on purpose; a wide one turns
 * into a test of the fixture vocabulary instead of a test of the page.
 */
const PLACEHOLDERS = [
  /lorem ipsum/i,
  /\bdolor sit amet\b/i,
  /\bTODO\b/,
  /\bTBD\b/,
  /\bFIXME\b/,
  /\bdummy (text|content|data)\b/i,
  /\bfixture\b/i,
  /\bsample data\b/i,
]

function mismatch(a, b) {
  const pa = PNG.sync.read(a)
  const pb = PNG.sync.read(b)
  if (pa.width !== pb.width || pa.height !== pb.height) {
    return { ratio: 1, note: `size differs ${pa.width}x${pa.height} vs ${pb.width}x${pb.height}`, regions: [] }
  }
  const diff = new PNG({ width: pa.width, height: pa.height })
  const changed = pixelmatch(pa.data, pb.data, diff.data, pa.width, pa.height, { threshold: 0.1 })

  // The 3x4 grid: three columns (left pane, content, right pane) by four bands,
  // which is the shape both layouts use. Named so a report line reads like a
  // sentence about the screen rather than a coordinate.
  const cols = ['left', 'centre', 'right']
  const bands = ['top', 'upper', 'middle', 'lower']
  const regions = []
  for (let band = 0; band < 4; band++) {
    for (let col = 0; col < 3; col++) {
      const x0 = Math.floor((col * pa.width) / 3)
      const x1 = Math.floor(((col + 1) * pa.width) / 3)
      const y0 = Math.floor((band * pa.height) / 4)
      const y1 = Math.floor(((band + 1) * pa.height) / 4)
      let hits = 0
      for (let y = y0; y < y1; y++) {
        for (let x = x0; x < x1; x++) {
          const i = (y * pa.width + x) * 4
          // pixelmatch paints a changed pixel yellow-ish; red channel above blue
          // is the cheapest reliable read of its own output.
          if (diff.data[i] > 200 && diff.data[i + 2] < 100) hits++
        }
      }
      const total = (x1 - x0) * (y1 - y0)
      regions.push({ label: `${bands[band]} ${cols[col]}`, ratio: total === 0 ? 0 : hits / total })
    }
  }
  regions.sort((l, r) => r.ratio - l.ratio)
  return { ratio: changed / (pa.width * pa.height), note: `${changed} px differ`, regions, diff }
}

/**
 * Whether the browser landed on the sign-in form. Both apps answer a stale
 * session with it, and both name themselves the same way, so one test covers
 * the two: a form asking for a password and nothing else on the page.
 */
function isSignInPage(facts, url) {
  const path = new URL(url).pathname
  if (path === '/login') return true
  return /sign in to your account|sign in —/i.test(facts.body) && facts.headings.length <= 2
}

/** `visibleText`, as source: page.evaluate cannot carry a closure. */
const visibleTextSource = `(el) => {
  const copy = el.cloneNode(true)
  for (const hidden of copy.querySelectorAll('[class*="sr-only"], [class*="visually-hidden"], [hidden], [aria-hidden="true"]')) hidden.remove()
  return (copy.textContent ?? '').replace(/\s+/g, ' ').trim()
}`

/**
 * A capture is retried once when the browser loses the network mid-navigation.
 * Both stacks are disposable and a run can race another stack starting up, and a
 * lost socket is not a finding about the screen.
 */
async function captureWithRetry(browser, side, screen, viewport) {
  const first = await capture(browser, side, screen, viewport)
  if (first.ok || !/ERR_NETWORK|ERR_CONNECTION|ERR_EMPTY_RESPONSE/.test(first.error ?? '')) return first
  await new Promise((resolve) => setTimeout(resolve, 1500))
  return capture(browser, side, screen, viewport)
}

async function capture(browser, side, screen, viewport) {
  const base = side === 'php' ? PHP : GO
  const path = side === 'php' ? screen.php : screen.go
  const stateFile = join(shots, side === 'php' ? 'php-state.json' : 'go-state.json')
  const signedOut = screen.signedOut === true
  const context = await browser.newContext({
    viewport: VIEWPORTS[viewport],
    ignoreHTTPSErrors: true,
    deviceScaleFactor: 1,
    ...(signedOut || !existsSync(stateFile) ? {} : { storageState: stateFile }),
  })
  const page = await context.newPage()
  const result = { ok: true, status: null, facts: null, focus: [], placeholder: [], error: null, png: null }
  try {
    // `load`, then a capped idle wait: the mail list arrives by fetch, so the
    // shot needs the network quiet, but a page that polls never goes idle and a
    // 30-second networkidle wait is most of a suite's run time.
    const response = await page.goto(base + path, { waitUntil: 'load', timeout: 30000 })
    result.status = response?.status() ?? null
    await page.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {})
    // Read the page before touching it, so a stale session is caught here rather
    // than as a selector timeout inside the actions below.
    result.facts = await page.evaluate(probe)
    if (!signedOut && isSignInPage(result.facts, page.url())) {
      result.ok = false
      result.error = `signed out (${side === 'php' ? 'PHP' : 'Go'} session stale; run web/e2e/seed-${
        side === 'php' ? 'php' : 'go'
      }.mjs)`
      await context.close()
      return result
    }
    for (const action of side === 'go' ? (screen.goActions ?? []) : []) {
      if (action.click) await page.locator(action.click).first().click({ timeout: 10000 })
      if (action.type) {
        const field = page.locator(action.type.selector).first()
        // Below its breakpoint the port hides the search box behind a button, so
        // the field is opened first when the action names the control that does
        // it. A viewport that needs no such step just finds the field visible.
        if (!(await field.isVisible().catch(() => false)) && action.type.open) {
          await page.locator(action.type.open).first().click({ timeout: 5000 }).catch(() => {})
        }
        await field.fill(action.type.text)
      }
      await page.waitForLoadState('networkidle', { timeout: 5000 }).catch(() => {})
    }
    await page.waitForTimeout(300)
    // Read again: an action can change the screen, and the assertions are about
    // the screen the screenshot shows.
    result.facts = await page.evaluate(probe)
    for (const pattern of PLACEHOLDERS) {
      const hit = result.facts.body.match(pattern)
      if (hit) result.placeholder.push(hit[0])
    }
    if (screen.menu) {
      result.menu = await page.evaluate(([sel, fn]) => {
        const visibleText = new Function(`return (${fn})`)()
        return Array.from(document.querySelectorAll(sel)).map(visibleText)
      }, [screen.menu, visibleTextSource])
    }
    // The shot is taken before the focus walk on purpose: five Tab presses leave
    // focus rings behind, and a ring in the picture is a difference that says
    // nothing about the layout.
    result.png = await page.screenshot({ fullPage: false })
    // Focus order: five tabs from a page with nothing focused. A click is not a
    // reset — it focuses whatever sits under the pointer, and the walk then
    // starts mid-page (the sidebar on one side, the top bar on the other), which
    // reports a difference in the harness as a difference in the page.
    await page.evaluate(() => {
      if (document.activeElement instanceof HTMLElement) document.activeElement.blur()
    })
    for (let i = 0; i < 5; i++) {
      await page.keyboard.press('Tab')
      result.focus.push(await page.evaluate(describeFocus))
    }
  } catch (error) {
    result.ok = false
    result.error = String(error).split('\n')[0]
  }
  await context.close()
  return result
}

/** One screen assertion line: what was compared, and whether it matched. */
function compareScreen(screen, phpSide, goSide) {
  const checks = []
  const add = (label, ok, detail) => checks.push({ label, ok, detail })

  if (!phpSide.ok) add('reference reachable', false, phpSide.error)
  if (!goSide.ok) add('port reachable', false, goSide.error)
  if (!phpSide.ok || !goSide.ok) return checks

  const p = phpSide.facts
  const g = goSide.facts

  const topDetail = `reference ${p.top ? `h${p.top.level} ${p.top.text}` : 'none'} / port ${
    g.top ? `h${g.top.level} ${g.top.text}` : 'none'
  }`
  if (p.top === null) {
    // The reference has no heading on its landing screen at all, so there is no
    // outline to match; the port's own heading is recorded, not marked wrong.
    checks.push({ label: 'top heading', ok: true, info: topDetail })
  } else {
    add('top heading', p.top.level === g.top?.level && p.top.text === g.top?.text, topDetail)
  }
  const missing = p.headings.filter((h) => !g.headings.includes(h))
  const extra = g.headings.filter((h) => !p.headings.includes(h))
  add(
    'heading order',
    missing.length === 0 && JSON.stringify(p.headings) === JSON.stringify(g.headings.filter((h) => p.headings.includes(h))),
    missing.length === 0
      ? 'every heading the reference shows is on the port, in order'
      : `missing on the port: ${missing.join('; ')}`,
  )
  // A heading the port adds is a difference a reader can see, but not a broken
  // screen: it is listed and left out of the failure count.
  if (extra.length > 0) {
    checks.push({ label: 'headings the port adds', ok: true, info: extra.join('; ') })
  }
  if (screen.menu) {
    const pm = phpSide.menu ?? []
    const gm = goSide.menu ?? []
    const gone = pm.filter((item) => !gm.includes(item))
    const added = gm.filter((item) => !pm.includes(item))
    add(
      'menu items and order',
      JSON.stringify(pm) === JSON.stringify(gm),
      `${pm.length} vs ${gm.length} items` +
        (gone.length ? `; missing on the port: ${gone.slice(0, 5).join(', ')}${gone.length > 5 ? ' …' : ''}` : '') +
        (added.length ? `; added by the port: ${added.slice(0, 5).join(', ')}${added.length > 5 ? ' …' : ''}` : ''),
    )
  }
  const pf = phpSide.focus.join(' | ')
  const gf = goSide.focus.join(' | ')
  add('first five tab stops', pf === gf, `${pf} → ${gf}`)

  // Labels are asserted against the reference: a label the reference carries
  // and the port does not is a port gap. The count is reported either way.
  const bodyGo = g.body.toLowerCase()
  const bodyPhp = p.body.toLowerCase()
  for (const label of screen.labels ?? []) {
    const lower = label.toLowerCase()
    add(`label "${label}"`, bodyGo.includes(lower), `reference ${bodyPhp.includes(lower) ? 'has it' : 'does not have it'}`)
  }
  add('no placeholder text', goSide.placeholder.length === 0, goSide.placeholder.join(', ') || 'none found')
  return checks
}

await mkdir(shotDir, { recursive: true })

const browser = await chromium.launch()
const rows = []
const unchecked = []

for (const screen of chosen) {
  const row = { screen, viewports: {}, failures: [] }
  for (const [viewport, size] of Object.entries(viewports)) {
    // A screen can declare a viewport it cannot be compared at, with the reason.
    // Capturing it anyway would spend thirty seconds on a selector timeout and
    // then report the timeout instead of the reason.
    const declared = (screen.unchecked ?? []).find((entry) => entry.viewport === viewport)
    if (declared) {
      row.unchecked = row.unchecked ?? []
      row.unchecked.push({ viewport, why: declared.why })
      continue
    }
    const phpSide = await captureWithRetry(browser, 'php', screen, viewport)
    const goSide = await captureWithRetry(browser, 'go', screen, viewport)
    row.viewports[viewport] = { phpSide, goSide, size }

    // A screen that needs data neither side has is not a comparison: report it
    // as unchecked and do not invent a number.
    if (!phpSide.ok || !goSide.ok) {
      row.unchecked = row.unchecked ?? []
      row.unchecked.push({
        viewport,
        why: !phpSide.ok ? `reference: ${phpSide.error}` : `port: ${goSide.error}`,
      })
      continue
    }
    // `require` is the screen saying "this is only the screen when the data it
    // needs is there". A row without its data is two error states, not a pair.
    const unmet = screen.require?.(phpSide.facts, goSide.facts) ?? null
    if (unmet) {
      row.unchecked = row.unchecked ?? []
      row.unchecked.push({ viewport, why: unmet })
      continue
    }
    const name = `${screen.name}-${viewport}`
    await writeFile(join(shotDir, `${name}-php.png`), phpSide.png)
    await writeFile(join(shotDir, `${name}-go.png`), goSide.png)
    const diff = mismatch(phpSide.png, goSide.png)
    if (diff.diff) await writeFile(join(shotDir, `${name}-diff.png`), PNG.sync.write(diff.diff))
    row.viewports[viewport].result = diff
    row.percent = { ...(row.percent ?? {}), [viewport]: Number((diff.ratio * 100).toFixed(1)) }
    const checks = compareScreen(screen, phpSide, goSide)
    row.viewports[viewport].checks = checks
    for (const check of checks) if (!check.ok) row.failures.push({ viewport, ...check })
  }
  rows.push(row)
  const d = row.percent?.desktop
  const m = row.percent?.mobile
  console.log(
    `${screen.name.padEnd(22)} desktop ${String(d ?? '—').padStart(5)}%  mobile ${String(m ?? '—').padStart(5)}%  ` +
      `assertions ${row.failures.length === 0 ? 'pass' : `${row.failures.length} fail`}`,
  )
}

await browser.close()

// ── The report ─────────────────────────────────────────────────────────────
// Written whole, not patched: a row and the screen table cannot drift apart if
// one run writes both. The prose sections live here rather than in a separate
// page so the commands and the numbers come from the same commit.
const cell = (value) => (value === undefined || value === null ? '—' : String(value))
const link = (name, viewport, side) => `[${side}](shots/ui/${name}-${viewport}-${side}.png)`
const notes_table = rows
  .filter((row) => row.screen.note)
  .map((row) => `- **${row.screen.name}**: ${row.screen.note}`)
  .join('\n')
  .concat(rows.some((row) => row.screen.note) ? '' : 'No pair this run needs a note.')

const table = [
  '| Screen | PHP route | Go route | Desktop | Mobile | Assertions |',
  '| --- | --- | --- | --- | --- | --- |',
  ...rows.map((row) => {
    const name = row.screen.name
    const d = row.percent?.desktop
    const m = row.percent?.mobile
    const dCell = d === undefined ? 'unchecked' : `${d}% ${link(name, 'desktop', 'php')} ${link(name, 'desktop', 'go')}`
    const mCell = m === undefined ? 'unchecked' : `${m}% ${link(name, 'mobile', 'php')} ${link(name, 'mobile', 'go')}`
    const verdict = row.failures.length === 0 ? 'pass' : `${row.failures.length} fail`
    return `| ${name} | \`${row.screen.php}\` | \`${row.screen.go}\` | ${dCell} | ${mCell} | ${verdict} |`
  }),
].join('\n')

const detail = rows
  .filter((row) => row.failures.length > 0)
  .map((row) => {
    const lines = row.failures.map((f) => `- **${f.label}** (${f.viewport}): ${f.detail}`)
    return `### ${row.screen.name}\n\n${lines.join('\n')}`
  })
  .join('\n\n')

const notes = rows
  .map((row) => {
    const seen = new Set()
    const lines = []
    for (const [viewport, view] of Object.entries(row.viewports)) {
      for (const check of view.checks ?? []) {
        if (!check.info) continue
        const key = `${check.label} ${check.info}`
        if (seen.has(key)) continue
        seen.add(key)
        lines.push(`- **${check.label}**: ${check.info}`)
      }
    }
    return lines.length === 0 ? null : `| ${row.screen.name} | ${lines.join('<br>')} |`
  })
  .filter(Boolean)

const regions = rows
  .filter((row) => row.percent)
  .map((row) => {
    const worst = Object.entries(row.viewports)
      .map(([viewport, v]) => {
        const top = (v.result?.regions ?? []).slice(0, 3)
        return `${viewport}: ${top.map((r) => `${r.label} ${(r.ratio * 100).toFixed(1)}%`).join(', ')}`
      })
      .join(' · ')
    return `| ${row.screen.name} | ${worst} |`
  })
  .join('\n')

// One line per screen and reason: a screen can be unchecked at both viewports
// for the same reason, and a screen the run already reported does not also need
// the table's standing reason.
const uncheckedSeen = new Set()
const uncheckedLines = []
for (const row of rows) {
  for (const entry of row.unchecked ?? []) {
    const key = `${row.screen.name} ${entry.why}`
    if (uncheckedSeen.has(key)) continue
    uncheckedSeen.add(key)
    uncheckedLines.push(`| ${row.screen.name} | ${entry.why} |`)
  }
}
const reported = new Set(rows.filter((row) => row.unchecked ?? row.percent).map((row) => row.screen.name))
for (const entry of KNOWN_UNCHECKED) {
  if (reported.has(entry.name)) continue
  uncheckedLines.push(`| ${entry.name} | ${entry.why} |`)
}

const report = `# UI parity: the Go port against the PHP reference

Generated by \`web/e2e/ui-parity.mjs\` on ${new Date().toISOString().slice(0, 10)}. Numbers are
percentages of the viewport whose pixels differ, with the two images linked beside each. Screenshots
land in \`docs/port/shots/ui/\`, which is git-ignored, so open the report after a run of your own.

## How to run it

\`\`\`bash
# both stacks, then the whole suite
server/scripts/ui-parity.sh

# one screen, one viewport, against servers you started yourself
PHP_BASE=https://127.0.0.1:28443 GO_BASE=http://127.0.0.1:18200 \\
  node web/e2e/ui-parity.mjs --screen inbox --viewport mobile

# the screen names, and the assertion detail for a failing screen
node web/e2e/ui-parity.mjs --list
STRICT=1 node web/e2e/ui-parity.mjs --screen settings-security
\`\`\`

\`STRICT=1\` exits non-zero when a DOM assertion fails, which is what a CI job wants.
Without it the command always exits 0 unless a screen cannot be loaded at all, because
\`server/scripts/ui-parity.sh\` runs it while the port is still short of the reference.

## Results

${table}

A screen marked unchecked could not be compared: the reason is in the next section. No number is
guessed for it.

${notes_table}

A pair with a note compares two screens that are only the same screen by name. Its percentage is the
size of that difference, not a styling regression.

### Where the picture differs

The diff is cut into a 3x4 grid; the three worst cells per screen are named here.

| Screen | Worst regions |
| --- | --- |
${regions}

### Unchecked screens

| Screen | Why |
| --- | --- |
${uncheckedLines.join('\n')}

### Differences that are not failures

A heading the port adds where the reference has none, or a landing screen the reference leaves
untitled: worth knowing, not a broken screen.

| Screen | Note |
| --- | --- |
${notes.length > 0 ? notes.join('\n') : '| — | none this run |'}

### Failing assertions

${detail || 'None.'}

## What the assertions cover

A screenshot cannot see the four things that make a screen usable, so the harness reads them from
both sides and compares:

1. **The top heading.** Its level and its text, because a port that renders the right words at the
   wrong level breaks the page's outline for a screen reader.
2. **The heading order.** Every visible \`h1\`–\`h3\` in document order, compared as a whole list.
3. **The menu.** The items of the screen's own list selector (\`nav[aria-label="Settings"] a\`, the
   sidebar links) as an ordered list: same items, same order.
4. **Focus order.** The first five tab stops, described as \`tag role text\`, from a click on the
   page background.

Plus two assertions that only hold on the port's side: each label the screen table declares must
appear verbatim, and no placeholder vocabulary (\`lorem ipsum\`, \`TODO\`, \`TBD\`, \`fixture\`, \`sample
data\`) may appear anywhere in the visible text.

## Adding a screen

1. Add a row to \`web/e2e/ui-parity-screens.mjs\`:

   \`\`\`js
   { name: 'calendar', php: '/calendar', go: '/calendar', menu: 'nav a', labels: ['Month'] }
   \`\`\`

2. \`php\` is the reference's route (\`src/Controller/**\` holds the \`#[Route]\` attribute), \`go\` is the
   shell's (\`web/src/App.tsx\`). Both must show the same screen, or the percentage measures the gap
   between two different pages.
3. \`menu\` is the selector whose children are compared as an ordered list; leave it out for a screen
   with no menu of its own.
4. \`labels\` are exact texts the port must show. They are asserted on the port and counted on the
   reference, so a label the reference does not carry is a mistake in the table.
5. \`goActions\` reaches port state a URL does not carry, e.g. \`[{ click: 'button:has-text("Compose")' }]\`,
   or \`[{ type: { selector, text, open } }]\` for the search box, which the port hides below its
   breakpoint behind the control \`open\` names.
6. \`require(phpFacts, goFacts)\` returns a reason string when the data the screen needs is not there,
   and the run reports the screen as unchecked instead of comparing two error states. \`unchecked\`
   does the same for a viewport, when the difference is real and known.
7. Run \`server/scripts/ui-parity.sh --screen <name>\` and commit the regenerated report.

No number is invented for a screen the run could not compare: it is listed under the unchecked
screens with the reason.

## Files

| File | What it is |
| --- | --- |
| \`web/e2e/ui-parity-screens.mjs\` | the screen table: routes, menu selector, labels, preconditions |
| \`web/e2e/ui-parity.mjs\` | the run: screenshots, pixel diff, DOM assertions, this report |
| \`web/e2e/seed-php.mjs\`, \`web/e2e/seed-go.mjs\` | the signed-in state both sides need |
| \`server/scripts/ui-parity.sh\` | brings both stacks up and runs the suite |
| \`web/e2e/parity.mjs\` | the older inbox-only harness, kept for its report.json |
`

await writeFile(REPORT, report)
console.log(`\nreport: ${REPORT}`)

const failed = rows.filter((row) => row.failures.length > 0).length
if (failed > 0) console.log(`${failed} screen(s) with failing assertions`)
if (STRICT && failed > 0) process.exit(1)
