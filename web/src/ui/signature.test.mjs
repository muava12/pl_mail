// What the thread view says about a signature. The server decides the state;
// these cases pin the words, and that a plain message says nothing at all.
import assert from 'node:assert/strict'
import test from 'node:test'

import { fingerprintGroups, signatureOf } from './signature.ts'

const signed = {
  fromAddress: 'ada@nordwerk.test',
  crypto: 'pgp_signed',
  signatureState: 'valid',
  signer: '9f2c4a17d0b83e5614cd9a7f0b2e8c34a5d61f70',
}

test('a plain message has no badge', () => {
  assert.equal(signatureOf({ fromAddress: 'bo@hafenkran.test', crypto: null, signatureState: null, signer: null }), null)
})

test('a verified message names the signer address, and keeps the key in the title', () => {
  const verdict = signatureOf(signed)
  assert.equal(verdict.state, 'valid')
  assert.equal(verdict.label, 'Signed by ada@nordwerk.test')
  assert.match(verdict.detail, /checks out/)
  assert.match(verdict.fingerprint, /^9F2C 4A17 D0B8 3E56 14CD 9A7F 0B2E 8C34 A5D6 1F70$/)
})

test('a tampered message says the signature does not match', () => {
  const verdict = signatureOf({ ...signed, signatureState: 'invalid' })
  assert.equal(verdict.state, 'invalid')
  assert.equal(verdict.label, 'Signature does not match')
  assert.match(verdict.detail, /changed or is not from the sender/)
})

test('an unknown key is never drawn as verified', () => {
  const verdict = signatureOf({ ...signed, signatureState: 'unknown_key' })
  assert.equal(verdict.state, 'unknown_key')
  assert.equal(verdict.label, 'Unknown signing key')
  assert.doesNotMatch(verdict.label, /Signed by/)
})

test('a signed message the check has not run on reads as unchecked', () => {
  const verdict = signatureOf({ ...signed, signatureState: null })
  assert.equal(verdict.state, 'pending')
  assert.equal(verdict.label, 'Signature not checked')
})

test('the states the PHP side can write are drawn too', () => {
  assert.equal(signatureOf({ ...signed, signatureState: 'untrusted' }).state, 'untrusted')
  assert.equal(signatureOf({ ...signed, signatureState: 'key_changed' }).state, 'key_changed')
})

test('an S/MIME signer address is shown as it was stored', () => {
  assert.equal(fingerprintGroups('ada@nordwerk.test'), 'ada@nordwerk.test')
})
