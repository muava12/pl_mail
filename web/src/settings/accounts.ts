/*
 * The Add account form's own rules (#204): the provider presets, the TLS modes,
 * and the sentences that name a field the save will refuse.
 *
 * The shape follows the reference. `config/mail_presets.yaml` in the PHP tree is
 * the table there, with one entry per provider carrying the incoming and the
 * outgoing server, its port and its encryption, plus the domains that recognise it
 * from a typed address; `src/Form/AccountType.php` draws the dropdown from it and
 * `assets/controllers/settings--imap-preset_controller.js` fills the fields. This
 * file is those three jobs in one place, and the same keys, so a provider added on
 * either side is added once.
 *
 * Two rules the screen depends on. A preset overwrites the servers and never a
 * typed password, because a person who picked the wrong provider first has still
 * typed the right secret. And the refusal sentences are the server's own words
 * (`server/internal/auth/account_settings.go`): the form prints them under the
 * field, so `validateAccount` and the route can never say different things about
 * the same half-filled form. `accounts.test.mjs` reads that Go file and fails when
 * one of them drifts.
 */
import type { AccountForm } from './api'

/** The three transports the account column stores. */
export type TLS = 'ssl' | 'starttls' | 'none'

/** The dropdown's labels, in the reference's order. */
export const TLS_OPTIONS = [
  { value: 'ssl', label: 'SSL / TLS' },
  { value: 'starttls', label: 'STARTTLS' },
  { value: 'none', label: 'None' },
] as const

/**
 * The outgoing dropdown's order, which is the reference's own: STARTTLS first,
 * because that is what most submission ports speak, then implicit TLS, then none.
 */
export const SMTP_TLS_OPTIONS = [
  { value: 'starttls', label: 'STARTTLS' },
  { value: 'ssl', label: 'SSL / TLS' },
  { value: 'none', label: 'None' },
] as const

/** One side of a provider: the server, the port, and how its socket is opened. */
export type PresetServer = { host: string; port: number; tls: TLS }

/** One provider. `domains` is what recognises it from a typed address. */
export type MailPreset = {
  key: string
  name: string
  group: string
  note?: string
  domains: string[]
  imap: PresetServer
  smtp: PresetServer
}

/** The key of the entry that fills nothing: every field stays as typed. */
export const CUSTOM = 'custom'
/** The first entry of the dropdown, in the reference's words: picking it fills nothing. */
export const CUSTOM_NAME = 'Choose a provider…'

/**
 * PRESETS is the table the dropdown draws. The six providers the ticket names, and
 * INBOX.LT, which the reference does not carry: its servers answer on the ports a
 * preset exists to save typing.
 */
export const PRESETS: MailPreset[] = [
  {
    key: 'gmail',
    name: 'Gmail',
    group: 'International',
    note: 'Gmail wants an app password. Prefer the OAuth tab.',
    domains: ['gmail.com', 'googlemail.com'],
    imap: { host: 'imap.gmail.com', port: 993, tls: 'ssl' },
    smtp: { host: 'smtp.gmail.com', port: 587, tls: 'starttls' },
  },
  {
    key: 'outlook',
    name: 'Outlook / Microsoft 365',
    group: 'International',
    note: 'Microsoft has disabled basic auth for most tenants. Use the OAuth tab.',
    domains: ['outlook.com', 'outlook.de', 'hotmail.com', 'hotmail.de', 'live.com', 'live.de', 'msn.com'],
    imap: { host: 'outlook.office365.com', port: 993, tls: 'ssl' },
    smtp: { host: 'smtp-mail.outlook.com', port: 587, tls: 'starttls' },
  },
  {
    key: 'yahoo',
    name: 'Yahoo Mail',
    group: 'International',
    note: 'Yahoo wants an app password.',
    domains: ['yahoo.com', 'yahoo.de', 'ymail.com', 'rocketmail.com'],
    imap: { host: 'imap.mail.yahoo.com', port: 993, tls: 'ssl' },
    smtp: { host: 'smtp.mail.yahoo.com', port: 465, tls: 'ssl' },
  },
  {
    key: 'icloud',
    name: 'iCloud Mail',
    group: 'International',
    note: 'iCloud wants an app-specific password.',
    domains: ['icloud.com', 'me.com', 'mac.com'],
    imap: { host: 'imap.mail.me.com', port: 993, tls: 'ssl' },
    smtp: { host: 'smtp.mail.me.com', port: 587, tls: 'starttls' },
  },
  {
    key: 'fastmail',
    name: 'Fastmail',
    group: 'International',
    note: 'Fastmail wants an app password.',
    domains: ['fastmail.com', 'fastmail.fm'],
    imap: { host: 'imap.fastmail.com', port: 993, tls: 'ssl' },
    smtp: { host: 'smtp.fastmail.com', port: 465, tls: 'ssl' },
  },
  {
    key: 'inbox-lt',
    name: 'INBOX.LT',
    group: 'International',
    note: 'INBOX.LT answers on mail.inbox.lt for both halves.',
    domains: ['inbox.lt'],
    imap: { host: 'mail.inbox.lt', port: 993, tls: 'ssl' },
    smtp: { host: 'mail.inbox.lt', port: 465, tls: 'ssl' },
  },
]

/** presetFor answers the entry a key names, or null for Custom and for a stale key. */
export function presetFor(key: string): MailPreset | null {
  return PRESETS.find((preset) => preset.key === key) ?? null
}

/** presetGroups is the dropdown's shape: Custom first, then the providers by group. */
export function presetGroups(): { group: string; presets: MailPreset[] }[] {
  const groups = new Map<string, MailPreset[]>()
  for (const preset of PRESETS) {
    const list = groups.get(preset.group) ?? []
    list.push(preset)
    groups.set(preset.group, list)
  }
  return [...groups.entries()]
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([group, presets]) => ({ group, presets }))
}

/**
 * presetForAddress answers the provider a typed address belongs to. The reference
 * detects it the same way, from the domain, and only ever as a starting point: the
 * dropdown stays the person's to change.
 */
export function presetForAddress(address: string): MailPreset | null {
  const at = address.lastIndexOf('@')
  if (at < 0) return null
  const domain = address.slice(at + 1).trim().toLowerCase()
  if (domain === '') return null
  return PRESETS.find((preset) => preset.domains.includes(domain)) ?? null
}

/**
 * tlsForSubmissionPort is the transport a submission port means on its own: 465 is
 * implicit TLS, and every other submission port upgrades with STARTTLS. It is the
 * server's own default (`submissionEncryption`), kept here so the table can be
 * checked against it.
 */
export function tlsForSubmissionPort(port: number): TLS {
  return port === 465 ? 'ssl' : 'starttls'
}

/** tlsLabel is how the dropdown or the list names a stored mode. */
export function tlsLabel(tls: string): string {
  return TLS_OPTIONS.find((option) => option.value === tls)?.label ?? 'SSL / TLS'
}

/**
 * applyPreset is the dropdown's whole behaviour. A preset replaces the servers,
 * their ports and their transports; everything a person typed by hand stays. A
 * password is never read or written here, which is the rule the screen is built on:
 * picking the wrong provider first must not cost the secret.
 */
export function applyPreset(form: AccountForm, key: string): AccountForm {
  const preset = presetFor(key)
  if (preset === null) return form
  return {
    ...form,
    imapHost: preset.imap.host,
    imapPort: preset.imap.port,
    imapEncryption: preset.imap.tls,
    smtpHost: preset.smtp.host,
    smtpPort: preset.smtp.port,
    smtpEncryption: preset.smtp.tls,
  }
}

/** The fields the form can name in a refusal. */
export type AccountField =
  | 'email'
  | 'incomingProtocol'
  | 'imapHost'
  | 'imapPort'
  | 'imapEncryption'
  | 'imapUsername'
  | 'smtpHost'
  | 'smtpPort'
  | 'smtpEncryption'

/** One sentence per field, and no field listed when the form can be sent. */
export type AccountIssues = Partial<Record<AccountField, string>>

/**
 * The refusals, word for word the server's. `validateAccount` reads them, the route
 * answers them, and a test fails when the two spellings part company.
 */
export const ACCOUNT_MESSAGES = {
  email: 'Enter the email address of the account, for example you@example.com.',
  incomingProtocol: 'This server reads incoming mail over IMAP only. POP3 and JMAP accounts are not supported yet.',
  imapHost: 'Enter the address of the incoming mail server, for example mail.example.com.',
  imapUsername: 'Enter the username the incoming mail server knows you by.',
  smtpHost: 'Enter the address of the outgoing mail server, for example mail.example.com.',
  imapPort: 'The incoming port must be a number between 1 and 65535.',
  smtpPort: 'The outgoing port must be a number between 1 and 65535.',
  imapEncryption: 'The incoming TLS mode must be SSL/TLS, STARTTLS or None.',
  smtpEncryption: 'The outgoing TLS mode must be SSL/TLS, STARTTLS or None.',
} as const

/** The order a refusal is named in: the same order the route checks them. */
const CHECKS: { field: AccountField; fails: (form: AccountForm) => boolean }[] = [
  { field: 'email', fails: (form) => form.email.trim() === '' || !form.email.includes('@') },
  { field: 'incomingProtocol', fails: (form) => form.incomingProtocol !== '' && form.incomingProtocol !== 'imap' },
  { field: 'imapHost', fails: (form) => form.imapHost.trim() === '' },
  { field: 'imapUsername', fails: (form) => form.imapUsername.trim() === '' },
  { field: 'smtpHost', fails: (form) => form.smtpHost.trim() === '' },
  { field: 'imapPort', fails: (form) => !portInRange(form.imapPort) },
  { field: 'smtpPort', fails: (form) => !portInRange(form.smtpPort) },
  { field: 'imapEncryption', fails: (form) => !isTLS(form.imapEncryption) },
  { field: 'smtpEncryption', fails: (form) => !isTLS(form.smtpEncryption) },
]

/** A port the socket can be opened on. A blank field is the default, so zero is not a refusal. */
function portInRange(port: number): boolean {
  return Number.isInteger(port) && (port === 0 || (port >= 1 && port <= 65535))
}

function isTLS(value: string): boolean {
  return value === '' || value === 'ssl' || value === 'starttls' || value === 'none'
}

/** validateAccount answers every half-filled field, and an empty object when none is. */
export function validateAccount(form: AccountForm): AccountIssues {
  const issues: AccountIssues = {}
  for (const check of CHECKS) {
    if (check.fails(form)) issues[check.field] = ACCOUNT_MESSAGES[check.field]
  }
  return issues
}

/**
 * EMPTY_FIELD_MESSAGE is what the browser itself says over a required field left
 * empty, and what the reference's form therefore shows, because its inputs carry
 * `required` and the browser's own bubble is the one that appears (#206). This
 * screen draws its own bubble under the field, so it says the same words.
 */
export const EMPTY_FIELD_MESSAGE = 'Please fill out this field.'

/** The fields whose value is the person's own typing, rather than a pick or a number. */
const TYPED: Record<AccountField, (form: AccountForm) => string> = {
  email: (form) => form.email,
  incomingProtocol: (form) => form.incomingProtocol,
  imapHost: (form) => form.imapHost,
  imapUsername: (form) => form.imapUsername,
  smtpHost: (form) => form.smtpHost,
  imapPort: (form) => String(form.imapPort ?? ''),
  smtpPort: (form) => String(form.smtpPort ?? ''),
  imapEncryption: (form) => form.imapEncryption,
  smtpEncryption: (form) => form.smtpEncryption,
}

/**
 * screenIssues is what the screen shows under each refused field. A field left
 * empty gets the browser's own sentence, which is what the reference's form shows;
 * a value the route refuses keeps the route's words, because those name what is
 * wrong with it.
 */
export function screenIssues(form: AccountForm): AccountIssues {
  const issues: AccountIssues = {}
  for (const [field, message] of Object.entries(validateAccount(form)) as [AccountField, string][]) {
    // A port left blank is already read as the default, so an empty value here is
    // always a text field that was not filled in.
    const empty = TYPED[field](form).trim() === ''
    issues[field] = empty ? EMPTY_FIELD_MESSAGE : message
  }
  return issues
}

/**
 * fieldForMessage is the server's refusal put back under the field it is about. The
 * route answers one sentence, never a map, so the screen matches it against the
 * words it already knows. A sentence it does not recognise stays a page-level error,
 * which is better than guessing at a field.
 */
export function fieldForMessage(message: string): AccountField | null {
  for (const field of Object.keys(ACCOUNT_MESSAGES) as AccountField[]) {
    if (ACCOUNT_MESSAGES[field] === message) return field
  }
  return null
}
