import { useState } from 'react'
import { Navigate, NavLink, Route, Routes, useLocation, useParams } from 'react-router-dom'
import { AuthGate } from './auth/AuthGate'
import { Admin } from './admin/Admin'
import { SelfTest } from './admin/SelfTest'
import { ComposeProvider, useCompose } from './compose/Composer'
import { DraftsList } from './drafts/DraftsList'
import { CalendarScreen } from './ui/CalendarScreen'
import { CalendarPane } from './ui/CalendarPane'
import { ClockChip } from './ui/Clock'
import { Icons } from './ui/icons'
import { ImportStatus } from './ui/ImportStatus'
import { InboxList } from './ui/InboxList'
import { MailboxList } from './ui/MailboxList'
import { MAILBOX_SCREENS } from './ui/mailboxScreen'
import { MailList } from './ui/MailList'
import { RouteBoundary } from './ui/RouteBoundary'
import { Sidebar } from './ui/Sidebar'
import { ThreadRoute } from './ui/ThreadRoute'
import { UserMenu } from './ui/UserMenu'
import { Settings } from './settings/Settings'

function TopBar({ query, onQueryChange }: { query: string; onQueryChange: (value: string) => void }) {
  return (
    <header className="topbar">
      <button className="icon-btn" aria-label="Menu">
        <Icons.Menu />
      </button>
      <a className="brand" href="/" aria-label="plMail">
        <span className="brand-mark">PL</span>
        <span className="brand-dot" aria-hidden="true" />
        <span className="brand-word">Mail</span>
      </a>
      <div className="search-wrap">
        <Icons.Search />
        {/* The box lives here and the state lives in App, so a result arriving
            under the list cannot remount the input and take the caret with it.
            Escape clears the query, which is the one shortcut a search box needs. */}
        <input
          className="search"
          placeholder="Search mail..."
          aria-label="Search mail"
          value={query}
          onChange={(event) => onQueryChange(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Escape') {
              event.preventDefault()
              onQueryChange('')
            }
          }}
        />
      </div>

      <div className="topbar-actions">
        {/* The real time, in the reader's own zone (#165). It used to be the
            literal "8:53 am", the same in every zone and never moving. */}
        <ClockChip />
        <button className="chip chip-active">
          <Icons.Mail />
          <span>Mail</span>
        </button>
        <button className="chip">
          <Icons.Layout />
          <span>Layout</span>
        </button>
        <button className="icon-btn" aria-label="Help">
          <Icons.Help />
        </button>
        <button className="icon-btn" aria-label="Refresh">
          <Icons.Refresh />
        </button>
        {/* The avatar opens the reference's user menu (#145). It was a link
            straight to /settings, which lost every other entry; Settings is one
            row of the menu, and it still lands on /settings. */}
        <UserMenu />
      </div>
    </header>
  )
}

/** FolderRoute reads the folder id out of the address and hands the list the
 *  same props the root gives it. */
function FolderRoute({ query }: { query: string }) {
  const { id } = useParams()
  return <InboxList query={query} mailbox={id} />
}

function MobileChips() {
  return (
    <div className="mobile-chips">
      <button className="chip chip-active chip-wide">
        <Icons.Inbox />
        <span>Mail list</span>
      </button>
      <NavLink className="chip chip-wide" to="/calendar">
        <Icons.Calendar />
        <span>Calendar</span>
      </NavLink>
    </div>
  )
}

/**
 * The app draws only for a signed-in person. AuthGate asks the server first, so
 * a server without an owner shows the setup form and a signed-out browser shows
 * the login form instead of a mailbox it cannot read.
 */
export function App() {
  return (
    <AuthGate>
      <Shell />
    </AuthGate>
  )
}

function Shell() {
  // What the search box holds. It is one piece of state for the whole shell:
  // the box is in the top bar and the results are in the list, and either one
  // re-rendering must not lose the other's focus.
  const [query, setQuery] = useState('')

  return (
    <ComposeProvider>
      <ShellBody query={query} onQueryChange={setQuery} />
    </ComposeProvider>
  )
}

// The dock and the screens share one compose state, so a row in Drafts and the
// Compose button open the same editor.
function ShellBody({ query, onQueryChange }: { query: string; onQueryChange: (value: string) => void }) {
  const { openBlank } = useCompose()
  // The boundary below is keyed by this, so one broken screen does not follow a
  // person to the next one: a navigation remounts it and the new screen draws.
  const { pathname } = useLocation()
  // Settings draws a pane of its own and no calendar, which is what the reference
  // does: its settings pages fill the width right of the mail sidebar and dock
  // nothing beside them. One column fewer is the whole of it — the mail screens
  // keep the three they have.
  const settingsScreen = pathname === '/settings' || pathname.startsWith('/settings/')

  return (
    <div className="app">
      <TopBar query={query} onQueryChange={onQueryChange} />
      {/* Settings has no chips row in the reference: on a phone its own pane and
          the tree's toggle are the whole screen, and 60px of mail navigation
          above them is 60px the page does not get. */}
      {settingsScreen ? null : <MobileChips />}
      {/* Setup starts the first import on the server (#75). The strip says what it
          is doing, and draws nothing once the ledger has closed. */}
      <ImportStatus />
      <div className={settingsScreen ? 'body body-no-calendar' : 'body'}>
        <Sidebar onCompose={openBlank} />
        {/* A screen that throws keeps the shell and says so (#104), instead of
            unmounting the page and leaving a blank one behind. */}
        <RouteBoundary key={pathname} route={pathname}>
          <Routes>
            {/* The root draws the signed-in person's own rows, from the server.
                Nothing on this screen comes from the bundle. */}
            <Route path="/" element={<InboxList query={query} />} />
            {/* One folder of the account, listed by the same view the root draws
                (#88). The id comes from the tree, and the server answers only the
                folders of the signed-in person's account. */}
            <Route path="/folders/:id" element={<FolderRoute query={query} />} />
            {/* The sidebar's Starred and Sent rows (#165). Both were links to
                nothing: no route answered either address, so both drew the
                wildcard's sentence. One route per row of MAILBOX_SCREENS, so a
                row on the sidebar is a screen here and the two cannot drift. */}
            {MAILBOX_SCREENS.map((screen) => (
              <Route key={screen.path} path={screen.path} element={<MailboxList screen={screen} query={query} />} />
            ))}
            <Route path="/drafts" element={<DraftsList />} />
            <Route path="/threads" element={<MailList empty="No threads yet." query={query} />} />
            <Route path="/threads/:id" element={<ThreadRoute />} />
            <Route path="/calendar" element={<CalendarScreen />} />
            <Route path="/settings" element={<Settings />} />
            {/* Every page of the settings tree, one route (#123). The tree itself
                decides what a slug means, and an address it does not have is sent
                to the default page. */}
            <Route path="/settings/*" element={<Settings />} />
            {/* The accounts are the first card of Settings and a route of their own
                (#93), so a link from the inbox prompt lands on the list.
                /settings/imap was the IMAP screen's address before the accounts
                screen took it over: a bookmark still lands somewhere real (#83). */}
            <Route path="/settings/imap" element={<Navigate to="/settings/accounts" replace />} />
            {/* The operator screen. It is a route of its own so a bookmark keeps
                working, and it decides nothing here: the server answers 403 to a
                session that carries no ROLE_ADMIN. */}
            <Route path="/admin" element={<Admin />} />
            {/* The self test is a route of its own for the same reason: it is a
                bookmark an operator keeps, and the run it starts costs each mail
                server one connection (#95). */}
            <Route path="/admin/self-test" element={<SelfTest />} />
            <Route path="*" element={<MailList empty="Nothing at this address." query={query} />} />
          </Routes>
        </RouteBoundary>
        {settingsScreen ? null : <CalendarPane />}
      </div>
      <nav className="sr-only" aria-label="Main">
        <NavLink to="/drafts">Drafts</NavLink>
        <NavLink to="/">Inbox</NavLink>
        <NavLink to="/threads">Threads</NavLink>
        <NavLink to="/calendar">Calendar</NavLink>
        <NavLink to="/admin">Operations</NavLink>
        <NavLink to="/admin/self-test">Self test</NavLink>
        <NavLink to="/settings">Settings</NavLink>
      </nav>
    </div>
  )
}
