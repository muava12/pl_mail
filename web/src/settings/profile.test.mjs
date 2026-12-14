// Settings → Profile (#159): what the form means, without a browser.
//
//   node --test web/src/settings/profile.test.mjs
//
// The reference's profile form is three fields (src/Form/User/ProfileType.php):
// two names, which are NOT NULL columns, and a picture, which is optional. Three
// things follow, and each is why a test is worth its place:
//
//   1. A name that is only spaces is empty. It would be stored as an empty NOT
//      NULL column, so the screen refuses it first, in the reference's words.
//   2. An empty picture field means "keep the one I have". Removal is a tick of
//      its own; a filed picture and the tick cannot both be sent.
//   3. The picture is refused before it is uploaded when it is not one of the four
//      types, or is over 4 MB. The server sniffs the bytes as well, and this is
//      the sentence a person reads instead of waiting for a round trip.

import assert from 'node:assert/strict'
import test from 'node:test'

import {
  AVATAR_ACCEPT,
  AVATAR_MAX_BYTES,
  blankProfile,
  nameProblem,
  pictureProblem,
  profileForm,
  signatureForm,
} from './profile.ts'

test('the picture field offers the four types the server keeps', () => {
  assert.equal(AVATAR_ACCEPT, 'image/png,image/jpeg,image/gif,image/webp')
})

test('a page that has not read a row invents nothing', () => {
  assert.deepEqual(blankProfile(), { nameFirst: '', nameLast: '', hasAvatar: false, hasSignature: false })
})

test('a name is refused when it is empty, spaces, or too long', () => {
  assert.equal(nameProblem('Ada', 'Lovelace'), '')

  const missing = 'A first name and a last name are both needed.'
  assert.equal(nameProblem('', 'Lovelace'), missing)
  assert.equal(nameProblem('Ada', '   '), missing)

  assert.equal(nameProblem('a'.repeat(256), 'Lovelace'), 'A name holds at most 255 characters.')
})

test('the profile form carries the trimmed names, and no picture unless one was filed', () => {
  const plain = profileForm({ nameFirst: ' Ada ', nameLast: 'Lovelace ' }, null, false)
  assert.equal(plain.get('nameFirst'), 'Ada')
  assert.equal(plain.get('nameLast'), 'Lovelace')
  assert.equal(plain.get('avatar'), null, 'an empty field must not replace the picture')
  assert.equal(plain.get('removeAvatar'), null, 'removal is only sent when it was ticked')
})

test('removing the picture is a tick of its own', () => {
  const removed = profileForm({ nameFirst: 'Ada', nameLast: 'Lovelace' }, null, true)
  assert.equal(removed.get('removeAvatar'), '1')
})

test('a filed picture is sent, and removing the old one is not sent beside it', () => {
  const picture = new File([new Uint8Array([1, 2, 3])], 'me.png', { type: 'image/png' })
  const body = profileForm({ nameFirst: 'Ada', nameLast: 'Lovelace' }, picture, true)

  assert.equal(body.get('removeAvatar'), null, 'a new picture and its removal cannot both be meant')
  const sent = body.get('avatar')
  assert.ok(sent instanceof File, 'the field must be a file, not a string path')
  assert.equal(sent.name, 'me.png')
})

test('a picture that is not one of the four types is refused before it is sent', () => {
  const text = new File(['notes'], 'notes.txt', { type: 'text/plain' })
  assert.equal(
    pictureProblem(text),
    'That file is not a picture plMail can use. Pick a PNG, JPEG, GIF or WebP.',
  )
})

test('a picture over the ceiling is refused before it is sent', () => {
  const big = new File([new Uint8Array(AVATAR_MAX_BYTES + 1)], 'huge.png', { type: 'image/png' })
  assert.equal(pictureProblem(big), 'That picture is larger than 4 MB. Pick a smaller one.')

  const fits = new File([new Uint8Array(16)], 'ok.png', { type: 'image/png' })
  assert.equal(pictureProblem(fits), '')
})

test('the signature form is the pad PNG and nothing else', () => {
  const pad = new Blob([new Uint8Array([137, 80, 78, 71])], { type: 'image/png' })
  const body = signatureForm(pad)

  assert.equal(body.get('nameFirst'), null)
  const sent = body.get('signature')
  assert.ok(sent instanceof File, 'the signature must arrive as a file')
  assert.equal(sent.type, 'image/png')
})
