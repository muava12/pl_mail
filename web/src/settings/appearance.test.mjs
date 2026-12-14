// The Appearance page against the reference it copies (#160).
//
//   node --test web/src/settings/appearance.test.mjs
//
// The point of #160 is that the page is not invented. So this test reads the
// reference — the twelve groups of `templates/settings/_appearance.html.twig`,
// their labels in `translations/messages.en.yaml`, the slider ranges in
// `src/Entity/Embeddable/Appearance.php`, and the card anchors the settings tree
// already carries in `sections.ts` — and fails when `appearance.ts` drops a
// group, adds one, reorders one, renames one, moves an anchor, or lets a slider
// drift from a range the server would clamp it to.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  ACCENTS,
  ACTION_BUTTON_OPTIONS,
  APPEARANCE_GROUPS,
  DENSITY_SURFACES,
  FONT_OPTIONS,
  FONT_SCALE_STEP,
  GLASS_SLIDERS,
  LAYOUT_OPTIONS,
  MOTIF_NAMES,
  MOTION_OPTIONS,
} from './appearance.ts'
import { SETTINGS_CARDS } from './sections.ts'

const read = (path) => readFileSync(new URL(path, import.meta.url), 'utf8')

const template = read('../../../templates/settings/_appearance.html.twig')
const catalogue = read('../../../translations/messages.en.yaml')
const phpAppearance = read('../../../src/Entity/Embeddable/Appearance.php')

/**
 * The text of any `settings.*` key from the English catalogue, by indentation.
 * A block key opens the next level; a leaf is the text, with its quotes off.
 */
function catalogueText(key) {
  const lines = catalogue.split('\n')
  let depth = 0
  let from = 0

  for (const part of key.split('.')) {
    const indent = '    '.repeat(depth)
    let found = null
    for (let i = from; i < lines.length; i++) {
      const line = lines[i]
      if (line.trim() === '' || line.trim().startsWith('#')) continue
      const indentOf = line.length - line.trimStart().length
      if (indentOf < indent.length) break
      const match = line.match(new RegExp('^' + indent + '([A-Za-z0-9_-]+):\\s*(.*)$'))
      if (match === null || match[1] !== part) continue
      found = { value: match[2].trim(), line: i }
      break
    }
    if (found === null) return null
    if (found.value === '') {
      depth += 1
      from = found.line + 1
      continue
    }
    return found.value.replace(/^(['"])(.*)\1$/, '$2')
  }

  return null
}

/**
 * The groups the reference draws, in the order it draws them: every `h3`, plus
 * the one group it names with a span (Action buttons), placed by its position in
 * the file.
 */
function phpGroupOrder() {
  const found = []

  for (const line of template.split('\n')) {
    const h3 = line.match(/<h3[^>]*>\{\{ 'settings\.appearance\.([a-z]+)\.heading'\|trans \}\}/)
    if (h3) {
      found.push({ key: h3[1], at: template.indexOf(line) })
    }
  }

  const buttons = template.indexOf("'settings.appearance.buttons.label'|trans")
  assert.ok(buttons > 0, 'the Action buttons group is not in the template')
  found.push({ key: 'buttons', at: buttons })

  return found.sort((a, b) => a.at - b.at).map((entry) => entry.key)
}

/** The `id="card-…"` anchors the template puts on a group's heading block. */
function phpAnchors() {
  return [...template.matchAll(/id="(card-[a-z-]+)"/g)].map((match) => match[1])
}

/** `Appearance::RANGE_X` as a pair of numbers. */
function phpRange(name) {
  const match = phpAppearance.match(
    new RegExp(`RANGE_${name} = \\['min' => ([0-9.]+), 'max' => ([0-9.]+)\\]`),
  )
  assert.ok(match, `RANGE_${name} not found in Appearance.php`)
  return { min: Number(match[1]), max: Number(match[2]) }
}

/** One slider of the template's own list: its field, the ends and the step. */
function phpSlider(field) {
  const block = template.match(/{% set sliders = \[([\s\S]*?)\n {16}\] %}/)
  assert.ok(block, 'the Glass sliders list is not in the template')
  const line = block[1]
    .split('\n')
    .find((candidate) => candidate.includes(`field: '${field}'`))
  assert.ok(line, `no slider for ${field} in the template`)
  const step = line.match(/step: ([0-9.]+)/)
  assert.ok(step, `no step for ${field} in the template`)
  return { step: Number(step[1]) }
}

test('the twelve groups are the reference’s, in the reference’s order', () => {
  assert.deepEqual(
    APPEARANCE_GROUPS.map((group) => group.key),
    phpGroupOrder(),
    'appearance.ts and templates/settings/_appearance.html.twig disagree about the groups or their order',
  )
})

test('every heading is the reference’s heading, word for word', () => {
  for (const group of APPEARANCE_GROUPS) {
    const text = catalogueText(group.headingKey)
    assert.ok(text !== null, `${group.headingKey} is not in messages.en.yaml`)
    assert.equal(group.heading, text, `${group.key}: the heading is not the catalogue's`)
  }
})

test('every line under a heading is the reference’s, word for word', () => {
  for (const group of APPEARANCE_GROUPS) {
    if (group.subheadingKey === undefined || group.subheading === undefined) continue
    const text = catalogueText(group.subheadingKey)
    assert.ok(text !== null, `${group.subheadingKey} is not in messages.en.yaml`)
    assert.equal(group.subheading, text, `${group.key}: the subheading is not the catalogue's`)
  }
})

test('the anchors are the reference’s, and the settings tree uses the same ones', () => {
  const ids = APPEARANCE_GROUPS.map((group) => group.id).filter((id) => id !== undefined)
  assert.deepEqual(
    [...ids].sort(),
    phpAnchors().sort(),
    'the page anchor ids and the template’s card-* ids are not the same set',
  )

  // The tree's third level (sections.ts, from SettingsNavigation::TABLE) scrolls
  // to these ids: an anchor the page does not draw is a link that goes nowhere.
  const cards = SETTINGS_CARDS.appearance ?? []
  assert.ok(cards.length > 0, 'sections.ts has no card list for appearance')
  for (const card of cards) {
    assert.ok(
      ids.includes(card.anchor),
      `the tree points at ${card.anchor} and the page does not draw it`,
    )
  }
})

test('the segmented choices are the reference’s options, word for word', () => {
  const check = (label, options, prefix) => {
    for (const option of options) {
      const text = catalogueText(`${prefix}.${option.value}`)
      assert.ok(text !== null, `${prefix}.${option.value} is not in messages.en.yaml`)
      assert.equal(option.label, text, `${label}: the label for ${option.value} is not the catalogue's`)
    }
  }

  check('layout', LAYOUT_OPTIONS, 'settings.appearance.layout')
  check('motion', MOTION_OPTIONS, 'settings.appearance.motion')
  check('typeface', FONT_OPTIONS, 'settings.appearance.typography.font')
  check('action buttons', ACTION_BUTTON_OPTIONS, 'settings.appearance.buttons')
})

test('every density surface is a surface the reference offers one for', () => {
  assert.deepEqual(
    DENSITY_SURFACES.map((surface) => surface.field),
    ['sidebarDensity', 'listDensity', 'readingDensity'],
  )
  for (const surface of DENSITY_SURFACES) {
    const key = surface.field.replace(/Density$/, '')
    assert.equal(
      surface.label,
      catalogueText(`settings.appearance.density.surface.${key}`),
      `${surface.field}: the label is not the catalogue's`,
    )
  }
})

test('the glass sliders keep the ranges and steps the server clamps to', () => {
  assert.deepEqual(
    GLASS_SLIDERS.map((slider) => slider.field),
    ['paneAlpha', 'popoverAlpha', 'paneBlur', 'radius', 'scrimAlpha'],
    'the Glass group is not the reference’s five sliders, in its order',
  )

  const constants = {
    paneAlpha: 'PANE_ALPHA',
    popoverAlpha: 'POPOVER_ALPHA',
    paneBlur: 'PANE_BLUR',
    radius: 'RADIUS',
    scrimAlpha: 'SCRIM_ALPHA',
  }

  for (const slider of GLASS_SLIDERS) {
    const range = phpRange(constants[slider.field])
    assert.equal(slider.min, range.min, `${slider.field}: min is not Appearance::RANGE_*`)
    assert.equal(slider.max, range.max, `${slider.field}: max is not Appearance::RANGE_*`)
    assert.equal(
      slider.step,
      phpSlider(slider.field).step,
      `${slider.field}: step is not the template's step`,
    )
    const label = catalogueText(`settings.appearance.glass.${slider.field}`)
    assert.equal(slider.label, label, `${slider.field}: the label is not the catalogue's`)
    if (slider.hint !== undefined) {
      assert.equal(
        slider.hint,
        catalogueText(`settings.appearance.glass.${slider.field}Hint`),
        `${slider.field}: the hint is not the catalogue's`,
      )
    }
  }
})

test('the text size step is the reference slider’s step', () => {
  const step = template.match(/step="(0\.025)"/)
  assert.ok(step, 'the text-size slider’s step is not in the template')
  assert.equal(FONT_SCALE_STEP, Number(step[1]))
})

test('the accent row is the reference’s eight swatches', () => {
  const hexes = [...template.matchAll(/'#([0-9a-f]{6})'/g)]
    .map((match) => `#${match[1]}`)
    .filter((hex, index, all) => all.indexOf(hex) === index)

  for (const accent of ACCENTS) {
    assert.ok(hexes.includes(accent), `${accent} is not one of the reference's swatches`)
  }
  assert.equal(ACCENTS.length, 8, 'the reference offers eight accent swatches')
})

test('every logo motif carries the reference’s name', () => {
  const block = catalogue.match(/\n {12}motif:\n([\s\S]*?)\n {12}[a-z]/)
  assert.ok(block, 'settings.appearance.logo.motif is not in messages.en.yaml')
  const motifs = [...block[1].matchAll(/^ {16}([a-z-]+):\s*(.*)$/gm)].map((match) => match[1])

  assert.deepEqual(
    Object.keys(MOTIF_NAMES).sort(),
    motifs.sort(),
    'the page names a different set of motifs than the catalogue does',
  )
  for (const [motif, name] of Object.entries(MOTIF_NAMES)) {
    assert.equal(name, catalogueText(`settings.appearance.logo.motif.${motif}`), `${motif}'s name`)
  }
})
