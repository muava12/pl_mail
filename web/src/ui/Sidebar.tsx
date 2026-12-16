import { NavLink } from 'react-router-dom'
import { AccountList } from './AccountList'
import { FolderTree } from './FolderTree'
import { Icons } from './icons'
import { MAILBOX_SCREENS, type MailboxScreen } from './mailboxScreen'

// The four fixed rows, with Starred and Sent taken from the screen data so a row
// can never point at an address the router does not draw (#165).
const screenIcons: Record<MailboxScreen['icon'], typeof Icons.Inbox> = { star: Icons.Star, send: Icons.Send }
const nav = [
  { to: '/', label: 'Inbox', Icon: Icons.Inbox },
  ...MAILBOX_SCREENS.map((screen) => ({ to: screen.path, label: screen.label, Icon: screenIcons[screen.icon] })),
  { to: '/drafts', label: 'Drafts', Icon: Icons.Drafts },
]

// Layout and labels come from the PHP sidebar (templates/_partials/sidebar):
// Compose, four fixed folders, More, then LABELS and ACCOUNTS sections that stay
// visible when empty.
export function Sidebar({ onCompose }: { onCompose?: () => void }) {
  return (
    <aside className="sidebar">
      <button className="compose" type="button" data-testid="compose-open" onClick={onCompose}>
        <Icons.Plus size={15} />
        <span>Compose</span>
      </button>

      <nav className="folder-nav" aria-label="Folders">
        {nav.map(({ to, label, Icon }) => (
          <NavLink key={to} to={to} end={to === '/'} className={({ isActive }) => (isActive ? 'folder active' : 'folder')}>
            <Icon size={15} />
            <span>{label}</span>
          </NavLink>
        ))}
        <button className="folder">
          <Icons.ChevronRight size={14} />
          <span>More</span>
        </button>
        {/* The operator screen. It is offered to everybody on purpose: the
            server, not this link, decides who may read it. */}
        <NavLink to="/admin" className={({ isActive }) => (isActive ? 'folder active' : 'folder')}>
          <Icons.Layout size={15} />
          <span>Operations</span>
        </NavLink>
      </nav>

      {/* The account's own folders, and the three writes on them (#88). The
          four fixed rows above keep their place and their size. */}
      <FolderTree />

      <section className="side-section">
        <header>
          <Icons.ChevronDown size={12} />
          <span className="side-heading">Labels</span>
        </header>
        <p className="side-empty">No labels yet</p>
      </section>

      {/* One row per account of the signed-in person (#246), the port of the
          reference's ACCOUNTS section: the name opens that account, the chevron
          opens its folders, and the URL says which account the page is on. */}
      <AccountList />
    </aside>
  )
}
