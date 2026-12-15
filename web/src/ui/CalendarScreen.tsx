import { useState } from 'react'

import { CalendarMonth } from './CalendarMonth'
import { CalendarWeek } from './CalendarWeek'

// The calendar screen: one of two grids, and the month is the one it opens on.
//
// The week is the surface the write gestures live on (#216): it has a time axis,
// and a click, a drag and an edge are decisions about a day and an hour. The
// month keeps its own click-to-create on a day, which is all a cell can decide.
type View = 'month' | 'week'

export function CalendarScreen() {
  const [view, setView] = useState<View>('month')

  return (
    <div className="cal-screen">
      <nav className="cal-view-switch" aria-label="Calendar view">
        {(['month', 'week'] as View[]).map((name) => (
          <button
            key={name}
            type="button"
            className={name === view ? 'chip cal-view-on' : 'chip'}
            aria-pressed={name === view}
            onClick={() => setView(name)}
          >
            {name === 'month' ? 'Month' : 'Week'}
          </button>
        ))}
      </nav>
      {view === 'month' ? <CalendarMonth /> : <CalendarWeek />}
    </div>
  )
}
