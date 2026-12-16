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
  /**
   * What the message says, as the server answered it: the sanitised HTML body
   * with the reply history already cut off, and that history apart so the view
   * can fold it. A message with no HTML body carries its plain text, escaped,
   * so the page never parses something the server did not sanitise.
   */
  bodyHtml: string
  quoteHtml: string
  /** The parts a reader can open, with the route that answers them. */
  attachments: ThreadAttachment[]
  /**
   * What the server recorded when it ingested the message: the PGP wrapping it
   * found, what checking the signature concluded, and the signing key. All null
   * for a plain or unsigned message, and for one no check has run on yet.
   */
  crypto: string | null
  signatureState: string | null
  signer: string | null
}

/** One downloadable part of a message, as the thread route answers it. */
export type ThreadAttachment = {
  id: string
  name: string
  contentType: string
  size: number
  inline: boolean
  url: string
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

/**
 * Every starred message of the account, whichever folder holds it (#165). The
 * sidebar's Starred row draws this: the flag lives on the message, so no folder
 * id can name the pile and the server picks the rows by their keyword.
 */
export function listStarred(signal?: AbortSignal): Promise<InboxAnswer> {
  return read<InboxAnswer>('/api/mail/list?starred=1', signal)
}

/**
 * The newest page of one folder of the account (#88). The folder tree links to
 * the list of each folder, and the route answers the same shape the inbox does,
 * with that folder's own counters.
 */
export function listFolder(folderId: string, signal?: AbortSignal): Promise<InboxAnswer> {
  return read<InboxAnswer>(`/api/mail/list?mailbox=${encodeURIComponent(folderId)}`, signal)
}

/**
 * One thread's headers, its bodies and its attachments. The route reads the
 * bodies from the store because the JMAP surface publishes none yet; the answer
 * is shaped so the view draws it without reading anything else.
 */
export function readThread(threadId: string, signal?: AbortSignal): Promise<ThreadAnswer> {
  return read<ThreadAnswer>(`/api/mail/thread?threadId=${encodeURIComponent(threadId)}`, signal)
}

/**
 * send is the writing half. A JSON body is what the server demands of every
 * state-changing route, and the same-origin cookie is what carries the session.
 */
async function send<T>(path: string, method: string, body: unknown): Promise<T> {
  let response: Response
  try {
    response = await fetch(path, {
      method,
      credentials: 'same-origin',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify(body),
    })
  } catch {
    throw new ApiError(0, 'The server is not answering. Check the connection and try again.')
  }

  const answer = (await response.json().catch(() => null)) as { error?: string } | null
  if (!response.ok) {
    throw new ApiError(response.status, answer?.error ?? `Request failed (${response.status})`)
  }

  return answer as T
}

/**
 * One folder as GET /api/mail/folders answers it: the counters the mailbox row
 * already stores, and the id of the folder that holds it. The tree is arranged
 * from these in ui/folderTree.ts.
 */
export type MailFolder = {
  id: string
  name: string
  parentId?: string
  role?: string
  total: number
  unread: number
}

/** The account's folders, flat. The sidebar builds the tree from this. */
export function listFolders(signal?: AbortSignal): Promise<{ folders: MailFolder[] }> {
  return read<{ folders: MailFolder[] }>('/api/mail/folders', signal)
}

/**
 * createFolder makes one, inside parentId when it is given. renameFolder gives
 * one another name and its whole subtree follows. deleteFolder removes one, and
 * `empty` is the person's confirmation that the messages in it may go: without
 * it the server refuses a folder that still holds any.
 */
export function createFolder(name: string, parentId?: string): Promise<{ folder: MailFolder }> {
  return send<{ folder: MailFolder }>('/api/mail/folders', 'POST', { name, parentId: parentId ?? '' })
}

export function renameFolder(id: string, name: string): Promise<{ folder: MailFolder }> {
  return send<{ folder: MailFolder }>(`/api/mail/folders/${encodeURIComponent(id)}`, 'PUT', { name })
}

export function deleteFolder(id: string, empty: boolean): Promise<{ destroyed: string }> {
  const query = empty ? '?empty=1' : ''
  return send<{ destroyed: string }>(`/api/mail/folders/${encodeURIComponent(id)}${query}`, 'DELETE', {})
}

/**
 * moveMessage files one message into one folder, which may be any folder of the
 * account including a nested one: the same Email/set a mail client makes.
 */
export function moveMessage(emailId: string, mailboxId: string): Promise<{ emailId: string; mailboxId: string }> {
  return send<{ emailId: string; mailboxId: string }>('/api/mail/move', 'POST', { emailId, mailboxId })
}

/**
 * What the import is doing, read from the mailbox's ledger. `state` comes from
 * the run, and `pages`, `total`, `remaining` and `stored` from the database.
 */
export type ImportState = {
  /** The mail account row this state belongs to, so a row draws its own strip. */
  accountId: number
  account: string
  state: 'idle' | 'running' | 'done' | 'failed'
  pages: number
  total: number
  remaining: number
  stored: number
  error?: string
  /**
   * How many changes made here the mail server has not confirmed: a read, a
   * star, a move or a trash still waiting for the write-back (#141). Zero means
   * the server agrees with what the screen shows.
   */
  unsynced: number
  /** The server's own sentence for the last refused change, empty when none. */
  writeback?: string
}

/** What one write-back pass carried, and what is still waiting on the server. */
export type WritebackResult = {
  pushed: number
  moves: number
  unsynced: number
  refused?: string[]
}

/**
 * The ledgers as the progress strips and the settings screen read them: one state
 * per account the person owns, the primary one first (#218). `accountId` narrows
 * the answer to one account, which is a single row's own strip.
 */
export function readImport(accountId?: number): Promise<ImportState[]> {
  const suffix = accountId === undefined ? '' : `?account=${accountId}`
  return read<ImportAnswer>(`/api/mail/import${suffix}`).then((answer) => answer.accounts ?? [])
}

/** The retry button: the same call setup makes, and it resumes from each ledger. */
export function startImport(accountId?: number): Promise<ImportState[]> {
  const suffix = accountId === undefined ? '' : `?account=${accountId}`
  return send<ImportAnswer>(`/api/mail/import${suffix}`, 'POST', {}).then((answer) => answer.accounts ?? [])
}

/** The one envelope both import routes answer with. */
export type ImportAnswer = { accounts: ImportState[] }

/**
 * Sends the changes the mail server has not confirmed. Idempotent: the server
 * asserts the state local truth describes, so pressing it twice is one outcome.
 */
export function sendChanges(): Promise<WritebackResult> {
  return send<WritebackResult>('/api/mail/writeback', 'POST', {})
}
