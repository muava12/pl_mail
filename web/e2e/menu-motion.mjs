/*
 * A menu opens from its trigger and closes with Escape (issue #146).
 *
 *   node web/e2e/menu-motion.mjs
 *
 * Env:
 *   GO_BASE   default http://127.0.0.1:18200  (the Go server under test)
 *
 * The signed-in state is docs/port/shots/go-state.json, written by
 * web/e2e/seed-go.mjs, so this runs against the same session the parity harness
 * screenshots. The folder it opens a menu on is created through the API and
 * removed again, so a run leaves the account as it found it.
 *
 * The stylesheet is a fact a node test can read (web/src/ui/motion.test.mjs).
 * This file proves what the browser computes from it: the origin sits on the
 * trigger's corner, the enter and the exit are the same path, Escape hands the
 * focus back, and a reduced-motion browser gets a cross-fade with no travel.
 */
import { existsSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { chromium } from 'playwright'

const here = dirname(fileURLToPath(import.meta.url))
const repo = join(here, '..', '..')
const stateFile = join(repo, 'docs', 'port', 'shots', 'go-state.json')
const BASE = process.env.GO_BASE ?? 'http://127.0.0.1:18200'
const FOLDER = 'Motion check'

if (!existsSync(stateFile)) {
  console.error(`no signed-in state at ${stateFile}: run web/e2e/seed-go.mjs first`)
  process.exit(2)
}

const failures = []
const check = (ok, what, detail = '') => {
  if (ok) console.log(`ok   ${what}`)
  else {
    failures.push(what)
    console.log(`FAIL ${what}${detail === '' ? '' : ` (${detail})`}`)
  }
}

const browser = await chromium.launch()
const context = await browser.newContext({
  viewport: { width: 1280, height: 800 },
  ignoreHTTPSErrors: true,
  storageState: stateFile,
})

// A folder that is not a system folder is the one row the tree gives an actions
// trigger, and the trigger is the same control the mail rows use.
// A run that died before its cleanup leaves the folder behind, so a name that is
// already taken is adopted rather than an error.
const created = await context.request.post(`${BASE}/api/mail/folders`, { data: { name: FOLDER } })
let folderId = ''
let madeIt = false
if (created.ok()) {
  const answer = await created.json()
  folderId = answer?.folder?.id ?? ''
  madeIt = true
} else {
  const listed = await context.request.get(`${BASE}/api/mail/folders`)
  const answer = listed.ok() ? await listed.json() : { folders: [] }
  folderId = (answer.folders ?? []).find((folder) => folder.name === FOLDER)?.id ?? ''
  if (folderId === '') {
    console.error(`could not create or find the ${FOLDER} folder: ${created.status()}`)
    process.exit(2)
  }
}

const page = await context.newPage()
await page.goto(`${BASE}/`, { waitUntil: 'networkidle' })
await page.waitForSelector('.folder-tree')

const trigger = page.getByRole('button', { name: `Actions for ${FOLDER}` })
const menu = page.locator('.tree-pop')

await trigger.click()
await menu.waitFor({ state: 'visible' })

// offsetWidth, not the rect: the rect of a panel caught mid-settle is scaled by
// the very animation being measured.
const look = await menu.evaluate((element) => {
  const style = getComputedStyle(element)
  return { origin: style.transformOrigin, animation: style.animationName, width: element.offsetWidth }
})

// "top right" means the top-right corner of the panel sits on the trigger: the
// origin is the panel's own width across and zero down.
const [originX, originY] = look.origin.split(' ').map((value) => Number.parseFloat(value))
check(Math.abs(originX - look.width) <= 1, 'the menu grows from its trigger corner', `${look.origin} on a ${look.width}px panel`)
check(originY === 0, 'the menu grows downwards from the top edge', look.origin)
check(look.animation === 'pop-in', 'the menu settles in on the short spring-like curve', look.animation)

await page.keyboard.press('Escape')

const closing = await menu.evaluate((element) => ({
  closing: element.classList.contains('is-closing'),
  state: element.getAttribute('data-state'),
  animation: getComputedStyle(element).animationName,
  focus: document.activeElement?.getAttribute('aria-label') ?? '',
}))
check(closing.closing && closing.state === 'closed', 'the menu leaves by the same path it arrived on')
check(closing.animation === 'pop-out', 'the exit is the enter run backwards', closing.animation)
check(closing.focus === `Actions for ${FOLDER}`, 'Escape hands the focus back to the trigger', closing.focus)

await page.waitForTimeout(250)
check((await menu.count()) === 0, 'the menu leaves the document once the exit has played')

// The avatar's menu (#145) is a Radix dropdown, and it must feel like the two
// hand-built menus beside it.
const avatar = page.locator('button.avatar')
const userMenu = page.locator('.user-menu')
await avatar.click()
await userMenu.waitFor({ state: 'visible' })
const avatarLook = await userMenu.evaluate((element) => ({
  animation: getComputedStyle(element).animationName,
  origin: getComputedStyle(element).transformOrigin,
  width: element.offsetWidth,
}))
const [avatarX, avatarY] = avatarLook.origin.split(' ').map((value) => Number.parseFloat(value))
check(avatarLook.animation === 'pop-in', 'the avatar menu settles in the same way', avatarLook.animation)
check(avatarY === 0 && Math.abs(avatarX - avatarLook.width) <= 1, 'the avatar menu grows from the avatar', avatarLook.origin)

await page.keyboard.press('Escape')
const avatarExit = await page.evaluate(() => {
  const element = document.querySelector('.user-menu')
  return element === null
    ? { state: 'gone', animation: '' }
    : { state: element.getAttribute('data-state') ?? '', animation: getComputedStyle(element).animationName }
})
check(avatarExit.state === 'closed' && avatarExit.animation === 'pop-out', 'the avatar menu leaves the same way', JSON.stringify(avatarExit))
await userMenu.waitFor({ state: 'detached' })
check(
  (await page.evaluate(() => document.activeElement?.getAttribute('aria-label') ?? '')).startsWith('User menu for'),
  'Escape returns the focus to the avatar',
)

// What a press does to a control, at the same moment a person is holding it.
const pressTransform = async () => {
  const chip = page.locator('.topbar .chip').first()
  const box = await chip.boundingBox()
  if (box === null) return 'no-box'
  await page.mouse.move(box.x + box.width / 2, box.y + box.height / 2)
  await page.mouse.down()
  const value = await chip.evaluate((element) => getComputedStyle(element).transform)
  await page.mouse.up()
  return value
}

const pressed = await pressTransform()
check(pressed !== 'none' && pressed !== 'no-box', 'a press scales the control on pointer-down', pressed)

// The same page, with the person having asked for less motion: no travel, a
// cross-fade instead, and the press keeps its opacity without the scale.
await page.emulateMedia({ reducedMotion: 'reduce' })
await page.reload({ waitUntil: 'networkidle' })
await page.waitForSelector('.folder-tree')

await page.getByRole('button', { name: `Actions for ${FOLDER}` }).click()
await menu.waitFor({ state: 'visible' })
const reduced = await menu.evaluate((element) => ({
  animation: getComputedStyle(element).animationName,
  duration: getComputedStyle(element).animationDuration,
}))
check(reduced.animation === 'fade-in', 'reduced motion opens the menu with a cross-fade', reduced.animation)
check(reduced.duration === '0.14s', 'the cross-fade is long enough to see', reduced.duration)
check((await pressTransform()) === 'none', 'reduced motion leaves the press without a transform')

await page.keyboard.press('Escape')
const reducedExit = await menu.evaluate((element) => getComputedStyle(element).animationName)
check(reducedExit === 'fade-out', 'reduced motion closes the menu with a cross-fade', reducedExit)

await page.getByRole('button', { name: /^User menu for/ }).click()
await page.locator('.user-menu').waitFor({ state: 'visible' })
const reducedAvatar = await page.locator('.user-menu').evaluate((element) => getComputedStyle(element).animationName)
check(reducedAvatar === 'fade-in', 'reduced motion opens the avatar menu with a cross-fade', reducedAvatar)
await page.keyboard.press('Escape')

await page.close()

// Leave the account as it was found.
if (madeIt) {
  const removed = await context.request.delete(`${BASE}/api/mail/folders/${encodeURIComponent(folderId)}`)
  if (!removed.ok()) console.log(`note: the check folder is still there (${removed.status()})`)
}
await context.close()
await browser.close()

if (failures.length > 0) {
  console.log(`\nMENU MOTION FAILED: ${failures.length} check(s)`)
  process.exit(1)
}
console.log('\nMENU MOTION PASSED')
