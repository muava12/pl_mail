// The chrome glyphs, drawn inline and stroked with currentColor so a theme
// restyles them.
//
// WHAT THE PHP APP DRAWS. These are not its SVG files: the reference sets every
// toolbar glyph with a Font Awesome class on an empty <i> (importmap.php:30
// loads @fortawesome/fontawesome-free 7.3.0), so the geometry is a webfont
// glyph that the repo does not contain. Each export below names the class it
// stands in for and the template line that asks for it, and is drawn by hand to
// that glyph's shape. The logo is the one thing the PHP app does draw as SVG;
// it lives in logos.tsx, copied from templates/branding/motif/.
//
// 24-unit box, 1.7 stroke, round caps and joins: one pen for the whole set.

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

/** Same box, drawn solid: the glyphs Font Awesome sets in its solid style. */
function solid(paths: React.ReactNode, { size = 16, className }: IconProps = {}) {
  return (
    <svg width={size} height={size} viewBox="0 0 24 24" fill="currentColor" className={className} aria-hidden="true">
      {paths}
    </svg>
  )
}

export const Icons = {
  // fa-solid fa-bars — the burger (templates/_partials/_topbar.html.twig:32).
  Menu: (p?: IconProps) => svg(<><path d="M4 7h16" /><path d="M4 12h16" /><path d="M4 17h16" /></>, p),
  // fa-solid fa-magnifying-glass — the search field and the phone's search
  // button (templates/_partials/_topbar.html.twig:148,198).
  Search: (p?: IconProps) => svg(<><circle cx="11" cy="11" r="6.5" /><path d="M16 16l4 4" /></>, p),
  // fa-regular fa-clock — the clock chip's outline clock
  // (templates/_partials/_topbar.html.twig:395); the snoozed row reuses it in
  // the solid style (templates/_partials/_sidebar.html.twig:439).
  Clock: (p?: IconProps) => svg(<><circle cx="12" cy="12" r="8" /><path d="M12 7.5V12l3 2" /></>, p),
  // fa-regular fa-envelope — an unread message, and the mark-unread action
  // (templates/_partials/_list_toolbar.html.twig:466,361). The flap is a V from
  // the two top corners, the way the envelope is drawn.
  Mail: (p?: IconProps) => svg(<><rect x="3" y="5.5" width="18" height="13" rx="1.8" /><path d="M3.6 6.4 12 12.8l8.4-6.4" /></>, p),
  // fa-solid fa-inbox — the Inbox row (templates/_partials/_sidebar.html.twig:410).
  // A tray: the mouth runs across the box and dips in the middle.
  Inbox: (p?: IconProps) => svg(<><path d="M3 13.5V19h18v-5.5" /><path d="M3 13.5h4.5l1.5 2.5h6l1.5-2.5H21" /><path d="M3 13.5 6.5 5h11L21 13.5" /></>, p),
  // fa-solid fa-table-columns — the Layout menu button
  // (templates/_partials/_topbar.html.twig:473). One divider: two columns.
  Layout: (p?: IconProps) => svg(<><rect x="3" y="4.5" width="18" height="15" rx="2" /><path d="M9.5 4.5v15" /></>, p),
  // fa-regular fa-circle-question — the help menu
  // (templates/_partials/_topbar.html.twig:519).
  Help: (p?: IconProps) => svg(<><circle cx="12" cy="12" r="8.5" /><path d="M9.6 9.4a2.5 2.5 0 113.8 2.7c-.9.6-1.4 1-1.4 2" /><path d="M12 17.2h.01" /></>, p),
  // fa-solid fa-rotate — Sync now (templates/_partials/_topbar.html.twig:598).
  // A three-quarter turn with its arrowhead.
  Refresh: (p?: IconProps) => svg(<><path d="M20 12a8 8 0 11-2.7-6" /><path d="M20.5 3.5V9H15" /></>, p),
  // fa-solid fa-plus — Compose and the sidebar's add buttons
  // (templates/_partials/_sidebar.html.twig:692).
  Plus: (p?: IconProps) => svg(<><path d="M12 5v14" /><path d="M5 12h14" /></>, p),
  // fa-solid fa-xmark — close a window, drop a chip: the compose window's own
  // Close (templates/compose/_window.html.twig:431) and the remove-attachment
  // button (templates/compose/_attachments.html.twig:320), the two the port draws
  // with a typed × instead. It is the reference's most used glyph after the
  // chevrons: 26 of them across the templates.
  Xmark: (p?: IconProps) => svg(<><path d="M6 6l12 12" /><path d="M18 6L6 18" /></>, p),
  // fa-solid fa-chevron-down / -left / -right — disclosure and paging
  // (templates/_partials/_sidebar.html.twig:800,
  // templates/_partials/_list_toolbar.html.twig:545,552).
  ChevronDown: (p?: IconProps) => svg(<><path d="M6 9.5l6 6 6-6" /></>, p),
  ChevronLeft: (p?: IconProps) => svg(<><path d="M14.5 6l-6 6 6 6" /></>, p),
  ChevronRight: (p?: IconProps) => svg(<><path d="M9.5 6l6 6-6 6" /></>, p),
  // fa-solid fa-paperclip — the row's attachment mark, drawn by
  // thread_row.html.twig:940-944 and :1153-1157. The clip runs from its top right
  // down and round, twice, the way the webfont draws it.
  Paperclip: (p?: IconProps) => svg(<><path d="M20 11l-8.5 8.5a4.6 4.6 0 01-6.5-6.5L13.5 4.5a3 3 0 014.3 4.3L9 17.5" /></>, p),
  // fa-solid fa-star — the Starred row and the star action
  // (templates/_partials/_sidebar.html.twig:435,
  // templates/_partials/_list_toolbar.html.twig:356). Solid, so a starred row
  // reads as starred and an unstarred one is the outline a theme can dim.
  Star: (p?: IconProps) => solid(<><path d="M12 3.4l2.6 5.3 5.9.86-4.25 4.14 1 5.86L12 16.8l-5.25 2.76 1-5.86L3.5 9.56l5.9-.86z" /></>, p),
  // fa-solid fa-paper-plane — Sent (templates/_partials/_sidebar.html.twig:437).
  Send: (p?: IconProps) => solid(<><path d="M2.4 11.2 21.6 3.3l-7 18.1-3.4-7.7z" /><path d="M11.2 13.7 21.6 3.3" stroke="currentColor" strokeWidth="1.2" fill="none" /></>, p),
  // fa-solid fa-file-lines — Drafts (templates/_partials/_sidebar.html.twig:438).
  // A page with its corner turned down and two lines of text.
  Drafts: (p?: IconProps) => svg(<><path d="M6 3.5h7l5 5v12H6z" /><path d="M13 3.5v5h5" /><path d="M9 13h6" /><path d="M9 16.5h6" /></>, p),
  // No PHP counterpart: the reference list toolbar has no card/list view toggle
  // (templates/_partials/_list_toolbar.html.twig:296-368), so this is the port's
  // own control and the glyph stands for itself — one card, one line in it.
  Cards: (p?: IconProps) => svg(<><rect x="3" y="5.5" width="18" height="13" rx="2" /><path d="M6.5 10h5" /><path d="M6.5 13.5h9" /></>, p),
  // fa-solid fa-ellipsis-vertical — the row's More menu
  // (templates/_partials/_list_toolbar.html.twig:345).
  Ellipsis: (p?: IconProps) => solid(<><circle cx="12" cy="5.2" r="1.6" /><circle cx="12" cy="12" r="1.6" /><circle cx="12" cy="18.8" r="1.6" /></>, p),
  // fa-regular fa-folder — a folder row of the tree (#88). The reference has no
  // such row (its sidebar draws fixed folders only), so the glyph is the drawn
  // folder: a tab on the left and a body.
  Folder: (p?: IconProps) => svg(<><path d="M3.5 6.8a1.6 1.6 0 011.6-1.6h4l2 2.4h6.8a1.6 1.6 0 011.6 1.6v8a1.6 1.6 0 01-1.6 1.6H5.1a1.6 1.6 0 01-1.6-1.6z" /></>, p),
  // fa-regular fa-calendar — the Calendar row
  // (templates/_partials/_sidebar.html.twig:763).
  Calendar: (p?: IconProps) => svg(<><rect x="3" y="5.5" width="18" height="15" rx="2" /><path d="M8 3v4" /><path d="M16 3v4" /><path d="M3 10h18" /></>, p),
  // fa-solid fa-list-ul — the agenda view
  // (templates/calendar/_toolbar_shell.html.twig:94).
  List: (p?: IconProps) => svg(<><path d="M8.5 7h11.5" /><path d="M8.5 12h11.5" /><path d="M8.5 17h11.5" /><circle cx="4.6" cy="7" r="1.1" /><circle cx="4.6" cy="12" r="1.1" /><circle cx="4.6" cy="17" r="1.1" /></>, p),

  // ── The avatar's menu (#145) ───────────────────────────────────────────
  // fa-solid fa-user — Profile (templates/_partials/_topbar.html.twig:714).
  // A head over a shoulder.
  User: (p?: IconProps) => svg(<><circle cx="12" cy="8.6" r="3.4" /><path d="M5.4 19.4a6.9 6.9 0 0113.2 0" /></>, p),
  // fa-solid fa-gear — Settings (topbar:728). Eight teeth, so the ring is drawn
  // once and the spokes mark the teeth.
  Settings: (p?: IconProps) =>
    svg(
      <>
        <circle cx="12" cy="12" r="3.1" />
        <path d="M12 3.2v2.1M12 18.7v2.1M3.2 12h2.1M18.7 12h2.1M5.8 5.8l1.5 1.5M16.7 16.7l1.5 1.5M18.2 5.8l-1.5 1.5M7.3 16.7l-1.5 1.5" />
      </>,
      p,
    ),
  // fa-solid fa-gauge-high — Admin (topbar:745): a dial with its needle at the
  // fast end.
  Admin: (p?: IconProps) =>
    svg(
      <>
        <path d="M3.6 17.4a9 9 0 1116.8 0" />
        <path d="M12 12.6l4.2-4.6" />
        <circle cx="12" cy="13.4" r="1.3" />
      </>,
      p,
    ),
  // fa-solid fa-wand-magic-sparkles — Run setup again (topbar:771).
  Wand: (p?: IconProps) =>
    svg(
      <>
        <path d="M4.2 19.8 15.6 8.4" />
        <path d="M13.4 6.2l4.4 4.4" />
        <path d="M18.6 3.2v2.6M17.3 4.5h2.6M8 3.4v2M7 4.4h2M20 12.6v2M19 13.6h2" />
      </>,
      p,
    ),
  // fa-solid fa-right-from-bracket — Sign out (topbar:788): a gate the arrow
  // leaves through.
  SignOut: (p?: IconProps) =>
    svg(
      <>
        <path d="M14.4 4.6H6.2a1.8 1.8 0 00-1.8 1.8v11.2a1.8 1.8 0 001.8 1.8h8.2" />
        <path d="M15.6 8.4 19.2 12l-3.6 3.6" />
        <path d="M19.2 12H10.4" />
      </>,
      p,
    ),
  // fa-regular fa-comment — Send feedback (topbar:838).
  Comment: (p?: IconProps) =>
    svg(<><path d="M4 5.8h16v10.4H12.6L8 20v-3.8H4z" /></>, p),
  // fa-brands fa-android — plMail for Android (topbar:846): the head over the
  // antennae and the two arms.
  Android: (p?: IconProps) =>
    svg(
      <>
        <path d="M6 16.4a6 6 0 0112 0z" />
        <path d="M8.6 7 6.9 4.3M15.4 7l1.7-2.7" />
        <path d="M9.6 13h.01M14.4 13h.01" />
      </>,
      p,
    ),
  // fa-solid fa-arrow-up-right-from-square — the marker on the Android row that
  // says the link leaves the app (topbar:848).
  ExternalLink: (p?: IconProps) =>
    svg(
      <>
        <path d="M13.4 4.6h6v6" />
        <path d="M19.4 4.6 11 13" />
        <path d="M17.4 14.6v3.6a1.8 1.8 0 01-1.8 1.8H5.8A1.8 1.8 0 014 18.2V8.4a1.8 1.8 0 011.8-1.8h3.6" />
      </>,
      p,
    ),
}
