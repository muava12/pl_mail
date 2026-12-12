// The browser's side of the mail view routes.
//
// The browser holds no app password, so it cannot read the JMAP surface
// (web/README.md). GET /api/mail/list answers the inbox: Mailbox/get for the
// box, Email/query for the page of ids, Email/get for the rows, all inside the
// Go server. GET /api/mail/thread answers one thread the same way.
//
// Every call carries the session cookie the auth routes set, so nothing here
// touches localStorage.

import { ApiError } from '../auth/api'

export type InboxRow = {
  id: string
  threadId: string
  sender: string
  senderAddress: string
  subject: string
  preview: string
  receivedAt: string
  unread: boolean
  hasAttachment: boolean
  labels: string[]
}

export type InboxAnswer = {
  mailbox: { id: string; name: string; total: number; unread: number }
  total: number
  emails: InboxRow[]
}

export type ThreadHeader = {
  id: string
  sender: string
  senderAddress: string
  to: string
  receivedAt: string
  unread: boolean
  subject: string
}

export type ThreadAnswer = {
  threadId: string
  subject: string
  messages: ThreadHeader[]
}

async function read<T>(path: string, signal?: AbortSignal): Promise<T> {
  let response: Response
  try {
    response = await fetch(path, { signal, credentials: 'same-origin' })
  } catch (cause) {
    if (signal?.aborted) throw cause
    throw new ApiError(0, 'The server is not answering. Check the connection and try again.')
  }

  const body = (await response.json().catch(() => null)) as { error?: string } | null
  if (!response.ok) {
    throw new ApiError(response.status, body?.error ?? `Request failed (${response.status})`)
  }

  return body as T
}

/** The signed-in person's inbox: the newest page of rows, or none. */
export function listInbox(signal?: AbortSignal): Promise<InboxAnswer> {
  return read<InboxAnswer>('/api/mail/list', signal)
}

/** One thread's headers. Bodies are not ported yet, so the view draws none. */
export function readThread(threadId: string, signal?: AbortSignal): Promise<ThreadAnswer> {
  return read<ThreadAnswer>(`/api/mail/thread?threadId=${encodeURIComponent(threadId)}`, signal)
}
