/*
 * The inbox: the signed-in person's own rows, read from the server.
 *
 * This is the list the root route draws. It asks GET /api/mail/list, which runs
 * Mailbox/get, Email/query and Email/get inside the Go server (server/cmd/
 * plmail/list_view.go), and hands the answer to MailList unchanged. The row
 * markup, the toolbar and the empty state are MailList's, so a real row and a
 * demo row are the same shape.
 *
 * An account with no messages shows the empty state. Nothing here invents a
 * row: an empty answer stays empty.
 *
 * An account that stored no IMAP host cannot fetch anything, and its empty list
 * would be a lie: it reads as "no mail" when nothing was ever read. That case
 * shows the prompt with a link to Settings → Mail server instead (#83).
 */
import { useEffect, useState } from 'react'
import { NavLink, useSearchParams } from 'react-router-dom'
import { ApiError } from '../auth/api'
import { listFolder, listInbox, type InboxRow } from '../mail/api'
import { accountsApi } from '../settings/api'
import { accountFromParam } from './accountScope'
import { MailList } from './MailList'
import { MAIL_SERVER_PROMPT, MAIL_SERVER_ROUTE, needsMailServer } from './mailServerPrompt'
import type { MailRowData } from './MailRow'

/** One answer row as the list draws it. The date is the message's own moment. */
export function rowData(row: InboxRow): MailRowData {
  return {
    id: row.id,
    threadId: row.threadId,
    sender: row.sender,
    senderAddress: row.senderAddress,
    subject: row.subject,
    snippet: row.preview,
    labels: row.labels,
    date: new Date(row.receivedAt),
    unread: row.unread,
    hasAttachment: row.hasAttachment,
  }
}

type Props = {
  /** What the search box holds. While it is not empty the list shows results. */
  query?: string
  /** One folder of the account to list instead of the Inbox (#88). The tree's
   *  rows link here; the root route leaves it out and draws the Inbox. */
  mailbox?: string
}

export function InboxList({ query = '', mailbox }: Props) {
  const [rows, setRows] = useState<MailRowData[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')
  const [noMailServer, setNoMailServer] = useState(false)
  // The account the address names (#246). Every view route answers it, and the
  // sidebar's highlighted row is read from the same query.
  const [params] = useSearchParams()
  const account = accountFromParam(params.get('account'))

  useEffect(() => {
    const controller = new AbortController()
    void (async () => {
      // The settings first: a mailbox with no host has nothing to list, and asking
      // for its rows would draw an empty inbox that is not empty, only unread.
      try {
        const { accounts } = await accountsApi.list()
        if (controller.signal.aborted) return
        if (needsMailServer(accounts)) {
          if (controller.signal.aborted) return
          setNoMailServer(true)
          setLoading(false)
          return
        }
      } catch (cause) {
        // A settings read that failed is not a reason to hide the list: fall
        // through and let the list's own error say what happened.
        if (controller.signal.aborted) return
      }

      try {
        const answer =
          mailbox === undefined
            ? await listInbox(controller.signal, account)
            : await listFolder(mailbox, controller.signal, account)
        if (controller.signal.aborted) return
        setRows(answer.emails.map(rowData))
        setError('')
      } catch (cause) {
        if (controller.signal.aborted) return
        setError(cause instanceof ApiError ? cause.message : 'The inbox could not be read.')
      } finally {
        if (controller.signal.aborted) return
        setLoading(false)
      }
    })()

    return () => controller.abort()
  }, [mailbox, account])

  // The prompt takes the list's place, so no empty state stands beside it.
  if (noMailServer) return <MailServerPrompt />

  // One line inside the card, the way the drafts folder says it: the toolbar and
  // the chrome stay, and only the body says what state the folder is in.
  const empty = loading ? 'Loading…' : error !== '' ? error : 'No messages in this tab.'

  // A message that moved out of this folder leaves the page: the list draws
  // what the folder holds now, and the counters came from announceFolders.
  const onMoved = (emailId: string) => setRows((current) => current.filter((row) => row.id !== emailId))

  return <MailList rows={rows} empty={empty} query={query} onMoved={onMoved} />
}

/**
 * MailServerPrompt is the inbox of an account that stored no mail server. It says
 * what is missing and links to the form that fills it in, and it draws no rows.
 */
function MailServerPrompt() {
  return (
    <section className="list" aria-label="Mail list">
      <div className="list-body">
        <div className="mail-server-prompt">
          <p className="empty">{MAIL_SERVER_PROMPT}</p>
          <NavLink className="btn-primary mail-server-link" to={MAIL_SERVER_ROUTE}>
            Set up your mail server
          </NavLink>
        </div>
      </div>
    </section>
  )
}
