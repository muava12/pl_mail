import { useCallback, useEffect, useMemo, useRef, useState } from 'react'

import { Icons } from './icons'
import {
  alertChoices,
  deleteStep,
  payloadFromDraft,
  validateDraft,
  REPEATS,
  type DeleteState,
  type EditorDraft,
  type RepeatChoice,
} from './calendarEditor'
import { FieldLabel } from './FieldLabel'

// The event editor: one dialog over the month, for a new event or an existing one.
//
// It is the write half of the month view (#119), and it keeps the reference's
// shape rather than inventing one: a title, when it starts and ends, all day, the
// calendar it belongs to, a location, a description, a repeat rule, the six alarms
// and a colour that is the calendar's. What it posts is the JSCalendar object
// `CalendarEvent/set` accepts — the decision of what that is lives in
// calendarEditor.ts, and the refusals it comes back with are shown against the
// field they name, because a sentence with no field beside it is a sentence a
// phone reader cannot act on.
//
// The dialog is a real <dialog> in spirit but not in markup: this app draws its own
// overlays (see the composer), and a native dialog's backdrop and focus behaviour
// differ between Safari and Chromium at exactly the sizes a phone has.

/** The zones the picker offers. A list, not a text field: a typo here is an event
 * the server refuses, and one it cannot guess at. */
const ZONES = [
  'UTC',
  'Europe/Berlin',
  'Europe/London',
  'Europe/Lisbon',
  'America/New_York',
  'America/Chicago',
  'America/Los_Angeles',
  'America/Sao_Paulo',
  'Asia/Kolkata',
  'Asia/Jakarta',
  'Asia/Makassar',
  'Asia/Tokyo',
  'Australia/Sydney',
]

const REPEAT_LABELS: Record<RepeatChoice, string> = {
  none: 'Does not repeat',
  daily: 'Every day',
  weekly: 'Every week',
  monthly: 'Every month',
  yearly: 'Every year',
  keep: 'Keep the rule as it is',
}

type Props = {
  /** The event as it was opened, or a fresh one for a click on an empty day. */
  draft: EditorDraft
  /** The calendar a new event is filed on. */
  calendarId: string
  onClose: () => void
  /** A save or a delete landed; the month is stale. */
  onChanged: () => void
}

/** One failure, and the field it belongs beside. */
type Problem = { field: string; message: string }

export function CalendarEditor({ draft: opened, calendarId, onClose, onChanged }: Props) {
  const [draft, setDraft] = useState<EditorDraft>(opened)
  const [problems, setProblems] = useState<Problem[]>([])
  const [busy, setBusy] = useState(false)
  const [deleting, setDeleting] = useState<DeleteState>('idle')
  const titleField = useRef<HTMLInputElement>(null)

  useEffect(() => {
    setDraft(opened)
    setProblems([])
    setDeleting('idle')
    titleField.current?.focus()
  }, [opened])

  useEffect(() => {
    const onKey = (event: KeyboardEvent) => {
      if (event.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  }, [onClose])

  const update = useCallback(<K extends keyof EditorDraft>(key: K, value: EditorDraft[K]) => {
    setDraft((current) => ({ ...current, [key]: value }))
  }, [])

  const choices = useMemo(() => alertChoices(opened.id ? { alerts: opened.alertObjects } : null), [opened])

  const problemFor = (field: string) => problems.find((problem) => problem.field === field)?.message

  const save = useCallback(async () => {
    const found = validateDraft(draft)
    setProblems(found)
    if (found.length > 0) return

    setBusy(true)
    const payload = payloadFromDraft(draft, calendarId)
    const editing = draft.id !== null
    try {
      const response = await fetch(
        editing ? `/api/calendar/events/${draft.id}` : '/api/calendar/events',
        {
          method: editing ? 'PUT' : 'POST',
          headers: { 'Content-Type': 'application/json' },
          body: JSON.stringify(payload),
        },
      )
      if (!response.ok) {
        setProblems(problemsOf(await response.json().catch(() => null), 'The event could not be saved.'))
        setBusy(false)
        return
      }
      onChanged()
      onClose()
    } catch {
      setProblems([{ field: '', message: 'The event could not be saved.' }])
      setBusy(false)
    }
  }, [calendarId, draft, onChanged, onClose])

  const remove = useCallback(async () => {
    if (draft.id === null) return
    // The first press asks; only a press that lands while the question is open
    // deletes. Reading it the other way round deleted on the first click, which is
    // the one thing a confirmation exists to prevent.
    if (deleting === 'idle') {
      setDeleting(deleteStep(deleting, 'ask'))
      return
    }
    setBusy(true)
    try {
      const response = await fetch(`/api/calendar/events/${draft.id}`, { method: 'DELETE' })
      if (!response.ok) {
        setProblems(problemsOf(await response.json().catch(() => null), 'The event could not be deleted.'))
        setBusy(false)
        setDeleting('idle')
        return
      }
      onChanged()
      onClose()
    } catch {
      setProblems([{ field: '', message: 'The event could not be deleted.' }])
      setBusy(false)
      setDeleting('idle')
    }
  }, [deleting, draft.id, onChanged, onClose])

  return (
    <div className="cal-dialog-backdrop" onMouseDown={(event) => event.target === event.currentTarget && onClose()}>
      <div className="cal-dialog" role="dialog" aria-modal="true" aria-label={draft.id ? 'Edit event' : 'New event'}>
        <form
          className="cal-form"
          onSubmit={(event) => {
            event.preventDefault()
            void save()
          }}
        >
          <header className="cal-form-head">
            <h2 className="cal-form-title">{draft.id ? 'Edit event' : 'New event'}</h2>
            <button type="button" className="icon-btn small" aria-label="Close" onClick={onClose}>
              <Icons.Xmark size={14} />
            </button>
          </header>

          {problems.length > 0 ? (
            <p className="cal-form-summary" role="alert">
              {problems.map((problem) => problem.message).join(' ')}
            </p>
          ) : null}

          <label className="cal-field">
            <FieldLabel>Title</FieldLabel>
            <input
              ref={titleField}
              type="text"
              aria-label="Title"
              value={draft.title}
              required
              aria-invalid={problemFor('title') !== undefined}
              onChange={(event) => update('title', event.target.value)}
            />
            {problemFor('title') ? <em className="cal-field-error">{problemFor('title')}</em> : null}
          </label>

          <div className="cal-field-row">
            <label className="cal-field">
              <FieldLabel>Starts</FieldLabel>
              <input
                type="datetime-local"
                aria-label="Starts"
                value={draft.start}
                onChange={(event) => update('start', event.target.value)}
              />
            </label>
            <label className="cal-field">
              <FieldLabel>Ends</FieldLabel>
              <input
                type="datetime-local"
                aria-label="Ends"
                value={draft.end}
                aria-invalid={problemFor('end') !== undefined}
                onChange={(event) => update('end', event.target.value)}
              />
              {problemFor('end') ? <em className="cal-field-error">{problemFor('end')}</em> : null}
            </label>
          </div>

          <div className="cal-field-row">
            <label className="cal-check">
              <input
                type="checkbox"
                checked={draft.allDay}
                onChange={(event) => {
                  const allDay = event.target.checked
                  setDraft((current) => ({
                    ...current,
                    allDay,
                    // All day means midnight to midnight, which is what the reference's
                    // save snaps it to: the checkbox sits beside two time fields that
                    // keep whatever hours they held when it was ticked.
                    start: allDay ? `${current.start.slice(0, 10)}T00:00` : current.start,
                    end: allDay ? nextDay(current.start) : current.end,
                  }))
                }}
              />
              <span>All day</span>
            </label>

            <label className="cal-field">
              <FieldLabel>Time zone</FieldLabel>
              <select
                aria-label="Time zone"
                value={draft.allDay ? '' : draft.timeZone}
                disabled={draft.allDay}
                aria-invalid={problemFor('timeZone') !== undefined}
                onChange={(event) => update('timeZone', event.target.value)}
              >
                <option value="">{draft.allDay ? 'Floating (all day)' : 'Choose a zone'}</option>
                {ZONES.map((zone) => (
                  <option key={zone} value={zone}>
                    {zone}
                  </option>
                ))}
              </select>
              {problemFor('timeZone') ? <em className="cal-field-error">{problemFor('timeZone')}</em> : null}
            </label>
          </div>

          <label className="cal-field">
            <FieldLabel optional>Location</FieldLabel>
            <input
              type="text"
              aria-label="Location"
              value={draft.location}
              onChange={(event) => update('location', event.target.value)}
            />
          </label>

          <label className="cal-field">
            <FieldLabel optional>Description</FieldLabel>
            <textarea
              rows={3}
              aria-label="Description"
              value={draft.description}
              onChange={(event) => update('description', event.target.value)}
            />
          </label>

          <label className="cal-field">
            <FieldLabel>Repeat</FieldLabel>
            <select
              aria-label="Repeat"
              value={draft.repeat}
              onChange={(event) => update('repeat', event.target.value as RepeatChoice)}
            >
              {(draft.repeat === 'keep' ? (['keep', ...REPEATS] as RepeatChoice[]) : REPEATS).map((choice) => (
                <option key={choice} value={choice}>
                  {REPEAT_LABELS[choice]}
                </option>
              ))}
            </select>
          </label>

          <fieldset className="cal-fieldset">
            <legend>Alarms</legend>
            <div className="cal-checks">
              {choices.map((choice) => (
                <label key={choice.key} className="cal-check">
                  <input
                    type="checkbox"
                    checked={draft.alerts.includes(choice.key)}
                    onChange={(event) =>
                      update(
                        'alerts',
                        event.target.checked
                          ? [...draft.alerts, choice.key]
                          : draft.alerts.filter((key) => key !== choice.key),
                      )
                    }
                  />
                  <span>{choice.label}</span>
                </label>
              ))}
            </div>
          </fieldset>

          <footer className="cal-form-actions">
            {draft.id ? (
              <button
                type="button"
                className="link-btn cal-delete"
                disabled={busy}
                onClick={() => void remove()}
              >
                {deleting === 'confirming' ? 'Delete this event?' : 'Delete'}
              </button>
            ) : null}
            {deleting === 'confirming' ? (
              <button type="button" className="link-btn" onClick={() => setDeleting(deleteStep(deleting, 'cancel'))}>
                Keep it
              </button>
            ) : null}
            <div className="spacer" />
            <button type="button" className="btn-quiet" onClick={onClose} disabled={busy}>
              Cancel
            </button>
            <button type="submit" className="btn-primary" disabled={busy}>
              {busy ? 'Saving…' : 'Save'}
            </button>
          </footer>
        </form>
      </div>
    </div>
  )
}

/** The problems a refusal carries, against the fields they name. */
function problemsOf(body: unknown, fallback: string): Problem[] {
  if (body === null || typeof body !== 'object') return [{ field: '', message: fallback }]
  const payload = body as { error?: unknown; properties?: unknown }
  const message = typeof payload.error === 'string' && payload.error !== '' ? payload.error : fallback
  const names = Array.isArray(payload.properties) ? payload.properties.filter((name) => typeof name === 'string') : []
  if (names.length === 0) return [{ field: '', message }]
  return names.map((name) => ({ field: fieldFor(String(name)), message }))
}

/** The form field a JSCalendar property is drawn as. */
function fieldFor(property: string): string {
  switch (property) {
    case 'title':
      return 'title'
    case 'start':
    case 'duration':
      return 'start'
    case 'timeZone':
      return 'timeZone'
    default:
      return ''
  }
}

/** The day after the one a mid-morning start falls on, as a midnight value. */
function nextDay(start: string): string {
  const at = new Date(`${start.slice(0, 10)}T12:00:00`)
  at.setDate(at.getDate() + 1)
  return `${at.getFullYear()}-${String(at.getMonth() + 1).padStart(2, '0')}-${String(at.getDate()).padStart(2, '0')}T00:00`
}
