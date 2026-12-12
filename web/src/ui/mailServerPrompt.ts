/*
 * The one decision the inbox makes about a missing mail server (#83, #93).
 *
 * An account created before #77 holds no IMAP host, so nothing can be fetched and
 * the list would print its empty state — which reads as "you have no mail" and is
 * false. The inbox asks this instead, and draws a prompt with a link to the screen
 * that fills the settings in.
 *
 * It reads the accounts list rather than a second mail-server route: the settings
 * screen was folded into Settings → Accounts (#93), and a prompt that asked a
 * different question than that screen answered would drift from it.
 *
 * It lives in a file of its own because it is the whole rule: a screen that keys a
 * prompt on an empty string is worth one test, and the test needs no browser.
 */

import type { MailAccount } from '../settings/api'

/** Where the accounts screen lives, as the prompt's link and the route agree. */
export const MAIL_SERVER_ROUTE = '/settings/accounts'

/** What the prompt says before the settings are saved. */
export const MAIL_SERVER_PROMPT =
  'This account has no mail server yet, so there is nothing to fetch. Set the IMAP host, the username and the password, and the inbox fills from there.'

/**
 * needsMailServer is true when there is no account to read, or the one the app
 * reads holds no host: absent answers, an empty string, and a string of spaces all
 * mean the same thing server side.
 */
export function needsMailServer(accounts: MailAccount[] | null | undefined): boolean {
  const primary = accounts?.find((account) => account.primary) ?? accounts?.[0]
  return (primary?.imap.host ?? '').trim() === ''
}
