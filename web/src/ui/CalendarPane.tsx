import { Icons } from './icons'

// Docked calendar pane. The reference docks it on desktop and hides it behind the
// "Calendar" chip on mobile; both behaviours live here, plus the day header.
export function CalendarPane() {
  return (
    <section className="calendar" aria-label="Calendar">
      <div className="calendar-head">
        <button className="icon-btn small" aria-label="Previous day">
          <Icons.ChevronLeft size={14} />
        </button>
        <span className="day-chip">10</span>
        <button className="icon-btn small" aria-label="Next day">
          <Icons.ChevronRight size={14} />
        </button>
        {/* The date is the pane's heading, as it is in the reference
            (templates/calendar/_toolbar_shell.html.twig:159) — a span here put
            the pane's only title outside the page outline. */}
        <h2 className="calendar-date">Dec 10</h2>
        <div className="spacer" />
        <button className="icon-btn small" aria-label="Agenda view">
          <Icons.List size={14} />
        </button>
        <button className="icon-btn small" aria-label="More options">
          <Icons.ChevronDown size={13} />
        </button>
        <button className="btn-add" aria-label="New event">
          <Icons.Plus size={14} />
        </button>
        <button className="icon-btn small" aria-label="Calendar options">
          <Icons.Ellipsis size={15} />
        </button>
      </div>
      <div className="calendar-body">
        <Icons.Calendar size={26} className="calendar-empty-icon" />
        <p className="calendar-nothing">Nothing coming up</p>
        <button className="link-btn">New event</button>
      </div>
    </section>
  )
}
