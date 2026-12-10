// Minimal inline icon set, stroked with currentColor so themes restyle them.
// The reference draws its own set (10 logo motifs, ~40 UI glyphs); the port needs
// the same glyphs but not necessarily the same paths.

type IconProps = { size?: number; className?: string }

function svg(paths: React.ReactNode, { size = 16, className }: IconProps = {}) {
  return (
    <svg
      width={size}
      height={size}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      className={className}
      aria-hidden="true"
    >
      {paths}
    </svg>
  )
}

export const Icons = {
  Menu: (p?: IconProps) => svg(<><path d="M4 7h16" /><path d="M4 12h16" /><path d="M4 17h16" /></>, p),
  Search: (p?: IconProps) => svg(<><circle cx="11" cy="11" r="6.5" /><path d="M16 16l4 4" /></>, p),
  Clock: (p?: IconProps) => svg(<><circle cx="12" cy="12" r="8" /><path d="M12 8v4l3 2" /></>, p),
  Mail: (p?: IconProps) => svg(<><rect x="3" y="5" width="18" height="14" rx="2" /><path d="M3 7l9 6 9-6" /></>, p),
  Inbox: (p?: IconProps) => svg(<><path d="M4 5h16v10l-4 4H8l-4-4z" /><path d="M4 13h5l1 2h4l1-2h5" /></>, p),
  Layout: (p?: IconProps) => svg(<><rect x="3" y="4" width="18" height="16" rx="2" /><path d="M9 4v16" /><path d="M15 4v16" /></>, p),
  Help: (p?: IconProps) => svg(<><circle cx="12" cy="12" r="8" /><path d="M9.8 9.5a2.4 2.4 0 113.6 2.6c-.8.6-1.4 1-1.4 2" /><path d="M12 17h.01" /></>, p),
  Refresh: (p?: IconProps) => svg(<><path d="M20 11a8 8 0 10-2.3 5.7" /><path d="M20 5v6h-6" /></>, p),
  Plus: (p?: IconProps) => svg(<><path d="M12 5v14" /><path d="M5 12h14" /></>, p),
  ChevronDown: (p?: IconProps) => svg(<><path d="M6 9l6 6 6-6" /></>, p),
  ChevronLeft: (p?: IconProps) => svg(<><path d="M15 6l-6 6 6 6" /></>, p),
  ChevronRight: (p?: IconProps) => svg(<><path d="M9 6l6 6-6 6" /></>, p),
  Star: (p?: IconProps) => svg(<><path d="M12 4l2.5 5.2 5.7.8-4.1 4 1 5.7-5.1-2.8-5.1 2.8 1-5.7-4.1-4 5.7-.8z" /></>, p),
  Send: (p?: IconProps) => svg(<><path d="M4 12l16-8-6 16-2.5-6.5z" /></>, p),
  Drafts: (p?: IconProps) => svg(<><path d="M5 4h9l5 5v11H5z" /><path d="M14 4v5h5" /></>, p),
  Cards: (p?: IconProps) => svg(<><rect x="3" y="6" width="18" height="12" rx="2" /><path d="M7 10h4" /></>, p),
  Ellipsis: (p?: IconProps) => svg(<><circle cx="6" cy="12" r="1" /><circle cx="12" cy="12" r="1" /><circle cx="18" cy="12" r="1" /></>, p),
  Calendar: (p?: IconProps) => svg(<><rect x="3" y="5" width="18" height="16" rx="2" /><path d="M8 3v4" /><path d="M16 3v4" /><path d="M3 10h18" /></>, p),
  List: (p?: IconProps) => svg(<><path d="M8 7h12" /><path d="M8 12h12" /><path d="M8 17h12" /><path d="M4 7h.01" /><path d="M4 12h.01" /><path d="M4 17h.01" /></>, p),
  // Wordmark "PL" is drawn as a solid disc with letters, as the reference does.
  Logo: ({ size = 28 }: IconProps = {}) => (
    <svg width={size} height={size} viewBox="0 0 40 40" aria-hidden="true">
      <defs>
        <linearGradient id="logograd" x1="0" y1="0" x2="1" y2="1">
          <stop offset="0%" stopColor="#e35b4f" />
          <stop offset="100%" stopColor="#b93a34" />
        </linearGradient>
      </defs>
      <circle cx="20" cy="20" r="19" fill="url(#logograd)" />
      <text x="20" y="26" textAnchor="middle" fontFamily="system-ui, sans-serif" fontSize="15" fontWeight="700" fill="#fff">
        PL
      </text>
    </svg>
  ),
}
