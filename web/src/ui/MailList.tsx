import { useMemo, useState } from 'react'

import { ApiError } from '../auth/api'
import { moveMessage } from '../mail/api'
import { buildFolderTree, flattenTree, treeFolders } from './folderTree'
import { announceFolders, useFolders } from './FolderTree'
import { Icons } from './icons'
import { MailRow, type MailRowData } from './MailRow'
import { SearchResults } from './SearchResults'

type Props = {
  /** The rows to draw. Missing or empty leaves the empty state, which is the
   *  same string the reference prints. */
  rows?: MailRowData[]
  empty?: string
  /** "Now" for the smart date in every row; see MailRow. */
  now?: Date
  /** 12- or 24-hour clock, the user's setting. */
  hour12?: boolean
  /** What the search box holds. While it is not empty the list shows the
   *  results instead of the rows, and the box keeps the focus it has: nothing
   *  in the results is focused or re-keyed on the way in. */
  query?: string
  /** onMoved reports that a message was filed into another folder, so the list
   *  that owns the rows can take it out. Given, every row carries a move control
   *  that offers the account's folders, nested ones included (#88). */
  onMoved?: (emailId: string, folderId: string) => void
}

// The list card: toolbar on top (select, chevron, envelope, card view), then the
// rows. Empty state is the same string the reference prints.
export function MailList({ rows = [], empty = 'No messages in this tab.', now, hour12, query = '', onMoved }: Props) {
  // The folders are read once here rather than once per row, in the order the
  // move menu draws them. A list with no move control reads none.
  const { folders } = useFolders(onMoved !== undefined)
  const moveTargets = useMemo(() => flattenTree(buildFolderTree(treeFolders(folders))), [folders])
  const [notice, setNotice] = useState('')

  const move = async (emailId: string, folderId: string) => {
    setNotice('')
    try {
      await moveMessage(emailId, folderId)
    } catch (cause) {
      setNotice(cause instanceof ApiError ? cause.message : 'The message could not be moved.')
      return
    }
    announceFolders()
    onMoved?.(emailId, folderId)
  }

  return (
    <section className="list" aria-label="Mail list">
      <div className="list-toolbar">
        <span className="check" aria-hidden="true" />
        <button className="icon-btn small" aria-label="Select">
          <Icons.ChevronDown size={13} />
        </button>
        <button className="icon-btn small" aria-label="Mark read">
          <Icons.Mail size={15} />
        </button>
        {notice !== '' ? (
          <span className="move-notice" role="status">
            {notice}
          </span>
        ) : null}
        <div className="spacer" />
        <button className="icon-btn small" aria-label="Card view">
          <Icons.Cards size={15} />
        </button>
        <button className="icon-btn small" aria-label="More">
          <Icons.Ellipsis size={15} />
        </button>
      </div>
      {/* The line the reference draws under the toolbar while a search runs:
          "Search results <query>" (templates/search/search.html.twig:21). It is
          a heading, not a label, because it is what the screen is about. */}
      {query.trim() === '' ? null : (
        <h2 className="list-title">
          Search results for <span className="list-title-query">{query.trim()}</span>
        </h2>
      )}
      <div className="list-body">
        {query.trim() !== '' ? (
          <SearchResults query={query} />
        ) : rows.length === 0 ? (
          <p className="empty">{empty}</p>
        ) : (
          <ul className="list-rows">
            {rows.map((row) => (
              <MailRow
                key={row.id}
                row={row}
                now={now}
                hour12={hour12}
                moveTargets={onMoved === undefined ? undefined : moveTargets}
                onMove={onMoved === undefined ? undefined : (folderId) => void move(row.id, folderId)}
              />
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}
