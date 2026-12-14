// Browser proof for the shell's icons and web manifest (#149).
//
//   node web/e2e/brand-icons.mjs
//
// The Go shell rendered a <head> with a stylesheet and nothing else, so a tab
// wore a default glyph and every browser request for /favicon.ico fell through
// to the shell's catch-all: a page answered where an icon was asked for. This
// reads the head the browser actually parsed, then fetches each icon the way the
// browser does and checks what came back.
//
// What it asserts:
//   1. the head carries the SVG tab icon, the apple-touch-icon and the manifest,
//      and the SVG is the only rel=icon (a raster beside it wins in Firefox);
//   2. the theme-colour meta is the mark's own #a21caf;
//   3. each of those links answers 200 with its own type in the page's own fetch;
//   4. /favicon.ico, the request a browser makes without a page, answers an icon
//      and not the shell;
//   5. the manifest parses, starts at the port's inbox route and names 192 and
//      512 icons that are really served.
//
// Env:
//   GO_BASE  default http://127.0.0.1:8099
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'

const problems = []
function check(name, ok, detail) {
  console.log(`${ok ? 'ok  ' : 'FAIL'} ${name}${detail === undefined ? '' : ` — ${detail}`}`)
  if (!ok) problems.push(name)
}

const thrown = []
const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 900 } })
const page = await context.newPage()
page.on('pageerror', (error) => thrown.push(String(error)))

// What the browser asked for by itself, and what it was answered. Chromium asks
// for /favicon.ico on a page with no icon link, so this is the request that used
// to come back as HTML.
const iconResponses = []
page.on('response', (response) => {
  const url = new URL(response.url())
  if (/favicon|apple-touch-icon|\.png$|manifest\.webmanifest/.test(url.pathname)) {
    iconResponses.push({ path: url.pathname, status: response.status(), type: response.headers()['content-type'] })
  }
})

await page.goto(GO, { waitUntil: 'load' })

// The head, as the browser resolved it — a static string in the template is not
// the same thing as a link the DOM holds.
const head = await page.evaluate(() => ({
  icons: [...document.head.querySelectorAll('link[rel~="icon"]')].map((l) => ({
    rel: l.rel,
    href: new URL(l.href).pathname,
    type: l.type,
  })),
  apple: [...document.head.querySelectorAll('link[rel="apple-touch-icon"]')].map((l) => new URL(l.href).pathname),
  manifest: document.head.querySelector('link[rel="manifest"]')?.href ?? null,
  themeColor: document.head.querySelector('meta[name="theme-color"]')?.content ?? null,
}))

check(
  'the head carries the SVG tab icon',
  head.icons.length === 1 && head.icons[0].href === '/favicon.svg' && head.icons[0].type === 'image/svg+xml',
  JSON.stringify(head.icons),
)
check('the SVG is the only icon link', head.icons.length === 1, `${head.icons.length} icon links`)
check('the head carries the apple-touch-icon', head.apple.includes('/apple-touch-icon.png'), head.apple.join(', '))
check(
  'the head carries the manifest',
  head.manifest !== null && new URL(head.manifest).pathname === '/manifest.webmanifest',
  head.manifest,
)
check('the theme colour is the mark\'s own', head.themeColor === '#a21caf', head.themeColor)

// Fetched from inside the page, so a cookie or a CSP that blocks it shows up.
const fetched = await page.evaluate(async () => {
  const paths = ['/favicon.svg', '/favicon.ico', '/apple-touch-icon.png', '/icons/icon-192.png', '/icons/icon-512.png', '/icons/icon-maskable-512.png', '/manifest.webmanifest']
  const out = {}
  for (const path of paths) {
    const res = await fetch(path)
    out[path] = { status: res.status, type: res.headers.get('content-type'), bytes: (await res.arrayBuffer()).byteLength }
  }
  return out
})

for (const [path, want] of [
  ['/favicon.svg', 'image/svg+xml'],
  ['/favicon.ico', 'image/vnd.microsoft.icon'],
  ['/apple-touch-icon.png', 'image/png'],
  ['/icons/icon-192.png', 'image/png'],
  ['/icons/icon-512.png', 'image/png'],
  ['/icons/icon-maskable-512.png', 'image/png'],
  ['/manifest.webmanifest', 'application/manifest+json'],
]) {
  const got = fetched[path]
  check(
    `${path} answers ${want}`,
    got.status === 200 && got.type === want && got.bytes > 0,
    `${got.status} ${got.type} ${got.bytes}B`,
  )
}

// The lettermark the browser asked for itself: every icon response it got was an
// image, never the shell.
const asHTML = iconResponses.filter((r) => (r.type ?? '').startsWith('text/html'))
check(
  'no icon request was answered with the page',
  asHTML.length === 0,
  asHTML.map((r) => `${r.path} ${r.type}`).join(', ') || `${iconResponses.length} icon responses, all image types`,
)

const manifest = JSON.parse(await (await fetch(`${GO}/manifest.webmanifest`)).text())
check('the manifest starts at the port\'s inbox route', manifest.start_url === '/', manifest.start_url)
check(
  'the manifest names a 192 and a 512 icon',
  manifest.icons.some((i) => i.sizes === '192x192') && manifest.icons.some((i) => i.sizes === '512x512'),
  manifest.icons.map((i) => i.sizes).join(', '),
)

check('the page painted without a throw', thrown.length === 0, thrown[0]?.slice(0, 160))

await browser.close()

if (problems.length > 0) {
  console.log(`\n${problems.length} problem(s): ${problems.join(', ')}`)
  process.exitCode = 1
} else {
  console.log('\nthe shell serves the mark, the install icons and a manifest the browser can use')
}
