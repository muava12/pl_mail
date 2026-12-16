// The browser's side of the settings routes.
//
// Appearance belongs to the signed-in person on the server, so nothing here
// touches localStorage: the row is what the next page load paints. The accounts
// are the servers this person reads and sends mail through, and their passwords
// are sealed server side: no call here can read one back (#93).
import { ApiError } from '../auth/api'
import type { IntegrationProvider } from './integrations'

export type Appearance = {
  theme: string
  density: string
  fontScale: number
}

export const THEMES = [
  { value: 'default', label: 'Paper' },
  { value: 'dark', label: 'Dark' },
  { value: 'midnight', label: 'Midnight' },
] as const

export const DENSITIES = [
  { value: 'comfortable', label: 'Comfortable' },
  { value: 'compact', label: 'Compact' },
] as const

export const FONT_SCALES = [
  { value: 0.875, label: 'Small' },
  { value: 1, label: 'Normal' },
  { value: 1.125, label: 'Large' },
  { value: 1.25, label: 'Larger' },
] as const

export const DEFAULT_APPEARANCE: Appearance = { theme: 'default', density: 'comfortable', fontScale: 1 }

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  let response: Response
  try {
    response = await fetch(path, init)
  } catch {
    throw new ApiError(0, 'The server is not answering. Check the connection and try again.')
  }
  const text = await response.text()
  let body: unknown = null
  if (text) {
    try {
      body = JSON.parse(text)
    } catch {
      body = null
    }
  }
  if (!response.ok) {
    const message =
      body && typeof body === 'object' && 'error' in body && typeof body.error === 'string'
        ? body.error
        : `The server answered ${response.status}. Try again.`
    throw new ApiError(response.status, message)
  }
  return body as T
}

export const appearanceApi = {
  read: () => call<Appearance>('/api/appearance'),

  save: (next: Appearance) =>
    call<Appearance>('/api/appearance', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(next),
    }),
}

/**
 * Settings → Accounts (#93).
 *
 * One server of one account as the list answers it. The password is not a field,
 * on purpose: hasPassword is what the form masks with, and no route can open the
 * sealed value.
 */
export type AccountServer = {
  host: string
  port: number
  /** How the socket is opened: 'ssl', 'starttls' or 'none'. */
  encryption: string
  username: string
  hasPassword: boolean
}

/** What an account is switched on for (#575, #628). */
/**
 * One row of the accounts list as the screen reads it. `AccountForm` is the form;
 * this is the row, and the alias page names an account with the same shape.
 */
export type AccountSettings = MailAccount

export type AccountServices = {
  receive: boolean
  send: boolean
  calendar: boolean
  contacts: boolean
  tasks: boolean
}

/**
 * One mail account. `primary` marks the one the rest of the app reads: the inbox,
 * the importer and the calendar all name that row.
 */
export type MailAccount = {
  id: number
  label: string
  nickname?: string
  email: string
  primary: boolean
  sortOrder: number
  authType: string
  oauthProvider?: string
  protocol: string
  colorIndex: number
  customColor?: string
  syncIntervalMinutes: number
  services: AccountServices
  imap: AccountServer
  smtp: AccountServer
}

/**
 * The add form and the edit form. An empty password keeps the sealed one already
 * stored, and an empty outgoing password falls back to the incoming one: most
 * providers want the same secret twice.
 */
export type AccountForm = {
  label: string
  email: string
  /** Which protocol the incoming half speaks. This server reads IMAP. */
  incomingProtocol: string
  imapHost: string
  imapPort: number
  /** The transport the incoming half asks for; the server keeps what it is sent. */
  imapEncryption: string
  imapUsername: string
  imapPassword: string
  smtpHost: string
  smtpPort: number
  smtpEncryption: string
  smtpUsername: string
  smtpPassword: string
  /** The two switches over each half (#628), and the services beside the mail. */
  receiving: boolean
  sending: boolean
  calendar: boolean
  contacts: boolean
  tasks: boolean
  /** Where labels live, and which account collects a Gmail address. */
  labelsAsKeywords: string
  gmailCollectedBy: number
  /** Whether this person asked for a separate sign-in for sending (#660). */
  separateSending: boolean
}

/** A form with the ports and transports every provider answers on. */
export function blankAccount(): AccountForm {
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

/** The form an edit starts from: the stored settings, with both passwords empty. */
export function formOf(account: MailAccount): AccountForm {
  return {
    label: account.label,
    email: account.email,
    incomingProtocol: account.protocol === '' ? 'imap' : account.protocol,
    imapHost: account.imap.host,
    imapPort: account.imap.port,
    imapEncryption: account.imap.encryption === '' ? 'ssl' : account.imap.encryption,
    imapUsername: account.imap.username,
    imapPassword: '',
    smtpHost: account.smtp.host,
    smtpPort: account.smtp.port,
    smtpEncryption: account.smtp.encryption === '' ? 'starttls' : account.smtp.encryption,
    smtpUsername: account.smtp.username,
    smtpPassword: '',
    receiving: account.services.receive,
    sending: account.services.send,
    calendar: account.services.calendar,
    contacts: account.services.contacts,
    tasks: account.services.tasks,
    labelsAsKeywords: 'local',
    gmailCollectedBy: 0,
    // The fields are shown already when the account has a username of its own:
    // that is what the reference's expander would have revealed.
    separateSending: account.smtp.username !== '' && account.smtp.username !== account.imap.username,
  }
}

/** One server's answer to Test connection: a pass, or the server's own sentence. */
export type CheckOutcome = { ok: boolean; error?: string }

/** Both halves, because one failure must not hide the other server's answer. */
export type CheckResult = { imap: CheckOutcome; smtp: CheckOutcome }

function send<T>(path: string, method: string, body: unknown): Promise<T> {
  return call<T>(path, {
    method,
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify(body),
  })
}

/**
 * accountsApi is the whole screen's server side. `check` proves both logins
 * against the servers that were typed and saves nothing: a refused password must
 * not leave a half-good account behind.
 */
export const accountsApi = {
  list: () => call<{ accounts: MailAccount[] }>('/api/accounts'),

  create: (form: AccountForm) => send<{ account: MailAccount }>('/api/accounts', 'POST', form),

  update: (id: number, form: AccountForm) =>
    send<{ account: MailAccount }>(`/api/accounts/${id}`, 'PUT', form),

  remove: (id: number) => call<null>(`/api/accounts/${id}`, { method: 'DELETE' }),

  check: (id: number, form: AccountForm) => send<CheckResult>('/api/accounts/check', 'POST', { ...form, id }),

  /** The order a drag or the two chevrons wrote (#206). The answer is the list. */
  reorder: (ids: number[]) => send<{ accounts: MailAccount[] }>('/api/accounts/reorder', 'POST', { ids }),

  /** Make one account the one new mail is sent from. */
  primary: (id: number) =>
    send<{ account: MailAccount }>(`/api/accounts/${id}/primary`, 'POST', {}),

  /**
   * The row's menus: the colour, the check interval, and the services. Only what
   * the menu touched is sent, so one menu never resets another.
   */
  preferences: (
    id: number,
    body: { colorIndex?: number; customColor?: string; syncIntervalMinutes?: number; services?: AccountServices },
  ) => send<{ account: MailAccount }>(`/api/accounts/${id}/preferences`, 'PUT', body),

  /** The Aliases subpage: every address this person's accounts answer as. */
  aliases: () => call<{ aliases: Alias[] }>('/api/accounts/aliases'),
}

/**
 * One address on the Aliases subpage (#206). The reference's page also adds,
 * disables and removes them; this server has the read.
 */
export type Alias = {
  id: number
  accountId: number
  address: string
  name?: string
  status: string
}

/**
 * paint writes a choice onto <html> so a click takes effect at once. It is the
 * same three attributes the server writes into index.html; the server stays the
 * one that paints a page load, and this touches only the page in front of you.
 */
export function paint(next: Appearance) {
  const html = document.documentElement
  html.dataset.theme = next.theme
  html.dataset.density = next.density
  html.dataset.fontScale = String(next.fontScale)
}

/**
 * The filters screen's side of /api/filters. A rule is posted back exactly as it
 * was read: the condition tree and the action list are the JSON the mail_rule row
 * holds, so the screen never translates what the server will evaluate.
 */
export type FilterCondition = {
  from?: string
  subject?: string
  hasAttachment?: boolean
}

export type FilterAction = {
  type: 'moveToFolder' | 'markRead' | 'applyLabel' | 'trash'
  mailboxId?: number
  labelId?: number
}

export type FilterRule = {
  id: number
  name: string
  accountId: number
  enabled: boolean
  stopProcessing: boolean
  sortOrder: number
  conditions: FilterCondition
  actions: FilterAction[]
}

export type FilterVocabulary = {
  rules: FilterRule[]
  mailboxes: { id: number; name: string; path: string }[]
  labels: { id: number; name: string; color: string }[]
}

export type FilterDraft = Omit<FilterRule, 'id' | 'sortOrder'> & { id?: number; sortOrder?: number }

export const filtersApi = {
  /**
   * The rules, and the folders and labels a rule can name. Both vocabularies are
   * the account's: a filter that files mail into a folder files it into one of
   * the mailbox the message arrived in (#218). Left out, the account is the
   * person's primary one.
   */
  read: (accountId?: number) =>
    call<FilterVocabulary>(accountId === undefined ? '/api/filters' : `/api/filters?account=${accountId}`),

  save: (rule: FilterDraft) =>
    call<FilterRule>('/api/filters', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ sortOrder: 0, ...rule }),
    }),

  remove: (id: number) => call<null>(`/api/filters/${id}`, { method: 'DELETE' }),
}

/** The vacation responder: one switch, one message, one period, per account. */
export type Vacation = {
  enabled: boolean
  subject: string
  body: string
  periodDays: number
}

export const DEFAULT_VACATION: Vacation = { enabled: false, subject: '', body: '', periodDays: 4 }

export const vacationApi = {
  read: () => call<Vacation>('/api/vacation'),

  save: (next: Vacation) =>
    call<Vacation>('/api/vacation', {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(next),
    }),
}

/**
 * Settings → Integrations (#94): an external service's OAuth client, as this
 * server holds it. The secret is never part of an answer: hasClientSecret is what
 * the field masks with, and an empty field on a save keeps the stored one.
 */
export type IntegrationSave = { clientId: string; clientSecret: string }

/** One answer shape for the read and the save, so the screen never merges two. */
export type IntegrationsBody = { providers: IntegrationProvider[] }

export const integrationsApi = {
  read: () => call<IntegrationsBody>('/api/integrations'),

  save: (provider: string, body: IntegrationSave) =>
    call<IntegrationsBody>(`/api/integrations/${provider}`, {
      method: 'PUT',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    }),
}
