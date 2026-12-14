/*
 * The topbar clock, as data (#165).
 *
 * The chip said "8:53 am" in every time zone and never moved: the string was
 * written into web/src/App.tsx and nothing advanced it. The reference paints the
 * server's reading and ui--clock keeps it current
 * (templates/_partials/_clock.html.twig, assets/controllers/ui/clock_controller.js).
 *
 * The words are built from numbers rather than from an Intl pattern, because the
 * reference's reading is PHP's `g:i a` and no locale's Intl output is guaranteed
 * to match it character for character: a clock whose "pm" turns into "PM" on the
 * first tick looks broken (clock_controller.js:38-42). The zone and the 12- or
 * 24-hour choice are still the reader's own, so the reading is the one this
 * browser would print anywhere else.
 *
 * This module holds no React: web/src/ui/clock.test.mjs imports it with
 * node --test, and the chip that ticks over it is web/src/ui/Clock.tsx.
 */

export type ClockOptions = {
  /** The reader's zone, as Intl takes it. Absent leaves the browser's own. */
  timeZone?: string
  /** 12-hour with a meridiem, or 24-hour. Absent follows the reader's locale. */
  hour12?: boolean
  /** The locale the hour cycle is read from. Absent follows the browser's own. */
  locale?: string
}

/** One moment as numbers in one zone: the hour on a 24-hour cycle, and the minute. */
type ClockParts = { hour: number; minute: string }

function partsOf(now: Date, timeZone?: string): ClockParts {
  const format = new Intl.DateTimeFormat('en-CA', {
    timeZone,
    hour: '2-digit',
    minute: '2-digit',
    hourCycle: 'h23',
  })
  const found = new Map(format.formatToParts(now).map((part) => [part.type, part.value]))

  return { hour: Number(found.get('hour') ?? '0') % 24, minute: found.get('minute') ?? '00' }
}

/**
 * localeIs12Hour is the reader's own choice of clock, read from their locale the
 * way Intl reads it. A locale that names neither answers 24-hour, which is what
 * Intl resolves to as well.
 */
export function localeIs12Hour(locale?: string): boolean {
  return new Intl.DateTimeFormat(locale, { hour: 'numeric' }).resolvedOptions().hour12 === true
}

/** clockText is the chip's words for one moment: "8:53 am" or "16:53". */
export function clockText(now: Date, options: ClockOptions = {}): string {
  const { hour, minute } = partsOf(now, options.timeZone)
  const hour12 = options.hour12 ?? localeIs12Hour(options.locale)

  if (!hour12) {
    return `${String(hour).padStart(2, '0')}:${minute}`
  }

  return `${hour % 12 === 0 ? 12 : hour % 12}:${minute} ${hour < 12 ? 'am' : 'pm'}`
}

/** A beat past the boundary, so the reading is never the minute before. */
const TICK_GRACE_MS = 50

/**
 * msUntilNextMinute is how long the chip waits: to the next minute boundary, plus
 * a beat, then the same again. One timer per minute rather than one per second,
 * because nothing on the chip is finer than a minute
 * (clock_controller.js:74-82).
 */
export function msUntilNextMinute(nowMs: number): number {
  return 60_000 - (nowMs % 60_000) + TICK_GRACE_MS
}
