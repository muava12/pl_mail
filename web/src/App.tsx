import { NavLink, Route, Routes } from 'react-router-dom'

const nav = [
  { to: '/', label: 'Inbox' },
  { to: '/threads', label: 'Threads' },
  { to: '/settings', label: 'Settings' },
]

function Page({ title, body }: { title: string; body: string }) {
  return (
    <main className="page">
      <h1>{title}</h1>
      <p>{body}</p>
    </main>
  )
}

export function App() {
  const theme = document.documentElement.dataset.theme ?? 'default'
  return (
    <div className="shell">
      <nav className="sidebar" aria-label="Main">
        <span className="brand">plMail</span>
        {nav.map((item) => (
          <NavLink
            key={item.to}
            to={item.to}
            className={({ isActive }) => (isActive ? 'nav active' : 'nav')}
            end={item.to === '/'}
          >
            {item.label}
          </NavLink>
        ))}
        <span className="theme-badge">theme: {theme}</span>
      </nav>
      <Routes>
        <Route path="/" element={<Page title="Inbox" body="Scaffold. Mail arrives in P07." />} />
        <Route path="/threads" element={<Page title="Threads" body="Scaffold. Thread view arrives in P07." />} />
        <Route path="/settings" element={<Page title="Settings" body="Scaffold. Settings arrive in P14." />} />
        <Route path="*" element={<Page title="Not found" body="No such route." />} />
      </Routes>
    </div>
  )
}
