// The browser's side of the appearance routes. The three settings belong to the
// signed-in person on the server, so nothing here touches localStorage: the row is
// what the next page load paints.
import { ApiError } from '../auth/api'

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
  type: 'moveToFolder' | 'markRead' | 'applyLabel'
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
  read: () => call<FilterVocabulary>('/api/filters'),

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
