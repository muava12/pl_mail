/*
 * The reduced-motion branch of the shell's stylesheet, read as CSS and not as a
 * rendered page: this file is a stylesheet fact, and the browser check
 * (web/e2e/menu-motion.mjs) proves what the browser actually computes from it.
 *
 *   node --test web/src/ui/motion.test.mjs
 *
 * What it holds still:
 *   - under prefers-reduced-motion: reduce there is no travel left, so no rule in
 *     that branch may set a transform other than `none` (a press must not scale,
 *     a menu must not slide);
 *   - a menu becomes a cross-fade there, and the timer the code waits for is the
 *     same 140ms the stylesheet uses;
 *   - nothing in the file loops: a status line reports an action once.
 */
import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'

import { MENU_FADE_MS, MENU_MOTION_MS, exitMs } from './presence.ts'

const here = dirname(fileURLToPath(import.meta.url))
const css = readFileSync(join(here, '..', 'styles.css'), 'utf8')

/** The declarations of one at-rule block, braces matched, inner blocks included. */
function mediaBlock(source, query) {
  const start = source.indexOf(`@media (${query})`)
  assert.notEqual(start, -1, `no @media (${query}) in styles.css`)
  const open = source.indexOf('{', start)
  let depth = 0
  for (let i = open; i < source.length; i += 1) {
    if (source[i] === '{') depth += 1
    else if (source[i] === '}') {
      depth -= 1
      if (depth === 0) return source.slice(open + 1, i)
    }
  }
  throw new Error(`unclosed @media (${query})`)
}

const reduced = mediaBlock(css, 'prefers-reduced-motion: reduce')

/** Every `transform:` value declared in a block. */
function transforms(block) {
  return [...block.matchAll(/transform:\s*([^;}]+)/g)].map((match) => match[1].trim())
}

test('the reduced-motion branch renders no transform', () => {
  const values = transforms(reduced)
  assert.ok(values.length > 0, 'the branch is expected to reset the press transforms')
  for (const value of values) {
    assert.equal(value, 'none', `reduced motion still moves: transform: ${value}`)
  }
})

test('the reduced-motion branch replaces the slide with a cross-fade', () => {
  // Both keyframe sets exist, and the reduced branch names the fade for the way
  // in and the way out of a menu.
  assert.match(css, /@keyframes fade-in\s*{/, 'no fade-in keyframes')
  assert.match(css, /@keyframes fade-out\s*{/, 'no fade-out keyframes')

  const names = [...reduced.matchAll(/animation-name:\s*([^;}]+)/g)].map((match) => match[1].trim())
  assert.deepEqual(names, ['fade-in !important', 'fade-out !important'])

  // The fade is long enough to see: a blanket 1ms would delete it. The branch
  // keeps its blanket rule for everything else, and overrides it twice.
  const durations = [...reduced.matchAll(/animation-duration:\s*([^;}]+)/g)].map((match) => match[1].trim())
  assert.deepEqual(durations, [
    '1ms !important',
    `${MENU_FADE_MS}ms !important`,
    `${MENU_FADE_MS}ms !important`,
  ])
})

test('the fade the code waits for is the fade the stylesheet draws', () => {
  assert.equal(exitMs(true), MENU_FADE_MS)
  assert.equal(exitMs(false), MENU_MOTION_MS)
  assert.ok(MENU_FADE_MS >= MENU_MOTION_MS, 'the cross-fade must not be shorter than the settle')
})

test('no motion in the shell loops', () => {
  assert.equal(/animation[^;{}]*\binfinite\b/.test(css), false, 'a looping animation is not status feedback')
})

// The browser cannot ask for this yet, so the branch is proved by reading it.
test('reduced transparency turns the translucent surface solid', () => {
  const block = mediaBlock(css, 'prefers-reduced-transparency: reduce')
  assert.match(block, /backdrop-filter:\s*none/, 'the blur is still there')
  assert.match(block, /\.topbar\s*{[^}]*background:\s*var\(--bg\)/, 'the bar is not solid')
  assert.equal(/backdrop-filter:\s*blur/.test(block), false, 'a blur left in place is not a solid surface')
})
