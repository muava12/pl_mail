// What Settings → AI says about a feature and an endpoint (#38).
//
//   node --test web/src/settings/ai.test.mjs
//
// The screen's honesty lives in these functions: a feature that cannot run is
// drawn as unusable with the server's own sentence beside it, the person's own
// switch cannot be pressed while the server has the feature off, a partial
// summary says how much it left out, and the token field always starts empty
// because no route can read one back.

import assert from 'node:assert/strict'
import test from 'node:test'

import {
  DEFAULT_FORM,
  PROVIDER_CHOICES,
  addressField,
  addressIsUseable,
  featureOf,
  formOf,
  missingWords,
  prefsBody,
  providersOf,
  saveIsReady,
  searchNotice,
  semanticLabel,
  summaryNote,
  switchDisabled,
  switchNote,
  whyUnusable,
} from './ai.ts'

function config(overrides = {}) {
  return {
    enabled: false,
    provider: 'openai',
    baseUrl: '',
    hasKey: false,
    chatModel: '',
    embeddingModel: '',
    searchEnabled: false,
    summaryEnabled: false,
    minSimilarity: 0.42,
    queryInstruction: '',
    missing: ['baseUrl', 'chatModel', 'embeddingModel'],
    ...overrides,
  }
}

function feature(overrides = {}) {
  return {
    feature: 'search',
    label: 'Search by meaning',
    server: false,
    personal: true,
    usable: false,
    problem: 'off',
    sentence: 'Search by meaning is switched off for this server. An administrator turns it on in Settings → AI.',
    ...overrides,
  }
}

function screen(overrides = {}) {
  return {
    config: config(),
    operator: false,
    features: [feature(), feature({ feature: 'summary', label: 'Summarise a conversation' })],
    ...overrides,
  }
}

test('a feature that is off is drawn as off, with the server sentence', () => {
  const off = feature()
  assert.equal(whyUnusable(off), off.sentence)
  assert.equal(switchDisabled(off), true)
  assert.match(switchNote(off), /Off for this server/)
})

test('a half-configured feature cannot be switched on and says why', () => {
  const half = feature({ server: true, usable: false, problem: 'not_configured', sentence: 'still to set up' })
  assert.equal(switchDisabled(half), true)
  assert.match(switchNote(half), /has not finished setting it up/)
})

test('the person own off is theirs to undo', () => {
  const mine = feature({ server: true, personal: false, usable: false, problem: 'personal_off' })
  assert.equal(switchDisabled(mine), false)
  assert.match(switchNote(mine), /your own switch/)
  assert.equal(whyUnusable(feature({ server: true, personal: true, usable: true, problem: undefined })), null)
})

test('a feature the server did not report is not drawn as working', () => {
  assert.equal(featureOf(screen(), 'summary').feature, 'summary')
  assert.equal(featureOf(screen({ features: [] }), 'search'), null)
  assert.match(whyUnusable(null), /did not report this feature/)
  assert.equal(switchDisabled(null), true)
})

test('the form starts with an empty token field even when one is stored', () => {
  const stored = formOf(config({ baseUrl: 'http://model.test/v1', hasKey: true, chatModel: 'chat' }))
  assert.equal(stored.apiKey, '')
  assert.equal(stored.hasKey, undefined)
  assert.equal(stored.baseUrl, 'http://model.test/v1')
  assert.equal(DEFAULT_FORM.apiKey, '')
})

test('save needs a dialable address and nothing more', () => {
  assert.equal(saveIsReady({ ...DEFAULT_FORM, baseUrl: '' }), false)
  assert.equal(saveIsReady({ ...DEFAULT_FORM, baseUrl: '192.168.1.9:11434' }), false)
  assert.equal(saveIsReady({ ...DEFAULT_FORM, baseUrl: 'http://192.168.1.9:11434/v1' }), true)
  assert.equal(addressIsUseable(' https://model.example.test/v1 '), true)
})

test('the missing fields are named in the words a person acts on', () => {
  assert.deepEqual(missingWords(['baseUrl', 'embeddingModel']), [
    'the endpoint address',
    'an embedding model, for search by meaning',
  ])
  assert.deepEqual(missingWords(['somethingNew']), ['somethingNew'])
})

test('a partial summary says how much it left out', () => {
  assert.equal(summaryNote({ summary: 'a\nb', partial: false, omitted: 0, fingerprint: 'x' }), null)
  assert.match(
    summaryNote({ summary: 'a', partial: true, omitted: 34, fingerprint: 'x' }),
    /leaves out 34 messages from the middle/,
  )
  assert.match(
    summaryNote({ summary: 'a', partial: true, omitted: 1, fingerprint: 'x' }),
    /leaves out 1 message from the middle/,
  )
  assert.match(summaryNote({ summary: 'a', partial: true, omitted: 0, fingerprint: 'x' }), /too long to send whole/)
})

test('a semantic pass that did not run prints the server reason, never an empty list', () => {
  assert.equal(searchNotice({ hits: [] }), null)
  assert.match(
    searchNotice({ skipped: 'off', sentence: 'Search by meaning is switched off for this server.', hits: [] }),
    /switched off/,
  )
  assert.match(searchNotice({ skipped: 'query_too_short', hits: [] }), /did not run/)
})

test('semantic matches are labelled as such and counted', () => {
  const hit = { messageId: 1, subject: 'Invoice', from: 'a@b', date: '2026-03-01T00:00:00Z', score: 0.7, match: 'semantic' }
  assert.match(semanticLabel({ hits: [hit] }), /1 match by meaning, after the exact matches/)
  assert.match(semanticLabel({ hits: [hit, { ...hit, messageId: 2 }] }), /2 matches by meaning/)
  assert.equal(semanticLabel({ hits: [] }), 'No matches by meaning.')
  assert.equal(hit.match, 'semantic')
})

test('the form carries the dialect, and a row with none means the compatible one', () => {
  assert.equal(formOf(config({ provider: 'ollama' })).provider, 'ollama')
  assert.equal(formOf(config({ provider: undefined })).provider, 'openai')
  assert.equal(DEFAULT_FORM.provider, 'openai')
  assert.deepEqual(
    PROVIDER_CHOICES.map((choice) => choice.value),
    ['openai', 'ollama'],
  )
})

test('the select offers the server list, and its own two when the server sent none', () => {
  assert.deepEqual(providersOf(config({ providers: [{ value: 'ollama', label: 'Ollama (its own API)' }] })), [
    { value: 'ollama', label: 'Ollama (its own API)' },
  ])
  assert.deepEqual(
    providersOf(config()).map((choice) => choice.value),
    ['openai', 'ollama'],
  )
})

test('the address field says what each dialect expects of it', () => {
  assert.match(addressField('openai').label, /version segment/)
  assert.match(addressField('openai').placeholder, /\/v1$/)
  assert.match(addressField('ollama').label, /no \/v1/)
  assert.match(addressField('ollama').placeholder, /:11434$/)
})

test('the person switches travel as two booleans', () => {
  assert.deepEqual(prefsBody(true, false), { search: true, summary: false })
})
