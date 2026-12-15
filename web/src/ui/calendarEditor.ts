// The event editor's model: the draft a form holds, the JSCalendar object it posts,
// and the two-step delete.
//
// Out of the component for the reason calendarLayout.ts is: what an event IS on the
// wire is a decision with a right answer, and it is worth a test that does not need
// a browser (calendarEditor.test.mjs). The component draws; this decides.
//
// The object it posts names only properties the server stores, because the server
// refuses the rest by name (internal/jmap/calendar/eventinput.go, and
// JmapEventWriter::WRITABLE in the reference): posting `privacy` or `participants`
// would be a form that could never save.

import type { MonthOccurrence } from './calendarLayout'

/** What the form holds while it is open. */
export type EditorDraft = {
  /** The event being edited, or null for a new one. */
  id: string | null
  /** The calendar the event is filed on. */
  calendarId: string
  title: string
  /** "YYYY-MM-DDTHH:MM", the wall clock of the event's own zone. */
  start: string
  end: string
  allDay: boolean
  timeZone: string
  location: string
  description: string
  repeat: RepeatChoice
  /** The alarm keys that are ticked. */
  alerts: string[]
  /** The alarms the event arrived with, so an untickable one is not lost. */
  alertObjects: Record<string, unknown>
  /** The status the event already carries, so a tentative stays tentative. */
  status: string
}

export type RepeatChoice = 'none' | 'daily' | 'weekly' | 'monthly' | 'yearly' | 'keep'

/** The five rules the dropdown can say, and "leave it as it is" beside them. */
export const REPEATS: RepeatChoice[] = ['none', 'daily', 'weekly', 'monthly', 'yearly']

/**
 * The six alarms the editor offers as one click, in the order it offers them
 * (AlertReader::COMMON_OFFSETS, the same six the reference's editor renders).
 */
export const ALERT_OFFSETS = ['PT0S', '-PT5M', '-PT10M', '-PT30M', '-PT1H', '-P1D']

/** One occurrence as a JSCalendar object, as far as this editor reads it. */
type JSCalendarEvent = Record<string, unknown>

/** A draft for a new event on one day at 09:00, one hour long. */
export function newDraft(day: string, zone: string, calendarId = ''): EditorDraft {
  return newDraftAt(`${day}T09:00`, `${day}T10:00`, zone, calendarId)
}

/**
 * A draft for a new event that starts and ends where a gesture said it does.
 *
 * The click on an empty slot and the month's own day click land here, so the two
 * ways into the editor cannot disagree about the rest of the draft.
 */
export function newDraftAt(
  start: string,
  end: string,
  zone: string,
  calendarId = '',
): EditorDraft {
  return {
    id: null,
    calendarId,
    title: '',
    start,
    end,
    allDay: false,
    timeZone: zone,
    location: '',
    description: '',
    repeat: 'none',
    alerts: [],
    alertObjects: {},
    status: 'confirmed',
  }
}

/** A draft for an event the server published. */
export function draftFromEvent(event: JSCalendarEvent): EditorDraft {
  const allDay = event.showWithoutTime === true
  const start = String(event.start ?? '')
  const startAt = allDay ? `${start}T00:00` : trimSeconds(start)
  const endAt = addDuration(startAt, String(event.duration ?? 'PT1H'), allDay)

  const alerts = alertObjects(event.alerts)
  return {
    id: event.id == null ? null : String(event.id),
    calendarId: firstCalendar(event.calendarIds),
    title: String(event.title ?? ''),
    start: startAt,
    end: endAt,
    allDay,
    timeZone: String(event.timeZone ?? ''),
    location: firstLocation(event.locations),
    description: String(event.description ?? ''),
    repeat: repeatOf(event.recurrenceRules),
    alerts: Object.keys(alerts),
    alertObjects: alerts,
    status: String(event.status ?? 'confirmed'),
  }
}

/** The occurrence a click on an existing chip opens. */
export function draftFromOccurrence(occurrence: MonthOccurrence, zone: string): EditorDraft {
  const start = occurrence.allDay
    ? `${occurrence.startDate}T00:00`
    : localDateTime(occurrence.start, zone)
  const end = occurrence.allDay
    ? `${occurrence.endDate}T00:00`
    : localDateTime(occurrence.end, zone)
  return {
    ...newDraftAt(start, end, occurrence.timeZone || zone, occurrence.calendarId),
    title: occurrence.title,
    allDay: occurrence.allDay,
  }
}

/**
 * The JSCalendar object a draft posts.
 *
 * `recurrenceRules` is left out entirely when the event's rule is one the five
 * choices cannot say: absent means "leave it alone", and `[]` would mean "stop
 * repeating", which is a different decision about a rule the user never saw.
 */
export function payloadFromDraft(draft: EditorDraft, calendarId: string): Record<string, unknown> {
  const target = draft.calendarId !== '' ? draft.calendarId : calendarId
  const payload: Record<string, unknown> = {
    calendarIds: { [target]: true },
    title: draft.title.trim(),
    description: draft.description,
    locations: draft.location
      ? { '1': { '@type': 'Location', name: draft.location } }
      : {},
    start: draft.allDay ? draft.start.slice(0, 10) : `${draft.start}:00`,
    duration: isoDuration(minutesBetween(draft.start, draft.end), draft.allDay),
    timeZone: draft.allDay ? null : draft.timeZone,
    showWithoutTime: draft.allDay,
    alerts: chosenAlerts(draft),
  }
  if (draft.status !== '' && draft.status !== 'confirmed') {
    payload.status = draft.status
  }
  if (draft.repeat !== 'keep') {
    payload.recurrenceRules =
      draft.repeat === 'none' ? [] : [{ '@type': 'RecurrenceRule', frequency: draft.repeat }]
  }
  return payload
}

/** What the form refuses before it posts, in the order the fields are drawn. */
export function validateDraft(draft: EditorDraft): { field: string; message: string }[] {
  const problems: { field: string; message: string }[] = []
  if (draft.title.trim() === '') {
    problems.push({ field: 'title', message: 'The event needs a title.' })
  }
  const length = minutesBetween(draft.start, draft.end)
  if (draft.allDay) {
    if (length < 24 * 60) {
      problems.push({ field: 'end', message: 'An all-day event needs at least one day.' })
    }
  } else if (length < 0) {
    problems.push({ field: 'end', message: 'The end must not come before the start.' })
  }
  if (!draft.allDay && draft.timeZone.trim() === '') {
    problems.push({ field: 'timeZone', message: 'Choose a time zone for the event.' })
  }
  return problems
}

/**
 * The alarm choices the form draws: the six offsets, then what the event carries.
 *
 * A key is "action/offset" rather than the offset alone, which is the reference's
 * own shape (AlertReader::keyFor). The key is what a delivery record names, so an
 * alarm the user ticks here is the same alarm the next delivery matches — and
 * keeping the shape is what lets an alarm that arrived from Google be unticked
 * beside the six.
 */
export function alertChoices(
  event: JSCalendarEvent | null,
): { key: string; label: string; checked: boolean }[] {
  const objects = alertObjects(event?.alerts)
  const choices = ALERT_OFFSETS.map((offset) => ({
    key: `display/${offset}`,
    label: offsetLabel(offset),
    checked: `display/${offset}` in objects,
  }))
  for (const key of Object.keys(objects)) {
    if (ALERT_OFFSETS.some((offset) => `display/${offset}` === key)) continue
    choices.push({ key, label: key, checked: true })
  }
  return choices
}

/** One refusal, and the field it belongs beside. */
export type Problem = { field: string; message: string }

/**
 * The form after a save the server refused: the problems it named, and the draft
 * the person typed, unchanged.
 *
 * It returns the draft it was given on purpose. A failed save that emptied the
 * form, or came back holding the stored values instead of the typed ones, is the
 * failure #112 exists to prevent: the person loses what they wrote at the moment
 * the server had something to say about it.
 */
export function applyFailure(
  draft: EditorDraft,
  body: unknown,
  fallback: string,
): { draft: EditorDraft; problems: Problem[] } {
  return { draft, problems: problemsOf(body, fallback) }
}

/** The problems a refusal carries, against the fields they name. */
export function problemsOf(body: unknown, fallback: string): Problem[] {
  if (body === null || typeof body !== 'object') return [{ field: '', message: fallback }]
  const payload = body as { error?: unknown; properties?: unknown }
  const message = typeof payload.error === 'string' && payload.error !== '' ? payload.error : fallback
  const names = Array.isArray(payload.properties)
    ? payload.properties.filter((name): name is string => typeof name === 'string')
    : []
  if (names.length === 0) return [{ field: '', message }]
  return names.map((name) => ({ field: fieldFor(name), message }))
}

/** The form field a JSCalendar property is drawn as. */
function fieldFor(property: string): string {
  switch (property) {
    case 'title':
      return 'title'
    case 'start':
    case 'duration':
      return 'start'
    case 'end':
      return 'end'
    case 'timeZone':
      return 'timeZone'
    case 'calendarIds':
      return 'calendar'
    default:
      return ''
  }
}

/** The two-step delete: a press asks, and only a second press deletes. */
export type DeleteState = 'idle' | 'confirming'

export function deleteStep(state: DeleteState, action: 'ask' | 'cancel'): DeleteState {
  if (action === 'cancel') return 'idle'
  return state === 'idle' ? 'confirming' : color('confirming')
}

/** Kept so the reducer reads as a transition table rather than as a ternary. */
function color(state: DeleteState): DeleteState {
  return state
}

/** The alarm map a draft posts: what it ticked, from the objects it arrived with. */
function chosenAlerts(draft: EditorDraft): Record<string, unknown> {
  const alerts: Record<string, unknown> = {}
  for (const key of draft.alerts) {
    const offset = key.startsWith('display/') ? key.slice('display/'.length) : null
    alerts[key] =
      draft.alertObjects[key] ?? offsetAlert(offset !== null && offset !== '' ? offset : '-PT10M')
  }
  return alerts
}

/** One alarm as RFC 8984 files it: an offset trigger and an action. */
function offsetAlert(offset: string): Record<string, unknown> {
  return {
    '@type': 'Alert',
    action: 'display',
    trigger: { '@type': 'OffsetTrigger', offset },
  }
}

function alertObjects(raw: unknown): Record<string, unknown> {
  if (raw == null || typeof raw !== 'object') return {}
  return raw as Record<string, unknown>
}

/** "10 minutes before", "at the time", "1 day before" — the labels the six carry. */
function offsetLabel(offset: string): string {
  const minutes = isoOffsetMinutes(offset)
  if (minutes === 0) return 'At the time'
  const before = minutes < 0
  const total = Math.abs(minutes)
  const units =
    total % (24 * 60) === 0
      ? `${total / (24 * 60)} day`
      : total % 60 === 0
        ? `${total / 60} hour`
        : `${total} minute`
  const plural = total / (total % (24 * 60) === 0 ? 24 * 60 : total % 60 === 0 ? 60 : 1) > 1 ? 's' : ''
  return `${units}${plural} ${before ? 'before' : 'after'}`
}

/** The minutes an ISO offset names, negative before the event. */
function isoOffsetMinutes(offset: string): number {
  const negative = offset.startsWith('-')
  const minutes = isoDurationMinutes(negative ? offset.slice(1) : offset)
  return negative ? -minutes : minutes
}

/** The minutes an RFC 8984 duration names; days count 24 hours each. */
function isoDurationMinutes(value: string): number {
  const match = /^P(?:(\d+)W)?(?:(\d+)D)?(?:T(?:(\d+)H)?(?:(\d+)M)?(?:(\d+)S)?)?$/.exec(value)
  if (!match) return 0
  const [, weeks, days, hours, minutes, seconds] = match
  const count = (part: string | undefined) => Number(part ?? 0)
  return (
    count(weeks) * 7 * 24 * 60 + count(days) * 24 * 60 + count(hours) * 60 + count(minutes) + count(seconds) / 60
  )
}

/** The minutes between two "YYYY-MM-DDTHH:MM" values, as wall clock. */
function minutesBetween(start: string, end: string): number {
  const from = new Date(`${start}:00`).getTime()
  const to = new Date(`${end}:00`).getTime()
  if (Number.isNaN(from) || Number.isNaN(to)) return 0
  return Math.round((to - from) / 60000)
}

/** An RFC 8984 duration for a length in minutes. */
function isoDuration(minutes: number, allDay: boolean): string {
  if (minutes < 0) minutes = 0
  const days = Math.floor(minutes / (24 * 60))
  const hours = Math.floor((minutes % (24 * 60)) / 60)
  const rest = minutes % 60
  if (allDay) return `P${Math.max(days, 1)}D`
  let out = 'P'
  if (days > 0) out += `${days}D`
  if (hours === 0 && rest === 0) return days > 0 ? out : 'PT0S'
  out += 'T'
  if (hours > 0) out += `${hours}H`
  if (rest > 0) out += `${rest}M`
  return out
}

/** The end of a draft, from its start and the duration the event carries. */
function addDuration(start: string, duration: string, allDay: boolean): string {
  const minutes = isoDurationMinutes(duration)
  const at = new Date(`${start}:00`)
  if (Number.isNaN(at.getTime())) return start
  at.setMinutes(at.getMinutes() + (allDay ? Math.max(minutes, 24 * 60) : minutes))
  return `${at.getFullYear()}-${pad(at.getMonth() + 1)}-${pad(at.getDate())}T${pad(at.getHours())}:${pad(
    at.getMinutes(),
  )}`
}

/** A stored LocalDateTime without its seconds, which is what a form field holds. */
function trimSeconds(value: string): string {
  return value.length >= 16 ? value.slice(0, 16) : value
}

/** An instant as the wall clock of one zone. */
function localDateTime(iso: string, zone: string): string {
  const at = new Date(iso)
  if (Number.isNaN(at.getTime())) return iso
  try {
    const parts = new Intl.DateTimeFormat('en-CA', {
      timeZone: zone,
      year: 'numeric',
      month: '2-digit',
      day: '2-digit',
      hour: '2-digit',
      minute: '2-digit',
      hour12: false,
    }).formatToParts(at)
    const value = (type: string) => parts.find((part) => part.type === type)?.value ?? '00'
    return `${value('year')}-${value('month')}-${value('day')}T${value('hour') === '24' ? '00' : value('hour')}:${value('minute')}`
  } catch {
    return trimSeconds(at.toISOString().slice(0, 16))
  }
}

function pad(value: number): string {
  return String(value).padStart(2, '0')
}

/** The first calendar a stored event is filed on, as a string id. */
function firstCalendar(raw: unknown): string {
  if (raw == null || typeof raw !== 'object') return ''
  const ids = Object.keys(raw as Record<string, unknown>)
  return ids[0] ?? ''
}

/** The name of the one location a stored event carries. */
function firstLocation(raw: unknown): string {
  if (raw == null || typeof raw !== 'object') return ''
  const entries = Object.values(raw as Record<string, unknown>)
  if (entries.length === 0) return ''
  const first = entries[0]
  if (first == null || typeof first !== 'object') return ''
  return String((first as Record<string, unknown>).name ?? '')
}

/**
 * The dropdown's answer for the rule an event carries: one of the five when the
 * rule says exactly that, and "keep" when it says more, so editing the title does
 * not quietly turn "every other week, ten times" into "every week".
 */
function repeatOf(raw: unknown): RepeatChoice {
  if (!Array.isArray(raw) || raw.length === 0) return 'none'
  const rule = raw[0]
  if (rule == null || typeof rule !== 'object') return 'keep'
  const keys = Object.keys(rule as Record<string, unknown>).filter((key) => key !== '@type')
  const frequency = String((rule as Record<string, unknown>).frequency ?? '')
  if (keys.length !== 1) return 'keep'
  return (REPEATS as string[]).includes(frequency) ? (frequency as RepeatChoice) : 'keep'
}
