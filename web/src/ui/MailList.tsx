import { Icons } from './icons'

type Props = { empty?: string }

// The list card: toolbar on top (select, chevron, envelope, card view), then the
// rows. Empty state is the same string the reference prints.
export function MailList({ empty = 'No messages in this tab.' }: Props) {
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
        <p className="empty">{empty}</p>
      </div>
    </section>
  )
}
