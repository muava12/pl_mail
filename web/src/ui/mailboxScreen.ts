/*
 * The sidebar's Starred and Sent rows, as data (#165).
 *
 * The sidebar has always linked to `/starred` and `/sent`, and the router had no
 * route for either, so both fell through to the wildcard and a person read
 * "Nothing at this address." The reference serves both: `starred` at
 * src/Controller/Mail/MailController.php:733 and `sent` at `:790`.
 *
 * They are two different reads, which is why this is a table and not one route
 * with a parameter:
 *
 *   Starred  the message carries `$flagged`. No folder holds that pile, so the
 *            list crosses every folder of the account (GET /api/mail/list?starred=1).
 *   Sent     Mailbox/get's `sent` role. The folder id comes from the account's
 *            own folders, and its list is the same read the Inbox makes.
 *
 * App draws a route per row of MAILBOX_SCREENS, so a row here is a route there:
 * the two cannot drift apart again. The empty state is the reference's own
 * sentence (`starred.empty`, `sent.empty`), never the wildcard route's.
 *
 * This module holds no React: web/src/ui/mailboxScreen.test.mjs imports it with
 * node --test, and a JSX file could not be imported that way.
 */
import type { Folder } from './folderTree'

/** One fixed mail row of the sidebar, and the screen its route draws. */
export type MailboxScreen = {
  /** The address the sidebar links to, and the route App draws. */
  path: string
  /** The sidebar's word for it. */
  label: string
  /** The sidebar's glyph, as a name: ui/icons.tsx draws it. */
  icon: 'star' | 'send'
  /** What the list says when the account holds nothing for this screen. */
  empty: string
  /** The Mailbox/get role this screen lists, compared without case. */
  role?: string
  /** starred says the rows are chosen by the message's `$flagged` keyword. */
  starred?: boolean
}

export const MAILBOX_SCREENS: readonly MailboxScreen[] = [
  { path: '/starred', label: 'Starred', icon: 'star', empty: 'No starred messages.', starred: true },
  { path: '/sent', label: 'Sent', icon: 'send', empty: 'No sent messages.', role: 'sent' },
]

/** screenAt is the screen one address draws, or undefined for any other. */
export function screenAt(path: string): MailboxScreen | undefined {
  return MAILBOX_SCREENS.find((screen) => screen.path === path)
}

/**
 * The names an account's Sent folder goes by when it carries no special-use flag.
 * The store's own Sent lookup reads the same three names
 * (server/internal/store/vacation.go:222-231), so a folder the vacation reply
 * would write into is the folder this screen lists.
 */
const SENT_NAMES = ['sent', 'sent items', 'sent mail']

/**
 * mailboxForRole finds the account's folder for a role. Mailbox/get answers a
 * role as the special-use flag spells it — `Sent`, with a capital S
 * (server/internal/jmap/mail/handler.go:874-876) — so the compare ignores case. A
 * server that sets no flag is answered by the folder's name instead, the way the
 * reference's own role lookup falls back; a folder that carries another role is
 * that role's folder, whatever it is called.
 */
export function mailboxForRole(folders: Folder[], role: string): Folder | undefined {
  const wanted = role.trim().toLowerCase()
  if (wanted === '') return undefined

  const byRole = folders.find((folder) => (folder.role ?? '').trim().toLowerCase() === wanted)
  if (byRole !== undefined) return byRole
  if (wanted !== 'sent') return undefined

  return folders.find(
    (folder) => (folder.role ?? '') === '' && SENT_NAMES.includes(folder.name.trim().toLowerCase()),
  )
}
