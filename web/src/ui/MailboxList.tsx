/*
 * One of the sidebar's fixed mail rows, listed (#165).
 *
 * Starred and Sent were links to nothing: the router had no route for either, so
 * both drew the wildcard's "Nothing at this address." Both are real lists now, and
 * this is the component behind them.
 *
 * What it reads is the same read the Inbox makes:
 *
 *   Starred  GET /api/mail/list?starred=1, the rows chosen by their `$flagged`
 *            keyword, because no folder holds that pile.
 *   Sent     GET /api/mail/folders for the folder that carries the `sent` role,
 *            then that folder's list — the route /folders/:id uses.
 *
 * An account without that folder is not an error: it has no such mail, and the
 * list says so in the screen's own words (`starred.empty`, `sent.empty`). The
 * wildcard's sentence belongs to an address nothing answers, and this address is
 * answered.
 */
import { useEffect, useState } from 'react'
import { useSearchParams } from 'react-router-dom'
import { ApiError } from '../auth/api'
import { listFolder, listFolders, listStarred, type InboxAnswer } from '../mail/api'
import { accountFromParam } from './accountScope'
import { rowData } from './InboxList'
import { MailList } from './MailList'
import type { MailRowData } from './MailRow'
import { mailboxForRole, type MailboxScreen } from './mailboxScreen'

type Props = {
  /** Which fixed row this is: its route, its words, and what chooses its rows. */
  screen: MailboxScreen
  /** What the search box holds. While it is not empty the list shows results. */
  query?: string
}

export function MailboxList({ screen, query = '' }: Props) {
  const [rows, setRows] = useState<MailRowData[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  // The account the address names (#246): the folder roles and the rows are one
  // account's, and the sidebar highlights the same one.
  const [params] = useSearchParams()
  const account = accountFromParam(params.get('account'))

  useEffect(() => {
    const controller = new AbortController()
    void (async () => {
      try {
        const answer = await readScreen(screen, controller.signal, account)
        if (controller.signal.aborted) return
        setRows(answer.emails.map(rowData))
        setError('')
      } catch (cause) {
        if (controller.signal.aborted) return
        setError(cause instanceof ApiError ? cause.message : `The ${screen.label} list could not be read.`)
      } finally {
        if (controller.signal.aborted) return
        setLoading(false)
      }
    })()

    return () => controller.abort()
    // One read per screen: the address is the state, so navigating remounts this.
  }, [screen, account])

  const empty = loading ? 'Loading…' : error !== '' ? error : screen.empty

  // A message that moved out of this list leaves the page, as in the Inbox.
  const onMoved = (emailId: string) => setRows((current) => current.filter((row) => row.id !== emailId))

  return <MailList rows={rows} empty={empty} query={query} onMoved={onMoved} />
}

/**
 * readScreen lists one screen's mail through the routes the Inbox uses. An
 * account with no folder for the screen's role holds nothing there, so the
 * answer is an empty one and the list draws the screen's empty state.
 */
async function readScreen(screen: MailboxScreen, signal: AbortSignal, account: number | null): Promise<InboxAnswer> {
  if (screen.starred === true) return listStarred(signal, account)

  const { folders } = await listFolders(signal, account)
  const folder = mailboxForRole(folders, screen.role ?? '')
  if (folder === undefined) {
    return { mailbox: { id: '', name: screen.label, total: 0, unread: 0 }, total: 0, emails: [] }
  }

  return listFolder(folder.id, signal, account)
}
