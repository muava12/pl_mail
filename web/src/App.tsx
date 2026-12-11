import { NavLink, Route, Routes } from 'react-router-dom'
import { AuthGate, useAuth } from './auth/AuthGate'
import { ComposeProvider, useCompose } from './compose/Composer'
import { DraftsList } from './drafts/DraftsList'
import { AppPasswords } from './ui/AppPasswords'
import { CalendarMonth } from './ui/CalendarMonth'
import { CalendarPane } from './ui/CalendarPane'
import { INBOX_ROWS } from './ui/fixtures'
import { Icons } from './ui/icons'
import { MailList } from './ui/MailList'
import { Sidebar } from './ui/Sidebar'
import { ThreadView } from './ui/ThreadView'
import { threadFixture } from './ui/thread-fixtures'

function TopBar() {
  const { user } = useAuth()
  const initial = (user.nameFirst || user.email).slice(0, 1).toUpperCase()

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
        <input className="search" placeholder="Search mail..." aria-label="Search mail" />
      </div>

      <div className="topbar-actions">
        <button className="chip chip-clock">
          <Icons.Clock />
          <span>8:53 am</span>
        </button>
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
        <NavLink className="avatar" to="/settings" aria-label={`Account: ${user.email}`}>
          {initial}
        </NavLink>
      </div>
    </header>
  )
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
  return (
    <ComposeProvider>
      <ShellBody />
    </ComposeProvider>
  )
}

// The dock and the screens share one compose state, so a row in Drafts and the
// Compose button open the same editor.
function ShellBody() {
  const { openBlank } = useCompose()

  return (
    <div className="app">
      <TopBar />
      <MobileChips />
      <div className="body">
        <Sidebar onCompose={openBlank} />
        <Routes>
          <Route path="/" element={<MailList rows={INBOX_ROWS} />} />
          <Route path="/drafts" element={<DraftsList />} />
          <Route path="/threads" element={<MailList empty="No threads yet." />} />
          <Route
            path="/threads/:id"
            element={<ThreadView subject={threadFixture.subject} messages={threadFixture.messages} />}
          />
          <Route path="/calendar" element={<CalendarMonth />} />
          <Route path="/settings" element={<AppPasswords />} />
          <Route path="*" element={<MailList empty="Nothing at this address." />} />
        </Routes>
        <CalendarPane />
      </div>
      <nav className="sr-only" aria-label="Main">
        <NavLink to="/drafts">Drafts</NavLink>
        <NavLink to="/">Inbox</NavLink>
        <NavLink to="/threads">Threads</NavLink>
        <NavLink to="/calendar">Calendar</NavLink>
        <NavLink to="/settings">Settings</NavLink>
      </nav>
    </div>
  )
}
