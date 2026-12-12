// The browser's side of the operator routes. Every call carries the session
// cookie, and the server answers 403 for a session whose user carries no
// ROLE_ADMIN, so this screen decides nothing about permission itself: it asks,
// and shows what came back.
import { ApiError } from '../auth/api'
import type { Report } from './selfTest'

export type QueueRow = {
  messageId: number
  account: string
  subject: string
  /** The short code the send worker stored (varchar(20)), empty until a send fails. */
  sendFailure: string
  sendFailedAt: string
  dueAt: string
}

export type Queue = {
  pending: number
  failed: number
  oldestPendingSeconds: number
  rows: QueueRow[]
}

export type Logs = {
  capacity: number
  lines: string[]
}

export type Push = {
  open: number
}

async function call<T>(path: string): Promise<T> {
  let response: Response
  try {
    response = await fetch(path, { headers: { Accept: 'application/json' } })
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

export const opsApi = {
  queue: () => call<Queue>('/api/admin/queue'),
  logs: () => call<Logs>('/api/admin/logs'),
  push: () => call<Push>('/api/admin/push'),
  selfTest: () => call<Report>('/api/admin/selftest'),
}

/**
 * runSelfTest asks the server to run every health check once. It is a read of the
 * instance, not of the browser: each row is a connection the server made and the
 * error it got back.
 */
export function runSelfTest(): Promise<Report> {
  return opsApi.selfTest()
}

/** The three answers one refresh paints, read together so the sections agree. */
export type Snapshot = { queue: Queue; logs: Logs; push: Push }

export function readSnapshot(): Promise<Snapshot> {
  return Promise.all([opsApi.queue(), opsApi.logs(), opsApi.push()]).then(([queue, logs, push]) => ({
    queue,
    logs,
    push,
  }))
}

/**
 * humanAge turns a count of seconds into what a person reads at a glance. The
 * oldest pending age is the number that says whether a queue is stuck, and "4380"
 * does not say that.
 */
export function humanAge(seconds: number): string {
  if (seconds < 1) return 'nothing waiting'
  if (seconds < 60) return `${Math.round(seconds)}s`
  if (seconds < 3600) return `${Math.floor(seconds / 60)}m`
  if (seconds < 86400) {
    const hours = Math.floor(seconds / 3600)
    const minutes = Math.floor((seconds % 3600) / 60)
    return minutes > 0 ? `${hours}h ${minutes}m` : `${hours}h`
  }
  return `${Math.floor(seconds / 86400)}d`
}

/** stamp shows the server's UTC time in the reader's own clock, or nothing. */
export function stamp(iso: string): string {
  if (!iso) return ''
  const when = new Date(iso)
  if (Number.isNaN(when.getTime())) return ''
  return when.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
}
