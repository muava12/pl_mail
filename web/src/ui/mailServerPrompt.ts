/*
 * The one decision the inbox makes about a missing mail server (#83).
 *
 * An account created before #77 holds no IMAP host, so nothing can be fetched and
 * the list would print its empty state — which reads as "you have no mail" and is
 * false. The inbox asks this instead, and draws a prompt with a link to the screen
 * that fills the settings in.
 *
 * It lives in a file of its own because it is the whole rule: a screen that keys a
 * prompt on an empty string is worth one test, and the test needs no browser.
 */

import type { MailServer } from '../mail/api'

/** Where the settings screen lives, as the prompt's link and the route agree. */
export const MAIL_SERVER_ROUTE = '/settings/imap'

/** What the prompt says before the settings are saved. */
export const MAIL_SERVER_PROMPT =
  'This account has no mail server yet, so there is nothing to fetch. Set the IMAP host, the username and the password, and the inbox fills from there.'

/**
 * needsMailServer is true when the account stored no host: absent answers, an
 * empty string, and a string of spaces all mean the same thing server side.
 */
export function needsMailServer(server: MailServer | null | undefined): boolean {
  return (server?.host ?? '').trim() === ''
}
