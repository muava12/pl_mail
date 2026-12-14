/*
 * A menu leaves along the path it arrived on (docs: apple-design §7, "if
 * something disappears one way, we expect it to emerge from where it came").
 *
 * React's conditional render unmounts the list in the same frame the close
 * lands, so an exit animation would never play: the node is gone before its
 * first frame. This keeps the node on screen for one exit duration and hands
 * back the class that drives the way out, so a menu that opened from its trigger
 * with a short settle goes back to that trigger the same way.
 *
 * The duration is read from the same preference the stylesheet reads, so the
 * timer and the animation cannot disagree: a reduced-motion person gets a
 * 140ms cross-fade, everyone else the 120ms settle (--motion-fast).
 */
import { useEffect, useRef, useState } from 'react'

/** The settle the stylesheet uses for a menu: var(--motion-fast). */
export const MENU_MOTION_MS = 120
/** The cross-fade a reduced-motion person gets instead. Keep this equal to the
 *  animation-duration in the prefers-reduced-motion block of styles.css. */
export const MENU_FADE_MS = 140

/** How long this browser takes to let a menu go. */
export function exitMs(reduceMotion?: boolean): number {
  const reduce =
    reduceMotion ??
    (typeof window !== 'undefined' && typeof window.matchMedia === 'function'
      ? window.matchMedia('(prefers-reduced-motion: reduce)').matches
      : false)
  return reduce ? MENU_FADE_MS : MENU_MOTION_MS
}

export type Presence = {
  /** Whether the node belongs in the DOM at all: true while open, and for one
   *  exit duration after it closes. */
  mounted: boolean
  /** Whether that extra frame is the way out, so the caller can add the class. */
  closing: boolean
}

export function usePresence(open: boolean, ms: number = exitMs()): Presence {
  const [presence, setPresence] = useState<Presence>({ mounted: open, closing: false })
  const mounted = useRef(open)
  const timer = useRef<ReturnType<typeof setTimeout> | null>(null)

  useEffect(() => {
    mounted.current = presence.mounted
  }, [presence.mounted])

  useEffect(() => {
    if (timer.current !== null) {
      clearTimeout(timer.current)
      timer.current = null
    }
    if (open) {
      setPresence({ mounted: true, closing: false })
      return
    }
    // Only a menu that is still on screen has a path to walk back.
    if (!mounted.current) return
    setPresence({ mounted: true, closing: true })
    timer.current = setTimeout(() => {
      setPresence({ mounted: false, closing: false })
      timer.current = null
    }, ms)
    return () => {
      if (timer.current !== null) {
        clearTimeout(timer.current)
        timer.current = null
      }
    }
  }, [open, ms])

  return presence
}
