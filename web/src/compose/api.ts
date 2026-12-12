// The composer's side of the draft routes. The server writes through the same
// Email/set and EmailSubmission/set a mail client uses, so nothing here decides
// what a draft is: it sends the three things a person typed and reads back a row.
//
// Every call rides the session cookie, exactly like the auth routes, so no token
// is kept in the browser.

import { ApiError } from '../auth/api'
import type { Recipient } from './format'

export type { Recipient } from './format'
export { formatRecipients, formatSize, parseRecipients } from './format'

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
  cc: Recipient[]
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
  // Only a JSON body gets the header. A FormData body carries its own
  // Content-Type, boundary included, and setting it here would make the upload
  // arrive as a body the server cannot parse.
  if (typeof options.body === 'string') {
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
  cc?: Recipient[]
  body?: string
  /**
   * The message a reply answers, as the seed named it. The server turns it into
   * the draft's in_reply_to and thread_references, which is what the queue
   * writes In-Reply-To and References from. A draft that answers nothing leaves
   * it out and both columns stay null.
   */
  messageId?: string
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

  attachments: (id: string) =>
    call<{ attachments: Attachment[] }>(`/api/drafts/${id}/attachments`),

  /** Hangs one uploaded file on the draft. The upload itself is `blobs.upload`. */
  attach: (id: string, blob: UploadedBlob) =>
    call<{ attachment: Attachment }>(`/api/drafts/${id}/attachments`, {
      method: 'POST',
      body: JSON.stringify({ blobId: blob.blobId, name: blob.name }),
    }),

  detach: (id: string, partId: number) =>
    call<{ removed: boolean }>(`/api/drafts/${id}/attachments/${partId}`, { method: 'DELETE' }),
}

/** The three answers a message can be given, in the order the buttons show them. */
export type ComposeMode = 'reply' | 'reply-all' | 'forward'

/**
 * What a reply or a forward opens the window with. The recipients, the subject and
 * the quote are the server's answer (internal/compose), so the browser never owns
 * a second copy of those rules; the signature travels beside the body because the
 * queue appends it once when the message is assembled.
 */
export type ComposeSeed = {
  messageId: string
  mode: ComposeMode
  to: Recipient[]
  cc: Recipient[]
  subject: string
  body: string
  signature: string
}

/** The identity a client sends as, which is where the signature lives. */
export type Identity = {
  name: string
  email: string
  signature: string
}

/** One file hanging off a draft. */
export type Attachment = {
  partId: number
  name: string
  contentType: string
  size: number
}

/** A file that has been uploaded once and can be hung on a draft by id. */
export type UploadedBlob = {
  blobId: string
  name: string
  contentType: string
  size: number
}

export const compose = {
  /** Seeds the window from the message being answered. */
  reply: (messageId: string, mode: ComposeMode) =>
    call<ComposeSeed>('/api/compose/reply', {
      method: 'POST',
      body: JSON.stringify({ messageId, mode }),
    }),
}

export const identity = {
  read: () => call<Identity>('/api/identity'),

  save: (signature: string) =>
    call<Identity>('/api/identity', { method: 'PUT', body: JSON.stringify({ signature }) }),
}

export const blobs = {
  /**
   * uploads one file, once. The draft is edited with the id this answers, which is
   * what keeps a keystroke from sending the bytes again.
   */
  upload: (file: File) => {
    const body = new FormData()
    body.append('file', file)
    // No Content-Type header: the browser writes it, multipart boundary included.
    return call<UploadedBlob>('/api/blob', { method: 'POST', body })
  },
}

/**
 * attachmentsOf reads the strip after a write. A draft that was never saved has
 * none, and asking for them would be a request the server answers 404.
 */
export async function attachmentsOf(id: string | null): Promise<Attachment[]> {
  if (id === null) return []
  const answer = await drafts.attachments(id)
  return answer.attachments ?? []
}

