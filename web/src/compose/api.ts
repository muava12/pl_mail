// The composer's side of the draft routes. The server writes through the same
// Email/set and EmailSubmission/set a mail client uses, so nothing here decides
// what a draft is: it sends the three things a person typed and reads back a row.
//
// Every call rides the session cookie, exactly like the auth routes, so no token
// is kept in the browser.

import { ApiError } from '../auth/api'

export type Recipient = {
  name: string
  email: string
}

export type DraftSummary = {
  id: string
  subject: string
  to: Recipient[]
  /** The stored one-line preview, drawn in the list instead of the body. */
  preview: string
}

export type Draft = {
  id: string
  subject: string
  to: Recipient[]
  body: string
}

/** What the server did with a send, and how long the undo window still runs. */
export type SentSubmission = {
  submissionId: string
  undoUntil: string
  undoSeconds: number
}

async function call<T>(path: string, init?: RequestInit): Promise<T> {
  const options: RequestInit = { ...init, headers: { ...(init?.headers ?? {}) } }
  if (options.body !== undefined) {
    ;(options.headers as Record<string, string>)['Content-Type'] = 'application/json'
  }

  let response: Response
  try {
    response = await fetch(path, options)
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

/** The three fields a draft is written from, or the part of them that changed. */
export type DraftFields = {
  subject?: string
  to?: Recipient[]
  body?: string
}

export const drafts = {
  list: () => call<{ drafts: DraftSummary[] }>('/api/drafts'),

  create: (fields: DraftFields) =>
    call<{ draft: Draft }>('/api/drafts', { method: 'POST', body: JSON.stringify(fields) }),

  read: (id: string) => call<{ draft: Draft }>(`/api/drafts/${id}`),

  update: (id: string, fields: DraftFields) =>
    call<{ draft: Draft }>(`/api/drafts/${id}`, { method: 'PUT', body: JSON.stringify(fields) }),

  send: (id: string) => call<SentSubmission>(`/api/drafts/${id}/send`, { method: 'POST' }),

  /** The undo. The server cancels the submission, so the queue never takes it. */
  unsend: (id: string) => call<{ undoStatus: string }>(`/api/drafts/${id}/send`, { method: 'DELETE' }),
}

/** One address line ("Ada <ada@example.test>, bob@example.test") as recipients. */
export function parseRecipients(input: string): Recipient[] {
  return input
    .split(',')
    .map((part) => part.trim())
    .filter((part) => part !== '')
    .map((part) => {
      const angled = part.match(/^(.*)<([^>]+)>$/)
      if (angled?.[1] !== undefined && angled[2] !== undefined) {
        return { name: angled[1].trim(), email: angled[2].trim() }
      }
      return { name: '', email: part }
    })
}

/** The recipients as one line, which is how the field shows them. */
export function formatRecipients(list: Recipient[]): string {
  return list.map((r) => (r.name ? `${r.name} <${r.email}>` : r.email)).join(', ')
}
