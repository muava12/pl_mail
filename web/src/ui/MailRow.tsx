/*
 * One row of the mail list, transcribed from
 * templates/_partials/_thread_row.html.twig.
 *
 * The twig row is 1200 lines because it carries every variant at once: three
 * container widths, drafts, scheduled sends, spam menus, swipe actions. What is
 * ported here is the part the reference screenshot shows (docs/screenshots/
 * inbox.png): avatar, sender, subject, snippet, label pills, attachment mark and
 * the smart date. Nothing interactive yet, so nothing here posts anything.
 */
import type { JSX } from 'react'

/** One row of the list. The reference names these fields across ThreadRow and
 *  TemplateRow for the thread row (`sender`, `subjectLine`, `snippet`, `date`). */
export type MailRowData = {
  id: string
  /** Display name, printed as-is. The row truncates it with an ellipsis, the
   *  same way `truncate` does in the twig (line 646). */
  sender: string
  /** The address behind the name. Only the avatar uses it, as the seed of the
   *  tone, so the same person keeps the same circle everywhere
   *  (SenderAvatarExtension.php:20-24). */
  senderAddress: string
  subject: string
  snippet: string
  labels?: string[]
  date: Date
  unread?: boolean
  /** Messages in the conversation. The twig prints the count only when there is
   *  more than one (line 710-712). */
  count?: number
  hasAttachment?: boolean
}

/*
 * The palette and its seeds, from SenderAvatarExtension.php:39-47 and :208-217.
 *
 * crc32 of the lowercased, trimmed address modulo the palette: derived, not
 * stored, so the circle for one person is the same on every device. The tones
 * are muted on purpose — 36px of saturated colour beside a subject pulls the eye
 * off the words. Each tone has a light and a dark shade (:44-48) because a tone
 * that reads as quiet on white is invisible on near-black.
 */
const TONES = ['tone-0', 'tone-1', 'tone-2', 'tone-3', 'tone-4', 'tone-5', 'tone-6', 'tone-7'] as const

/*
 * The same eight buckets as literal colours, for the one place that paints an
 * avatar without a class: the thread view sets its circle through a style
 * attribute (web/src/ui/ThreadView.tsx). These are the light-mode shades of
 * SenderAvatarExtension.php:43-52, in the same order, so a sender keeps one
 * colour in the list and in the conversation.
 */
const SHADES = ['#a8563a', '#2f6b52', '#2f5d8a', '#5b5aa0', '#6b6a1f', '#8a4a63', '#2f6d6b', '#8a6a2f'] as const

// CRC-32 (the polynomial PHP's crc32() uses), so a fixture address lands in the
// same bucket here as it would behind the reference.
const CRC_TABLE = (() => {
  const table = new Uint32Array(256)
  for (let i = 0; i < 256; i += 1) {
    let c = i
    for (let bit = 0; bit < 8; bit += 1) c = (c & 1) !== 0 ? 0xedb88320 ^ (c >>> 1) : c >>> 1
    table[i] = c >>> 0
  }
  return table
})()

function crc32(value: string): number {
  const bytes = new TextEncoder().encode(value)
  let crc = 0xffffffff
  for (const byte of bytes) {
    crc = (CRC_TABLE[(crc ^ byte) & 0xff] ?? 0) ^ (crc >>> 8)
  }
  return (crc ^ 0xffffffff) >>> 0
}

/** The avatar's background class for a sender (SenderAvatarExtension.php:208-217). */
export function senderTone(address: string | null | undefined): string {
  const normalised = (address ?? '').toLowerCase().trim()
  if (normalised === '') return TONES[0]
  return TONES[crc32(normalised) % TONES.length] ?? TONES[0]
}

/** The same bucket as a colour, for a circle painted by style. */
export function senderShade(address: string | null | undefined): string {
  const normalised = (address ?? '').toLowerCase().trim()
  if (normalised === '') return SHADES[0]
  return SHADES[crc32(normalised) % SHADES.length] ?? SHADES[0]
}

/**
 * The letter on the avatar: the first letter or digit of the name, else of the
 * address, else "?" (SenderAvatarExtension.php:224-232). Punctuation is skipped
 * so a sender stored as "(no sender)" does not get a bracket.
 */
export function senderInitial(name: string | null | undefined, fallback?: string | null): string {
  for (const candidate of [name ?? '', fallback ?? '']) {
    const match = /[\p{L}\p{N}]/u.exec(candidate)
    if (match !== null) return match[0].toUpperCase()
  }
  return '?'
}

/** "10:46 am" (ClockFormat.php:43-46) — the meridiem lower-case and spaced. */
function clockTime(date: Date, hour12: boolean): string {
  const formatter = new Intl.DateTimeFormat('en', {
    hour: 'numeric',
    minute: '2-digit',
    hour12,
    hourCycle: hour12 ? 'h12' : 'h23',
  })
  const time = formatter.format(date)
  return hour12 ? time.replace(/\s(AM|PM)$/, (meridiem) => meridiem.toLowerCase()) : time
}

/**
 * The date as the list prints it (thread_row.html.twig:967-973).
 *
 * Today shows the time, an earlier day in this year shows the day and the
 * abbreviated month, and another year adds the year. The reference renders the
 * two date forms through `|intl_date` so the arrangement follows the reader's
 * language (LocaleDateExtension.php:52-60); only `en` is wired here, and the
 * skeleton behind it is copied as `en` renders it, "Oct 1".
 */
export function formatRowDate(date: Date, now: Date, hour12 = true): string {
  const sameDay =
    date.getFullYear() === now.getFullYear() &&
    date.getMonth() === now.getMonth() &&
    date.getDate() === now.getDate()

  if (sameDay) return clockTime(date, hour12)

  const sameYear = date.getFullYear() === now.getFullYear()
  const monthDay = new Intl.DateTimeFormat('en', { month: 'short', day: 'numeric' }).format(date)

  return sameYear ? monthDay : `${monthDay}, ${date.getFullYear()}`
}

/*
 * The paperclip, from thread_row.html.twig:940-944 and :1153-1157. The
 * reference reads it out of Font Awesome; web/src/ui/icons.tsx is held by
 * another slice, so this one keeps its own glyph until that file has one.
 */
function Paperclip(): JSX.Element {
  return (
    <svg
      width={12}
      height={12}
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth={1.8}
      aria-hidden="true"
    >
      <path d="M20 11l-8.5 8.5a4.6 4.6 0 01-6.5-6.5L13.5 4.5a3 3 0 014.3 4.3L9 17.5" />
    </svg>
  )
}

type Props = {
  row: MailRowData
  /** "Now" for the smart date. Passed in so a demo or a test can pin it. */
  now?: Date
  /** 12- or 24-hour clock, the user's setting (ClockFormat.php:16-19). */
  hour12?: boolean
}

export function MailRow({ row, now = new Date(), hour12 = true }: Props) {
  const unread = row.unread === true
  const count = row.count ?? 1
  const labels = row.labels ?? []

  return (
    <li className={unread ? 'mail-row is-unread' : 'mail-row'}>
      {/*
        The avatar, 36px, doubling as the row's checkbox in the reference
        (thread_row.html.twig:518-525). Nothing is selectable yet, so the circle
        is decoration and stays out of the accessibility tree.
      */}
      <span className={`row-avatar ${senderTone(row.senderAddress)}`} aria-hidden="true">
        {senderInitial(row.sender, row.senderAddress)}
      </span>

      {/* Sender column: 10rem wide at this width so subjects line up down the
          list (thread_row.html.twig:564), and semibold only while unread
          (:646). */}
      <span className={unread ? 'row-sender is-strong' : 'row-sender'}>{row.sender}</span>

      <div className="row-content">
        <div className="row-line">
          {/* Subject, capped at 45% of the line so the snippet beside it keeps
              the rest (thread_row.html.twig:676). */}
          <span className={unread ? 'row-subject is-strong' : 'row-subject'}>
            {row.subject}
            {count > 1 ? <span className="row-count">({count})</span> : null}
          </span>
          <span className="row-snippet">{row.snippet}</span>
        </div>

        {/*
          Label pills, on their own line under the subject. The reference draws
          them as an outline rather than a filled chip: a row already carries a
          subject, a snippet and a date, and a filled pill competes with all
          three (_thread_labels.html.twig:30-38). The pill's tone follows the
          label's colour there; the fixture data carries none, so every pill
          here is the neutral one.
        */}
        {labels.length > 0 ? (
          <div className="row-labels">
            {labels.map((label) => (
              <span className="label-pill" key={label}>
                {label}
              </span>
            ))}
          </div>
        ) : null}
      </div>

      {/* Meta column: the paperclip and the date, both on the row's trailing
          edge (thread_row.html.twig:925-975). */}
      <div className="row-meta">
        {row.hasAttachment === true ? (
          <span className="row-clip">
            <Paperclip />
            <span className="sr-only">Has attachment</span>
          </span>
        ) : null}
        <span className="row-date">{formatRowDate(row.date, now, hour12)}</span>
      </div>

      {/* The unread dot is hidden above 36rem in the reference, where the bold
          sender and subject already say it twice (:1199-1217); a screen reader
          still needs to hear it. */}
      {unread ? <span className="sr-only">Unread</span> : null}
    </li>
  )
}
