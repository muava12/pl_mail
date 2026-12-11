import { NavLink, Route, Routes } from 'react-router-dom'
import { CalendarMonth } from './ui/CalendarMonth'
import { CalendarPane } from './ui/CalendarPane'
import { INBOX_ROWS } from './ui/fixtures'
import { Icons } from './ui/icons'
import { MailList } from './ui/MailList'
import { Sidebar } from './ui/Sidebar'
import { ThreadView } from './ui/ThreadView'
import { threadFixture } from './ui/thread-fixtures'

function TopBar() {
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
        <button className="avatar" aria-label="Account">
          E
        </button>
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

export function App() {
  return (
    <div className="app">
      <TopBar />
      <MobileChips />
      <div className="body">
        <Sidebar />
        <Routes>
          <Route path="/" element={<MailList rows={INBOX_ROWS} />} />
          <Route path="/threads" element={<MailList empty="No threads yet." />} />
          <Route
            path="/threads/:id"
            element={<ThreadView subject={threadFixture.subject} messages={threadFixture.messages} />}
          />
          <Route path="/calendar" element={<CalendarMonth />} />
          <Route path="/settings" element={<MailList empty="Settings arrive in P14." />} />
          <Route path="*" element={<MailList empty="Nothing at this address." />} />
        </Routes>
        <CalendarPane />
      </div>
      <nav className="sr-only" aria-label="Main">
        <NavLink to="/">Inbox</NavLink>
        <NavLink to="/threads">Threads</NavLink>
        <NavLink to="/calendar">Calendar</NavLink>
        <NavLink to="/settings">Settings</NavLink>
      </nav>
    </div>
  )
}
