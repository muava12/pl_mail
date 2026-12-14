// The Add form's preset table and its refusals (#204).
//
//   node --test web/src/settings/accounts.test.mjs
//
// The point of #204 is that the form is not invented: the reference's
// `config/mail_presets.yaml` carries one entry per provider with both servers,
// their ports and their encryption, and `src/Form/AccountType.php` refuses a
// half-filled form with a sentence per field. So this test reads both sides — the
// table in `accounts.ts` and the words in `server/internal/auth/account_settings.go`
// — and fails when the form's own copy of them drifts.

import assert from 'node:assert/strict'
import { readFileSync } from 'node:fs'
import test from 'node:test'

import {
  ACCOUNT_MESSAGES,
  EMPTY_FIELD_MESSAGE,
  CUSTOM,
  CUSTOM_NAME,
  PRESETS,
  TLS_OPTIONS,
  applyPreset,
  fieldForMessage,
  presetFor,
  presetForAddress,
  presetGroups,
  tlsForSubmissionPort,
  tlsLabel,
  screenIssues,
  validateAccount,
} from './accounts.ts'

/**
 * blankAccount is the form the screen starts from (`api.ts`), spelled out here
 * because that module talks to the server and a node test has no fetch. The values
 * are the ones a fresh form carries: IMAP on 993 over TLS, submission on 587 with
 * STARTTLS, and every text field empty.
 */
function blankAccount() {
  return {
    label: '',
    email: '',
    incomingProtocol: 'imap',
    imapHost: '',
    imapPort: 993,
    imapEncryption: 'ssl',
    imapUsername: '',
    imapPassword: '',
    smtpHost: '',
    smtpPort: 587,
    smtpEncryption: 'starttls',
    smtpUsername: '',
    smtpPassword: '',
    receiving: true,
    sending: true,
    calendar: true,
    contacts: true,
    tasks: false,
    labelsAsKeywords: 'local',
    gmailCollectedBy: 0,
    separateSending: false,
  }
}

const GO = new URL('../../../server/internal/auth/account_settings.go', import.meta.url)
const TLS = TLS_OPTIONS.map((option) => option.value)

// Every preset fills both halves: a host, a port and a transport, each one a value
// the account column can store. A preset with a hole in it would leave a field the
// person then has to guess at, which is the typing the table exists to save.
test('every preset names both servers, their ports and their transports', () => {
  assert.ok(PRESETS.length >= 6, 'the ticket names six providers')

  for (const preset of PRESETS) {
    assert.equal(typeof preset.key, 'string')
    assert.ok(preset.key !== CUSTOM, `${preset.key} must not use the Custom key`)
    assert.ok(preset.name.trim() !== '', `${preset.key} has no name`)
    assert.ok(preset.group.trim() !== '', `${preset.key} has no group`)

    for (const side of ['imap', 'smtp']) {
      const server = preset[side]
      assert.ok(server, `${preset.key} has no ${side} server`)
      assert.match(server.host, /^[a-z0-9.-]+$/i, `${preset.key} ${side} host reads as ${server.host}`)
      assert.ok(
        Number.isInteger(server.port) && server.port >= 1 && server.port <= 65535,
        `${preset.key} ${side} port reads as ${server.port}`,
      )
      assert.ok(TLS.includes(server.tls), `${preset.key} ${side} tls reads as ${server.tls}`)
    }

    // The outgoing transport is what the port means, so the table cannot claim a
    // mode the server would derive differently for the same port.
    assert.equal(
      preset.smtp.tls,
      tlsForSubmissionPort(preset.smtp.port),
      `${preset.key} smtp tls ${preset.smtp.tls} disagrees with port ${preset.smtp.port}`,
    )
    // Every one of these providers answers IMAP on 993 over implicit TLS.
    assert.equal(preset.imap.port, 993, `${preset.key} imap port is not 993`)
    assert.equal(preset.imap.tls, 'ssl', `${preset.key} imap tls is not ssl`)
  }
})

// The six providers the ticket names, and INBOX.LT's two servers on the ports it
// answers on. A key is what the dropdown's value is, so two entries with one key
// would make the dropdown pick the wrong provider.
test('the named providers are all there, once each, with their own servers', () => {
  const keys = PRESETS.map((preset) => preset.key)
  assert.equal(new Set(keys).size, keys.length, 'a key appears twice')

  for (const key of ['gmail', 'outlook', 'yahoo', 'icloud', 'fastmail', 'inbox-lt']) {
    assert.ok(presetFor(key), `${key} is missing from the table`)
  }

  assert.deepEqual(presetFor('inbox-lt').imap, { host: 'mail.inbox.lt', port: 993, tls: 'ssl' })
  assert.deepEqual(presetFor('inbox-lt').smtp, { host: 'mail.inbox.lt', port: 465, tls: 'ssl' })

  // 465 is implicit TLS and 587 upgrades, which is what each provider answers on.
  assert.equal(presetFor('gmail').smtp.port, 587)
  assert.equal(presetFor('gmail').smtp.tls, 'starttls')
  assert.equal(presetFor('fastmail').smtp.port, 465)
  assert.equal(presetFor('fastmail').smtp.tls, 'ssl')
  assert.equal(presetFor('yahoo').smtp.tls, 'ssl')
})

// The dropdown opens on the reference's own placeholder, then the providers
// grouped, which is the shape the reference's ChoiceType is read out as (#206).
test('the dropdown offers the placeholder and then every provider exactly once', () => {
  assert.equal(CUSTOM_NAME, 'Choose a provider…')
  assert.equal(presetFor(CUSTOM), null, 'Custom is not a row in the table')

  const offered = presetGroups().flatMap((group) => group.presets.map((preset) => preset.key))
  assert.deepEqual([...offered].sort(), PRESETS.map((preset) => preset.key).sort())
})

// A preset overwrites the servers and never a typed password. Picking the wrong
// provider first, then the right one, still sends the secret that was typed.
test('a preset fills the servers and leaves the passwords alone', () => {
  const typed = { ...blankAccount(), imapPassword: 'incoming-secret', smtpPassword: 'outgoing-secret' }
  const filled = applyPreset(typed, 'inbox-lt')

  assert.equal(filled.imapHost, 'mail.inbox.lt')
  assert.equal(filled.imapPort, 993)
  assert.equal(filled.imapEncryption, 'ssl')
  assert.equal(filled.smtpHost, 'mail.inbox.lt')
  assert.equal(filled.smtpPort, 465)
  assert.equal(filled.smtpEncryption, 'ssl')
  assert.equal(filled.imapPassword, 'incoming-secret')
  assert.equal(filled.smtpPassword, 'outgoing-secret')

  // Custom fills nothing, and a stale key is not a preset either.
  assert.deepEqual(applyPreset(typed, CUSTOM), typed)
  assert.deepEqual(applyPreset(typed, 'no-such-provider'), typed)
})

// The address recognises its provider, which is what the screen does when the
// field is left empty until somebody types their mail address.
test('an address names its provider, and an unknown one names none', () => {
  assert.equal(presetForAddress('someone@gmail.com').key, 'gmail')
  assert.equal(presetForAddress('Someone@INBOX.LT').key, 'inbox-lt')
  assert.equal(presetForAddress('someone@example.test'), null)
  assert.equal(presetForAddress('not-an-address'), null)
})

// The refusals are the server's words, character for character. This is the test
// that fails when one side is edited and the other is not: the screen prints these
// sentences under the field, and the route answers the same string.
test('every refusal is the sentence the Go route answers', () => {
  const go = readFileSync(GO, 'utf8')

  const expected = {
    email: 'Enter the email address of the account, for example you@example.com.',
    imapHost: 'Enter the address of the incoming mail server, for example mail.example.com.',
    imapUsername: 'Enter the username the incoming mail server knows you by.',
    smtpHost: 'Enter the address of the outgoing mail server, for example mail.example.com.',
    imapPort: 'The incoming port must be a number between 1 and 65535.',
    smtpPort: 'The outgoing port must be a number between 1 and 65535.',
    imapEncryption: 'The incoming TLS mode must be SSL/TLS, STARTTLS or None.',
    smtpEncryption: 'The outgoing TLS mode must be SSL/TLS, STARTTLS or None.',
    incomingProtocol:
      'This server reads incoming mail over IMAP only. POP3 and JMAP accounts are not supported yet.',
  }
  assert.deepEqual(ACCOUNT_MESSAGES, expected)

  for (const [field, sentence] of Object.entries(expected)) {
    assert.ok(go.includes(sentence), `${field}'s sentence is not in account_settings.go`)
  }
})

// A blank form is refused field by field, and only the fields that are missing: the
// screen shows each sentence under its own input.
test('a blank form names every required field, and a filled one names none', () => {
  const refused = validateAccount(blankAccount())
  assert.deepEqual(Object.keys(refused).sort(), ['email', 'imapHost', 'imapUsername', 'smtpHost'])
  assert.equal(refused.imapHost, ACCOUNT_MESSAGES.imapHost)

  const filled = {
    ...blankAccount(),
    email: 'owner@example.test',
    imapHost: 'mail.inbox.lt',
    imapUsername: 'owner@inbox.lt',
    smtpHost: 'mail.inbox.lt',
  }
  assert.deepEqual(validateAccount(filled), {})

  // A port the socket cannot open, and a transport that is none of the three.
  assert.deepEqual(Object.keys(validateAccount({ ...filled, smtpPort: 70000 })), ['smtpPort'])
  assert.deepEqual(Object.keys(validateAccount({ ...filled, imapEncryption: 'ssl-ish' })), ['imapEncryption'])
})

// The route answers one sentence, never a map. The screen puts it back under the
// field it is about, and leaves a sentence it does not know as a page-level error.
test('a refusal is matched back to its field', () => {
  assert.equal(fieldForMessage(ACCOUNT_MESSAGES.smtpHost), 'smtpHost')
  assert.equal(fieldForMessage('The server answered 500. Try again.'), null)
})

// The list and the dropdown name a stored mode the same way.
test('a transport is named in the words of the dropdown', () => {
  assert.equal(tlsLabel('ssl'), 'SSL / TLS')
  assert.equal(tlsLabel('starttls'), 'STARTTLS')
  assert.equal(tlsLabel('none'), 'None')
  assert.equal(tlsLabel(''), 'SSL / TLS')
})


// What the screen shows under a refused field (#206). A field left empty gets the
// browser's own sentence, which is what the reference's form shows because its
// inputs carry `required`; a value the route refuses keeps the route's words.
test('an empty field gets the browser sentence, a wrong value the route sentence', () => {
  const empty = screenIssues(blankAccount())
  assert.equal(EMPTY_FIELD_MESSAGE, 'Please fill out this field.')
  assert.deepEqual(empty, {
    email: EMPTY_FIELD_MESSAGE,
    imapHost: EMPTY_FIELD_MESSAGE,
    imapUsername: EMPTY_FIELD_MESSAGE,
    smtpHost: EMPTY_FIELD_MESSAGE,
  })

  const wrong = screenIssues({
    ...blankAccount(),
    email: 'owner@example.test',
    imapHost: 'mail.inbox.lt',
    imapUsername: 'owner@inbox.lt',
    smtpHost: 'mail.inbox.lt',
    smtpPort: 70000,
  })
  assert.deepEqual(wrong, { smtpPort: ACCOUNT_MESSAGES.smtpPort })
})
