// Parity harness for the Mail accounts screen (#206).
//
//   server/scripts/accounts-parity.sh              starts a stack and runs every section
//   server/scripts/accounts-parity.sh --only list  one section
//   GO_BASE=… node web/e2e/accounts-parity.mjs     against a server already running
//
// The reference is the PHP tree in this repository, never a live PHP session:
// `templates/settings/_accounts.html.twig` for the list, `templates/account/
// _form_modal.html.twig` and `templates/account/_fields.html.twig` for the form,
// and `translations/messages.en.yaml` for every word below. #206 says what that
// screen has and ours does not, and this file is that list, one assertion each:
// the heading, the tab names, the field labels, the button labels, the inline
// bubble, and the list's badges, drag handle and icon actions.
//
// It reads structure and words, not pixels. A label that drifts, a tab that
// loses its name, a control that goes away fails one named assertion, and the
// exit status is non-zero, so a missing piece cannot pass as a difference of
// taste.
//
// Sections: list, modal-imap, modal-oauth, state. Sections before the window is
// opened are read on the accounts page; the modal ones open the Add form.
//
// Env:
//   GO_BASE         the server to drive (default http://127.0.0.1:8099)
//   LOGIN_EMAIL     the owner the proof script made
//   LOGIN_PASSWORD  that owner's password
//   PARITY_ONLY     the section to run, as --only does on the command line
import { chromium } from 'playwright'

const GO = process.env.GO_BASE ?? 'http://127.0.0.1:8099'
const EMAIL = process.env.LOGIN_EMAIL ?? 'accounts-parity-owner@plmail.test'
const PASSWORD = process.env.LOGIN_PASSWORD ?? 'accounts-parity-password-1'

const SECTIONS = ['list', 'modal-imap', 'modal-oauth', 'state']

const asked = process.argv.slice(2)
const onlyAt = asked.indexOf('--only')
const ONLY = onlyAt >= 0 ? asked[onlyAt + 1] : (process.env.PARITY_ONLY ?? 'all')
if (ONLY !== 'all' && !SECTIONS.includes(ONLY)) {
  console.error(`--only wants one of: ${SECTIONS.join(', ')} (got "${ONLY}")`)
  process.exit(2)
}
const wants = (section) => ONLY === 'all' || ONLY === section

const failures = []
const passed = []
function check(name, ok, detail) {
  if (ok) {
    passed.push(name)
    console.log(`ok   ${name}`)
    return
  }
  failures.push(name)
  console.log(`FAIL ${name}${detail === undefined ? '' : ` — ${detail}`}`)
}

const browser = await chromium.launch()
const context = await browser.newContext({ viewport: { width: 1280, height: 1000 } })
const page = await context.newPage()

const thrown = []
page.on('pageerror', (error) => {
  thrown.push(String(error))
  console.log('  [pageerror]', String(error).slice(0, 200))
})

// Every request the screen makes, so "the form never reached the server" is a
// fact this file can state rather than a hope.
const requests = []
page.on('request', (request) => {
  requests.push(`${request.method()} ${new URL(request.url()).pathname}`)
})
const posted = (path) => requests.filter((entry) => entry === `POST ${path}`).length

const value = async (name) => {
  try {
    return await page.locator(`[name="${name}"]`).first().inputValue({ timeout: 3000 })
  } catch {
    return ''
  }
}
const count = (selector) => page.locator(selector).count()
const texts = async (selector) => (await page.locator(selector).allInnerTexts()).map((text) => text.trim())
// flat is the text of a region, whitespace collapsed. A region that is not on
// screen reads as "", so a missing piece fails its assertion instead of
// stopping the run at the first gap.
const flat = async (selector) => {
  try {
    return (await page.locator(selector).first().innerText({ timeout: 3000 })).replace(/\s+/g, ' ').trim()
  } catch {
    return ''
  }
}
const has = (haystack, needle) => haystack.includes(needle)
// The reference draws its group headings in capitals (`uppercase` in the PHP
// template), and innerText reflects that. A heading is the same words either way.
const hasWords = (haystack, needle) => haystack.toLowerCase().includes(needle.toLowerCase())
// clickRole clicks a control by its role and name, and answers whether it was
// there. A control that is missing fails its own assertion, not the run.
const clickRole = async (role, name) => {
  const control = page.getByRole(role, { name, exact: true }).first()
  try {
    await control.click({ timeout: 3000 })
    return true
  } catch {
    return false
  }
}
// attr is one attribute of the first match, or "" when nothing matches, for
// flat's reason: a control that is not on screen fails its assertion.
const attr = async (selector, name) => {
  try {
    return (await page.locator(selector).first().getAttribute(name, { timeout: 3000 })) ?? ''
  } catch {
    return ''
  }
}
const shown = async (selector) => (await count(selector)) > 0
// checked is whether a control exists and is on, and false when it is not there.
const checked = async (selector) => {
  try {
    return await page.locator(selector).first().isChecked({ timeout: 3000 })
  } catch {
    return false
  }
}

// ── Sign in, then walk the avatar's way into Settings → Accounts ────────────
await page.goto(`${GO}/`, { waitUntil: 'domcontentloaded' })
await page.waitForSelector('form.auth-form input[name="email"], button.avatar', { timeout: 20000 })
if ((await count('form.auth-form input[name="email"]')) > 0) {
  await page.locator('form.auth-form input[name="email"]').fill(EMAIL)
  await page.locator('form.auth-form input[name="password"]').fill(PASSWORD)
  await page.locator('form.auth-form button[type="submit"]').click()
}
await page.waitForSelector('button.avatar', { timeout: 20000 })
await page.locator('button.avatar').click()
await page.locator('.user-menu').waitFor({ state: 'visible', timeout: 5000 })
await page.locator('.user-menu-row').filter({ hasText: 'Settings' }).first().click()
await page.waitForURL('**/settings**', { timeout: 20000 })

const area = page.locator('.settings-area').filter({ hasText: 'Mail accounts' }).first()
if ((await area.locator('a.settings-page').first().isVisible()) === false) {
  await area.locator('summary').first().click()
}
await area.locator('a.settings-page').filter({ hasText: 'Accounts' }).first().click()
await page.waitForURL('**/settings/accounts', { timeout: 20000 })
await page.waitForSelector('.account-row', { timeout: 20000 })

// ── The list, as the reference draws it ────────────────────────────────────
if (wants('list')) {
  console.log('\n— list —')
  check('the page heading is "Mail accounts"', (await page.locator('#accounts-head').innerText()).trim() === 'Mail accounts')

  const orderHint = await flat('.account-order-hint')
  check(
    'the order hint says what dragging does',
    has(orderHint, 'The order is how accounts are shown and nothing else') && has(orderHint, 'Primary'),
    `got "${orderHint.slice(0, 160)}"`,
  )

  const rows = await count('.account-row')
  check('every account has a row', rows >= 2, `${rows} rows`)

  const handles = await page.locator('.account-drag-handle').count()
  check('each row carries a drag handle', handles === rows, `${handles} handles for ${rows} rows`)
  const handleTitle = await attr('.account-drag-handle', 'title')
  check('the drag handle is titled "Drag to reorder"', handleTitle === 'Drag to reorder', `got "${handleTitle}"`)

  const up = await count('[aria-label^="Move "][aria-label$=" up the list"]')
  const down = await count('[aria-label^="Move "][aria-label$=" down the list"]')
  check('the keyboard way up is there', up === rows, `${up} of ${rows}`)
  check('the keyboard way down is there', down === rows, `${down} of ${rows}`)

  const dots = await count('.account-status')
  check('each row carries a status dot', dots === rows, `${dots} dots for ${rows} rows`)
  const dotTitle = await attr('.account-status', 'title')
  check('the status dot says which state it is', dotTitle === 'Active' || dotTitle === 'Disabled', `got "${dotTitle}"`)

  const badges = await texts('.account-type')
  check('each row carries a provider badge', badges.length === rows, `${badges.length} of ${rows}: ${badges.join(', ')}`)
  check(
    'a password account is badged with its incoming protocol',
    badges.some((text) => text === 'IMAP' || text === 'POP3' || text === 'JMAP'),
    badges.join(', '),
  )

  const primaries = await texts('.account-badge')
  check('the primary account wears the Primary badge', primaries.includes('Primary'), primaries.join(', '))

  const makePrimary = await page.getByRole('button', { name: 'Make primary' }).count()
  check('a non-primary account offers "Make primary"', makePrimary >= 1, `${makePrimary} buttons`)

  const actions = await page.locator('.account-icon-action').count()
  check('the row actions are icons, one control each', actions >= 6 * rows, `${actions} icon actions for ${rows} rows`)
  // Inside a row, never the settings tree: a nav entry with the same name would
  // let a missing row action pass.
  const inRow = (selector) => page.locator(`.account-row ${selector}`).count()
  for (const label of ['Folders', 'Edit account', 'Remove account']) {
    const found = await inRow(`[aria-label="${label}"]`)
    check(`the row offers "${label}"`, found >= rows, `${found} of ${rows}`)
  }
  const colour = await inRow('[aria-label^="Change the colour of "]')
  check('the row offers the account colour menu', colour === rows, `${colour} of ${rows}`)
  const clock = await inRow('[aria-label^="Checked for new mail every "]')
  check('the row offers the check interval menu', clock === rows, `${clock} of ${rows}`)
  const services = await inRow('[aria-label^="Mail, calendar and contacts for "]')
  check('the row offers the services switch', services === rows, `${services} of ${rows}`)

  const aliasLink = page.locator('.settings-page-body a[href$="/settings/aliases"]').first()
  const links = await aliasLink.count()
  check('the page links to the Aliases subpage', links === 1, `${links} links`)
  if (links === 1) {
    await aliasLink.click()
    await page.waitForURL('**/settings/aliases', { timeout: 20000 })
    check('the Aliases subpage names its heading', (await flat('#aliases-head')) === 'Email addresses', `got "${await flat('#aliases-head')}"`)
    check(
      'the Aliases subpage says what the addresses are for',
      has(await flat('.settings-card-note'), 'Addresses this account sends and receives as.'),
      await flat('.settings-card-note'),
    )
    await page.goBack()
    await page.waitForURL('**/settings/accounts', { timeout: 20000 })
    await page.waitForSelector('.account-row', { timeout: 20000 })
  }
}

// ── The Add form, on its IMAP / SMTP tab ───────────────────────────────────
if (wants('modal-imap') || wants('modal-oauth') || wants('state')) {
  await page.getByRole('button', { name: 'Add account' }).click()
  await page.waitForSelector('#account-panel-password', { timeout: 10000 })
}

if (wants('modal-imap')) {
  console.log('\n— modal: IMAP / SMTP —')
  const tabNames = (await texts('#account-panel-password ~ *, .account-tab, [role="tab"]')).filter((text) => text !== '')
  check('the tabs are named "IMAP / SMTP" and "OAuth"', tabNames.includes('IMAP / SMTP') && tabNames.includes('OAuth'), tabNames.join(' | '))
  check(
    'the IMAP / SMTP tab is the one open',
    (await attr('[role="tab"][aria-selected="true"]', 'aria-selected')) === 'true' &&
      (await flat('#account-tab-password')).length > 0,
  )

  const presetOptions = await texts('[name="preset"] option')
  check('the provider dropdown starts at "Choose a provider…"', presetOptions[0] === 'Choose a provider…', presetOptions.slice(0, 3).join(' | '))
  check('the provider dropdown carries INBOX.LT', presetOptions.includes('INBOX.LT'), presetOptions.join(', '))

  const protocolLabels = (await texts('[name="incomingProtocol"] ~ *')).concat(await texts('label:has([name="incomingProtocol"])'))
  check(
    'the incoming protocol is a control over IMAP, POP3 and JMAP',
    (await count('[name="incomingProtocol"]')) === 3,
    `${await count('[name="incomingProtocol"]')} radios`,
  )
  check(
    'the incoming protocol is labelled "Incoming protocol"',
    hasWords(await flat('.account-protocol'), 'Incoming protocol'),
    protocolLabels.join(' | ').slice(0, 160),
  )
  check('IMAP is the protocol that is chosen', await checked('[name="incomingProtocol"][value="imap"]'))

  const body = await flat('.account-form-body')
  check('the incoming half is headed "Incoming — IMAP"', hasWords(body, 'Incoming — IMAP'), body.slice(0, 80))
  check('the outgoing half is headed "Outgoing — SMTP"', hasWords(body, 'Outgoing — SMTP'), body.slice(0, 80))

  const receive = page.locator('[name="receiving"]')
  check('the incoming half carries a "Receive mail" switch', (await receive.count()) === 1)
  check('that switch is called "Receive mail"', (await attr('[name="receiving"]', 'aria-label')) === 'Receive mail', `got "${await attr('[name="receiving"]', 'aria-label')}"`)
  const send = page.locator('[name="sending"]')
  check('the outgoing half carries a "Send mail" switch', (await send.count()) === 1)
  check('that switch is called "Send mail"', (await attr('[name="sending"]', 'aria-label')) === 'Send mail', `got "${await attr('[name="sending"]', 'aria-label')}"`)

  // The field names, not every label: a label around a select carries its
  // options' words too, so the names are read from the span that holds them.
  const labels = (await texts('#account-panel-password .auth-field > span')).map((text) =>
    text.replace(/\s*\*$/, '').trim(),
  )
  labels.push(...(await texts('#account-panel-password .account-choice-legend')).map((text) => text.trim()))
  // "Incoming protocol" has its own assertion above: it is a legend, drawn in
  // capitals, not a field name.
  for (const label of ['Email address', 'Username', 'Password', 'Host', 'Port', 'Encryption', 'Labels']) {
    check(`the incoming half is labelled "${label}"`, labels.includes(label), labels.join(' | ').slice(0, 200))
  }
  const outgoing = await flat('.account-outgoing')
  for (const label of ['SMTP host', 'SMTP port', 'SMTP encryption']) {
    check(`the outgoing half is labelled "${label}"`, has(outgoing, label), outgoing.slice(0, 200))
  }

  const incomingEncryption = await page.locator('[name="imapEncryption"] option').allInnerTexts()
  check(
    'the encryption select offers SSL / TLS, STARTTLS and None',
    incomingEncryption.map((text) => text.trim()).join(',') === 'SSL / TLS,STARTTLS,None',
    incomingEncryption.join(', '),
  )
  const outgoingEncryption = await page.locator('[name="smtpEncryption"] option').allInnerTexts()
  check(
    'the outgoing encryption select offers the same three',
    outgoingEncryption.map((text) => text.trim()).join(',') === 'STARTTLS,SSL / TLS,None',
    outgoingEncryption.join(', '),
  )

  const labelsChoice = await flat('.account-labels-choice')
  check('the labels choice offers "Only in plMail"', has(labelsChoice, 'Only in plMail'), labelsChoice.slice(0, 200))
  check('the labels choice offers "On the server too"', has(labelsChoice, 'On the server too'), labelsChoice.slice(0, 200))
  check(
    'the labels choice explains what keywords mean',
    has(labelsChoice, 'stored on the server too'),
    labelsChoice.slice(0, 240),
  )

  const gmail = await count('[name="gmailCollectedBy"]')
  check('the Gmail question is asked', gmail === 1, `${gmail} selects`)
  check(
    'the Gmail question is worded as the blank case',
    has(await flat('label:has([name="gmailCollectedBy"])'), "Does Gmail also receive this account's mail?"),
    await flat('label:has([name="gmailCollectedBy"])'),
  )

  check(
    'the sending sign-in waits behind an offer',
    (await page.getByRole('button', { name: 'Use a different username or password for sending' }).count()) === 1,
  )
  check('the sending fields are folded away until it is opened', (await shown('[name="smtpUsername"]')) === false)

  const required = await count('.account-required')
  check('required fields carry an asterisk', required >= 5, `${required} marks`)

  const footer = page.locator('.account-form-footer')
  const footers = await footer.count()
  check('the form has a footer', footers === 1, `${footers} footers`)
  const position = footers === 1 ? await footer.evaluate((element) => getComputedStyle(element).position) : 'none'
  check('the footer stays put while the body scrolls', position === 'sticky' || position === 'fixed', position)
  const order = footers === 1 ? await footer.locator('button').allInnerTexts() : []
  check(
    'Test connection is the secondary button on the left of the footer',
    order[0]?.trim() === 'Test connection',
    order.join(' | '),
  )
  check(
    'Cancel and Save are pinned at the end of the footer',
    order.map((text) => text.trim()).slice(-2).join(',') === 'Cancel,Save',
    order.join(' | '),
  )
}

// ── The Add form, on its OAuth tab ────────────────────────────────────────
if (wants('modal-oauth')) {
  console.log('\n— modal: OAuth —')
  const openedOAuth = await clickRole('tab', 'OAuth')
  check('the OAuth tab can be opened', openedOAuth)
  const oauth = await flat('#account-panel-oauth')

  check('the OAuth tab says no password is stored', has(oauth, 'Sign in with your provider — no password stored.'), oauth.slice(0, 200))
  check('the OAuth tab asks what the account is for', hasWords(oauth, 'Use this account for'), oauth.slice(0, 200))
  for (const service of ['Receive mail', 'Send mail', 'Calendar', 'Contacts', 'Tasks (Microsoft To Do)']) {
    check(`the service list carries "${service}"`, has(oauth, service), service)
  }
  check(
    'each service is its own checkbox',
    (await page.locator('#account-panel-oauth input[type="checkbox"]').count()) === 5,
    `${await page.locator('#account-panel-oauth input[type="checkbox"]').count()} checkboxes`,
  )
  check('there is a "Continue with Google" button', (await page.getByRole('link', { name: 'Continue with Google' }).count()) + (await page.getByRole('button', { name: 'Continue with Google' }).count()) === 1)
  check('there is a "Continue with Microsoft" button', (await page.getByRole('link', { name: 'Continue with Microsoft' }).count()) + (await page.getByRole('button', { name: 'Continue with Microsoft' }).count()) === 1)
}

// ── The state machine: the switch, the preset, and the inline bubble ───────
if (wants('state')) {
  console.log('\n— state —')
  // The OAuth section above may have left that half open; the machine is the same
  // from either starting point.
  await clickRole('tab', 'IMAP / SMTP')
  check('the IMAP / SMTP tab shows the server fields', (await count('[name="imapHost"]')) === 1)
  const oneWay = await clickRole('tab', 'OAuth')
  check('the OAuth tab can be opened', oneWay)
  check('OAuth removes the server fields', (await count('[name="imapHost"]')) === 0)
  const back = await clickRole('tab', 'IMAP / SMTP')
  check('the IMAP / SMTP tab can be opened again', back)
  check('switching back brings the server fields back', (await count('[name="imapHost"]')) === 1)

  const fill = async (selector, text) => {
    try {
      await page.locator(selector).first().fill(text, { timeout: 3000 })
    } catch {
      // A field that is not there fails the assertions that read it back.
    }
  }
  const choose = async (selector, option) => {
    try {
      await page.locator(selector).first().selectOption(option, { timeout: 3000 })
    } catch {
      // Same: the value assertions below carry the failure.
    }
  }
  await fill('[name="imapPassword"]', 'typed-incoming-secret')
  // The outgoing secret lives behind the offer of a second sign-in, as in the
  // reference: opening it is part of the state machine, not a detail of it.
  const opened = await clickRole('button', 'Use a different username or password for sending')
  check('the offer of a second sign-in opens the sending fields', opened && (await count('[name="smtpPassword"]')) === 1)
  await fill('[name="smtpPassword"]', 'typed-outgoing-secret')
  await choose('[name="preset"]', 'inbox-lt')
  const inbox = {
    imapHost: await value('imapHost'),
    imapPort: await value('imapPort'),
    imapEncryption: await value('imapEncryption'),
    smtpHost: await value('smtpHost'),
    smtpPort: await value('smtpPort'),
    smtpEncryption: await value('smtpEncryption'),
  }
  check(
    'the INBOX.LT preset fills both servers, their ports and their encryption',
    inbox.imapHost === 'mail.inbox.lt' &&
      inbox.imapPort === '993' &&
      inbox.imapEncryption === 'ssl' &&
      inbox.smtpHost === 'mail.inbox.lt' &&
      inbox.smtpPort === '465' &&
      inbox.smtpEncryption === 'ssl',
    JSON.stringify(inbox),
  )
  check('the preset never overwrites the typed incoming password', (await value('imapPassword')) === 'typed-incoming-secret')
  check('the preset never overwrites the typed outgoing password', (await value('smtpPassword')) === 'typed-outgoing-secret')

  const before = await count('.account-row')
  const postsBefore = posted('/api/accounts')
  await clickRole('button', 'Save')
  await page.waitForTimeout(500)
  const bubbles = (await texts('.account-field-error')).map((text) => text.trim())
  check(
    'a half-filled form shows the inline bubble instead of a JSON error',
    bubbles.length > 0 && bubbles.every((text) => text === 'Please fill out this field.'),
    bubbles.join(' | ').slice(0, 200),
  )
  check('the refused save sent nothing to the route', posted('/api/accounts') === postsBefore, `${posted('/api/accounts')} posts`)
  check('the refused save added no account', (await count('.account-row')) === before)
  check('no page-level error was raised for the refusal', (await count('.auth-error')) === 0)
}

check('the screen painted without a throw', thrown.length === 0, thrown[0]?.slice(0, 160))

await browser.close()

const total = passed.length + failures.length
console.log(`\n${passed.length}/${total} assertions passed${ONLY === 'all' ? '' : ` (section ${ONLY})`}`)
if (failures.length > 0) {
  console.log(`${failures.length} missing:`)
  for (const name of failures) console.log(`  - ${name}`)
  process.exitCode = 1
}
