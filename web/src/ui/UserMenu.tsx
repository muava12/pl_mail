// The avatar's menu (#145): the reference's user menu, opened from the avatar
// instead of navigating to Settings.
//
// ── Radix, not hand-rolled ─────────────────────────────────────────────────
// ADR-0003: interactivity comes from `@radix-ui/react-*`, looks from our own CSS.
// What a menu needs and a hand-rolled div gets wrong is exactly what is here:
// Enter and Space open it, the arrow keys and Home/End walk the rows, a typed
// letter jumps to a row, Escape closes it and puts focus back on the avatar, and
// a click or a pointerdown anywhere else closes it. The content is portalled,
// so the header's own stacking order cannot paint over it (the lesson
// tests/e2e/menu-escapes-pane.spec.ts carries for the reference's popover).
//
// ── The list ───────────────────────────────────────────────────────────────
// `userMenu.ts` holds it, entry for entry from
// templates/_partials/_topbar.html.twig, and `userMenu.test.mjs` fails when the
// two disagree. A row that the Go server has no screen or endpoint behind is
// drawn disabled: dropping it would hide what the reference offers, and linking
// it would land the person on an address this server does not answer.
import * as DropdownMenu from '@radix-ui/react-dropdown-menu'
import { Link } from 'react-router-dom'
import { useAuth } from '../auth/AuthGate'
import { Icons } from './icons'
import { USER_MENU_ENTRIES, USER_MENU_VERSION_LINE, type UserMenuEntry } from './userMenu'

/** One row, drawn as the reference draws it: glyph, label, and nothing else. */
function Row({ entry }: { entry: UserMenuEntry }) {
  const Glyph = Icons[glyphName(entry)]
  const body = (
    <>
      <Glyph size={14} className="user-menu-glyph" />
      <span className="user-menu-label">{entry.label}</span>
    </>
  )

  // A row with no destination is declared, not hidden: the same promise the
  // settings tree's coming-soon pages make.
  if (!entry.available) {
    return (
      <DropdownMenu.Item className="user-menu-row" disabled title="This server does not have this yet">
        {body}
      </DropdownMenu.Item>
    )
  }

  if (entry.action === 'sign-out') {
    return <SignOutRow>{body}</SignOutRow>
  }

  if (entry.href !== undefined) {
    return (
      <DropdownMenu.Item asChild>
        <a className="user-menu-row" href={entry.href} target="_blank" rel="noopener noreferrer">
          {body}
          <Icons.ExternalLink size={10} className="user-menu-external" />
        </a>
      </DropdownMenu.Item>
    )
  }

  return (
    <DropdownMenu.Item asChild>
      <Link className="user-menu-row" id={entry.id} to={entry.to ?? '/settings'}>
        {body}
      </Link>
    </DropdownMenu.Item>
  )
}

/** Signing out is the app's own call, not an address: the session cookie ends. */
function SignOutRow({ children }: { children: React.ReactNode }) {
  const { signOut } = useAuth()
  return (
    <DropdownMenu.Item className="user-menu-row" onSelect={() => void signOut()}>
      {children}
    </DropdownMenu.Item>
  )
}

function glyphName(entry: UserMenuEntry): keyof typeof Icons {
  switch (entry.icon) {
    case 'user':
      return 'User'
    case 'settings':
      return 'Settings'
    case 'admin':
      return 'Admin'
    case 'wand':
      return 'Wand'
    case 'sign-out':
      return 'SignOut'
    case 'sync':
      return 'Refresh'
    case 'star':
      return 'Star'
    case 'comment':
      return 'Comment'
    case 'android':
      return 'Android'
  }
}

export function UserMenu() {
  const { user } = useAuth()
  const initial = (user.nameFirst || user.email).slice(0, 1).toUpperCase()
  const displayName = `${user.nameFirst} ${user.nameLast}`.trim()

  const barEntries = USER_MENU_ENTRIES.filter((entry) => entry.phoneOnly !== true)
  const phoneEntries = USER_MENU_ENTRIES.filter((entry) => entry.phoneOnly === true)

  return (
    // `modal={false}`: the reference's menu closes on a click elsewhere and lets
    // that click land on what it hit. A modal Radix menu darkens the rest of the
    // page and swallows the first click, which is one click more than a person
    // expects from a menu that only closes.
    <DropdownMenu.Root modal={false}>
      <DropdownMenu.Trigger asChild>
        {/* The avatar, as the reference draws it: the initial, or the picture.
            A button, because it opens a menu now — it was a link to /settings. */}
        <button className="avatar" type="button" aria-label={`User menu for ${user.email}`}>
          {initial}
        </button>
      </DropdownMenu.Trigger>
      <DropdownMenu.Portal>
        <DropdownMenu.Content className="user-menu" sideOffset={8} align="end" aria-label="User menu">
          {/* Who this menu belongs to, above the rows, as the reference has it. */}
          <div className="user-menu-head">
            {displayName !== '' ? (
              <>
                <p className="user-menu-name">{displayName}</p>
                <p className="user-menu-address">{user.email}</p>
              </>
            ) : (
              <>
                <p className="user-menu-signed-in">Signed in as</p>
                <p className="user-menu-name">{user.email}</p>
              </>
            )}
          </div>

          {barEntries.map((entry) => (
            <Row key={entry.labelKey} entry={entry} />
          ))}

          {/* What the reference shows only on a phone (`class="sm:hidden"`): the
              bar above `sm` already carries Sync now and the help menu. */}
          <div className="user-menu-phone">
            <div className="user-menu-sep" />
            {phoneEntries.map((entry) => (
              <Row key={entry.labelKey} entry={entry} />
            ))}
            <p className="user-menu-version">{USER_MENU_VERSION_LINE}</p>
          </div>
        </DropdownMenu.Content>
      </DropdownMenu.Portal>
    </DropdownMenu.Root>
  )
}
