// What Settings → Integrations says about a provider (#94).
//
//   node --test web/src/settings/integrations.test.mjs
//
// The screen's honesty lives in these functions: the Connect button is disabled
// exactly while a credential is missing, the sentence beside it names the missing
// field, and the secret field starts empty because no route can read one back.

import assert from 'node:assert/strict'
import test from 'node:test'

import {
  formOf,
  joinWords,
  linkedLine,
  returnBanner,
  saveIsReady,
  whyConnectIsBlocked,
} from './integrations.ts'

function provider(overrides = {}) {
  return {
    provider: 'google',
    label: 'Google',
    consoleUrl: 'https://console.cloud.google.com/auth/clients',
    clientId: '',
    hasClientSecret: false,
    configured: false,
    missing: ['clientId', 'clientSecret'],
    redirectUri: 'https://mail.example.test/oauth/callback/google',
    linked: null,
    ...overrides,
  }
}

test('an unconfigured provider disables Connect and says what is missing', () => {
  const reason = whyConnectIsBlocked(provider())
  assert.equal(reason, 'Save the client ID and client secret first.')
})

test('one missing field is named alone, and a configured provider blocks nothing', () => {
  assert.equal(
    whyConnectIsBlocked(provider({ clientId: 'id', missing: ['clientSecret'] })),
    'Save the client secret first.',
  )
  assert.equal(whyConnectIsBlocked(provider({ configured: true, missing: [] })), null)
})

test('a provider with no reason given still blocks, with a sentence of its own', () => {
  // The disabled state must not depend on the missing list being populated: a
  // configured:false with no fields named is still not connectable.
  assert.equal(
    whyConnectIsBlocked(provider({ missing: [] })),
    'Google is not set up yet on this server.',
  )
})

test('the form starts from the stored client ID and an empty secret', () => {
  const form = formOf(provider({ clientId: 'id.apps.googleusercontent.com', hasClientSecret: true }))
  assert.equal(form.clientId, 'id.apps.googleusercontent.com')
  assert.equal(form.clientSecret, '')
})

test('Save needs a client ID and nothing else', () => {
  assert.equal(saveIsReady({ clientId: '', clientSecret: 'x' }), false)
  assert.equal(saveIsReady({ clientId: '   ', clientSecret: 'x' }), false)
  assert.equal(saveIsReady({ clientId: 'id', clientSecret: '' }), true)
})

test('a list of words reads as a sentence', () => {
  assert.equal(joinWords([]), '')
  assert.equal(joinWords(['client ID']), 'client ID')
  assert.equal(joinWords(['client ID', 'client secret']), 'client ID and client secret')
  assert.equal(joinWords(['a', 'b', 'c']), 'a, b and c')
})

test('a linked account is reported with the name the provider gave', () => {
  assert.equal(linkedLine(provider()), '')
  const line = linkedLine(
    provider({ linked: { account: 'owner@gmail.test', connectedAt: '2026-02-03T04:05:06Z' } }),
  )
  assert.match(line, /^Connected as owner@gmail\.test, since /)
})

test('the callback banner confirms a link and repeats a provider refusal', () => {
  const linked = returnBanner(new URLSearchParams('integration=google&linked=owner%40gmail.test'))
  assert.equal(linked.linked, 'Google is connected as owner@gmail.test.')
  assert.equal(linked.problem, '')

  const refused = returnBanner(new URLSearchParams('integrationError=The+provider+refused+it.'))
  assert.equal(refused.problem, 'The provider refused it.')
  assert.equal(refused.linked, '')

  const plain = returnBanner(new URLSearchParams(''))
  assert.deepEqual(plain, { linked: '', problem: '' })
})
