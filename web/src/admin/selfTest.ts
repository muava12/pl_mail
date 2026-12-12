// The self test's shapes and the text it is copied as.
//
// Kept apart from the screen so the block a person pastes into a report can be
// tested without a browser: it is the only part of this screen another human
// reads, and a column that drifts by one space is worth a test.

export type Status = 'pass' | 'fail' | 'skip'

export type Check = {
  key: string
  /** What was asked, with the account's address when the row is about one. */
  title: string
  status: Status
  /** A fact on a pass, the server's own words on a failure. */
  detail: string
}

export type Report = {
  /** When the run started, from the server, in UTC. */
  at: string
  passed: number
  failed: number
  skipped: number
  checks: Check[]
}

/** summary is the row count as one line, naming the skips only when there are some. */
export function summary(report: Report): string {
  const parts = [`${report.passed} passed`, `${report.failed} failed`]
  if (report.skipped > 0) parts.push(`${report.skipped} skipped`)
  return parts.join(', ')
}

/**
 * verdict says what the whole run means. A skip is not a fault: an account with
 * no submission server is skipped, and that must not read as a broken server.
 */
export function verdict(report: Report): string {
  if (report.failed === 0) return 'Everything answered.'
  return report.failed === 1 ? 'One check failed.' : `${report.failed} checks failed.`
}

/** when shows the server's moment in the reader's own clock, or nothing. */
export function when(at: string): string {
  if (!at) return ''
  const moment = new Date(at)
  if (Number.isNaN(moment.getTime())) return ''
  return moment.toLocaleString(undefined, {
    day: 'numeric',
    month: 'short',
    hour: '2-digit',
    minute: '2-digit',
  })
}

/**
 * resultBlock is the report as plain text: what the screen shows, in the order it
 * shows it, with the rows in aligned columns. It is meant to be pasted into an
 * issue or a chat, so it carries no markdown and no colour.
 */
export function resultBlock(report: Report): string {
  const width = Math.max(0, ...report.checks.map((check) => check.title.length))
  const rows = report.checks.map(
    (check) => `${check.status.padEnd(4)}  ${check.title.padEnd(width)}  ${check.detail}`,
  )
  return [`plMail self test ${report.at}`, `${verdict(report)} ${summary(report)}`, '', ...rows].join('\n')
}
