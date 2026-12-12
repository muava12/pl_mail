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
 */
import { useEffect, useState } from 'react'
import { ApiError } from '../auth/api'
import { listInbox, type InboxRow } from '../mail/api'
import { MailList } from './MailList'
import type { MailRowData } from './MailRow'

/** One answer row as the list draws it. The date is the message's own moment. */
export function rowData(row: InboxRow): MailRowData {
  return {
    id: row.id,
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
}

export function InboxList({ query = '' }: Props) {
  const [rows, setRows] = useState<MailRowData[]>([])
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState('')

  useEffect(() => {
    const controller = new AbortController()
    listInbox(controller.signal)
      .then((answer) => {
        setRows(answer.emails.map(rowData))
        setError('')
      })
      .catch((cause: unknown) => {
        if (controller.signal.aborted) return
        setError(cause instanceof ApiError ? cause.message : 'The inbox could not be read.')
      })
      .finally(() => {
        if (controller.signal.aborted) return
        setLoading(false)
      })

    return () => controller.abort()
  }, [])

  // One line inside the card, the way the drafts folder says it: the toolbar and
  // the chrome stay, and only the body says what state the folder is in.
  const empty = loading ? 'Loading…' : error !== '' ? error : 'No messages in this tab.'

  return <MailList rows={rows} empty={empty} query={query} />
}
