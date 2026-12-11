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
}

// The list card: toolbar on top (select, chevron, envelope, card view), then the
// rows. Empty state is the same string the reference prints.
export function MailList({ rows = [], empty = 'No messages in this tab.', now, hour12, query = '' }: Props) {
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
        <div className="spacer" />
        <button className="icon-btn small" aria-label="Card view">
          <Icons.Cards size={15} />
        </button>
        <button className="icon-btn small" aria-label="More">
          <Icons.Ellipsis size={15} />
        </button>
      </div>
      <div className="list-body">
        {query.trim() !== '' ? (
          <SearchResults query={query} />
        ) : rows.length === 0 ? (
          <p className="empty">{empty}</p>
        ) : (
          <ul className="list-rows">
            {rows.map((row) => (
              <MailRow key={row.id} row={row} now={now} hour12={hour12} />
            ))}
          </ul>
        )}
      </div>
    </section>
  )
}
