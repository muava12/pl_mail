/*
 * The topbar's clock chip (#165).
 *
 * It was the literal string "8:53 am" in App.tsx: the same reading in every time
 * zone, and no tick. What is left here is the chip that a person sees, and the
 * clock beside it in web/src/ui/clock.ts holds the words and the waiting.
 *
 * The first reading is taken while the first render runs, so the slot is never
 * painted with a stale time and then corrected: there is no earlier paint of it.
 * After that the chip advances on the minute boundary, and at once when the tab
 * comes back — a timer in a background tab is throttled, and the back/forward
 * cache brings the page back with the old reading still in it
 * (assets/controllers/ui/clock_controller.js:14-27).
 */
import { useEffect, useState } from 'react'
import { clockText, msUntilNextMinute } from './clock'
import { Icons } from './icons'

export function ClockChip() {
  const [text, setText] = useState(() => clockText(new Date()))

  useEffect(() => {
    let timer = 0
    const tick = () => setText(clockText(new Date()))
    const schedule = () => {
      timer = window.setTimeout(() => {
        tick()
        schedule()
      }, msUntilNextMinute(Date.now()))
    }

    const onVisible = () => {
      if (document.visibilityState !== 'visible') return
      tick()
      schedule()
    }
    const onPageShow = (event: PageTransitionEvent) => {
      if (!event.persisted) return
      tick()
      schedule()
    }

    document.addEventListener('visibilitychange', onVisible)
    window.addEventListener('pageshow', onPageShow)
    // The markup this mounts into is not always a fresh page: the Back button
    // restores one as it was left. One reading on the way in costs nothing and
    // takes the stale one away.
    tick()
    schedule()

    return () => {
      window.clearTimeout(timer)
      document.removeEventListener('visibilitychange', onVisible)
      window.removeEventListener('pageshow', onPageShow)
    }
  }, [])

  return (
    <button className="chip chip-clock">
      <Icons.Clock />
      <span className="chip-clock-time">{text}</span>
    </button>
  )
}
