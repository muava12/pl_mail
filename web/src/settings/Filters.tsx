import { useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import {
  filtersApi,
  type FilterAction,
  type FilterCondition,
  type FilterRule,
  type FilterVocabulary,
} from './api'
import { FieldLabel } from '../ui/FieldLabel'

/**
 * Settings → Filters. A rule matches arriving mail on its sender, its subject or
 * the fact that it carries an attachment, and files it, marks it read, labels it
 * or discards it into the account's trash.
 *
 * The rule is stored in the frozen schema's mail_rule row and evaluated by the
 * same code that runs during the import, so a filter saves here and files the next
 * message that arrives. Mail that is already in the mailbox is not touched: the
 * reference has a second, SQL pass for that, and this port has no caller for it
 * yet.
 *
 * Saved by a button, not per keystroke: a half-typed subject is not a choice, and
 * a rule that matches mid-typing would file mail under a word its author was still
 * writing.
 */
type Draft = {
  id?: number
  name: string
  from: string
  subject: string
  attachment: '' | 'yes' | 'no'
  moveTo: number
  markRead: boolean
  trash: boolean
  labelId: number
}

const EMPTY: Draft = {
  name: '',
  from: '',
  subject: '',
  attachment: '',
  moveTo: 0,
  markRead: false,
  trash: false,
  labelId: 0,
}

function draftOf(rule: FilterRule): Draft {
  const actions = rule.actions ?? []
  const move = actions.find((action) => action.type === 'moveToFolder')
  const label = actions.find((action) => action.type === 'applyLabel')
  return {
    id: rule.id,
    name: rule.name,
    from: rule.conditions?.from ?? '',
    subject: rule.conditions?.subject ?? '',
    attachment:
      rule.conditions?.hasAttachment === undefined
        ? ''
        : rule.conditions.hasAttachment
          ? 'yes'
          : 'no',
    moveTo: move?.mailboxId ?? 0,
    markRead: actions.some((action) => action.type === 'markRead'),
    trash: actions.some((action) => action.type === 'trash'),
    labelId: label?.labelId ?? 0,
  }
}

function ruleOf(draft: Draft): {
  name: string
  conditions: FilterCondition
  actions: FilterAction[]
  enabled: boolean
  stopProcessing: boolean
  accountId: number
  id?: number
} {
  const conditions: FilterCondition = {}
  if (draft.from.trim()) conditions.from = draft.from.trim()
  if (draft.subject.trim()) conditions.subject = draft.subject.trim()
  if (draft.attachment) conditions.hasAttachment = draft.attachment === 'yes'

  const actions: FilterAction[] = []
  if (draft.moveTo) actions.push({ type: 'moveToFolder', mailboxId: draft.moveTo })
  if (draft.markRead) actions.push({ type: 'markRead' })
  if (draft.trash) actions.push({ type: 'trash' })
  if (draft.labelId) actions.push({ type: 'applyLabel', labelId: draft.labelId })

  return {
    id: draft.id,
    name: draft.name.trim(),
    conditions,
    actions,
    enabled: true,
    stopProcessing: false,
    // A rule that covers every account is the useful default: a person with one
    // mailbox never has to pick.
    accountId: 0,
  }
}

export function Filters() {
  const [data, setData] = useState<FilterVocabulary>({ rules: [], mailboxes: [], labels: [] })
  const [draft, setDraft] = useState<Draft>(EMPTY)
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [hint, setSavedHint] = useState('')

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const stored = await filtersApi.read()
        if (cancelled) return
        // The body promises three lists. A list the server left out arrives as
        // null, and the first render maps over it, so the screen goes with it
        // (#104): an absent list is an empty one here.
        setData({
          rules: stored.rules ?? [],
          mailboxes: stored.mailboxes ?? [],
          labels: stored.labels ?? [],
        })
      } catch (err) {
        if (!cancelled) setError(messageOf(err))
      } finally {
        if (!cancelled) setLoaded(true)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  async function save() {
    const rule = ruleOf(draft)
    if (!rule.name) {
      setError('Give the filter a name, so you can find it later.')
      return
    }
    if (Object.keys(rule.conditions).length === 0) {
      setError('A filter needs at least one condition.')
      return
    }
    if (rule.actions.length === 0) {
      setError('A filter needs at least one action.')
      return
    }
    setBusy(true)
    setError('')
    try {
      const saved = await filtersApi.save(rule)
      const next = await filtersApi.read()
      setData(next)
      setDraft(EMPTY)
      setSavedHint(saved.name)
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  async function remove(id: number) {
    setBusy(true)
    setError('')
    try {
      await filtersApi.remove(id)
      setData(await filtersApi.read())
      if (draft.id === id) setDraft(EMPTY)
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setBusy(false)
    }
  }

  return (
    <section className="pane settings-pane" aria-labelledby="filters-head">
      <div className="pane-head">
        <div className="settings-card-heading">
          <h2 className="pane-title" id="filters-head">
            Filters
          </h2>
          <p className="settings-card-note">Sort mail automatically as it arrives.</p>
        </div>
      </div>
      <p className="pane-note">
        A filter runs on mail as it arrives: during the import of a mailbox and on every message
        afterwards. Mail already in the mailbox is left alone.
      </p>

      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}
      {hint && !error ? <p className="pane-note">Saved “{hint}”. It runs on the next message.</p> : null}

      <div className="settings-form">
        <label className="composer-field">
          <FieldLabel>Name</FieldLabel>
          <input
            value={draft.name}
            maxLength={255}
            onChange={(event) => setDraft({ ...draft, name: event.target.value })}
            data-testid="filter-name"
          />
        </label>

        <label className="composer-field">
          <FieldLabel optional>Sender contains</FieldLabel>
          <input
            value={draft.from}
            onChange={(event) => setDraft({ ...draft, from: event.target.value })}
            data-testid="filter-from"
          />
        </label>

        <label className="composer-field">
          <FieldLabel optional>Subject contains</FieldLabel>
          <input
            value={draft.subject}
            onChange={(event) => setDraft({ ...draft, subject: event.target.value })}
            data-testid="filter-subject"
          />
        </label>

        <label className="composer-field">
          <FieldLabel optional>Attachments</FieldLabel>
          <select
            value={draft.attachment}
            onChange={(event) =>
              setDraft({ ...draft, attachment: event.target.value as Draft['attachment'] })
            }
            data-testid="filter-attachment"
          >
            <option value="">Either way</option>
            <option value="yes">Has an attachment</option>
            <option value="no">Has none</option>
          </select>
        </label>

        <label className="composer-field">
          <FieldLabel optional>Move to</FieldLabel>
          <select
            value={draft.moveTo}
            onChange={(event) => setDraft({ ...draft, moveTo: Number(event.target.value) })}
            data-testid="filter-move"
          >
            <option value={0}>Leave it where it is</option>
            {data.mailboxes.map((box) => (
              <option key={box.id} value={box.id}>
                {box.path || box.name}
              </option>
            ))}
          </select>
        </label>

        <label className="composer-field">
          <FieldLabel optional>Add label</FieldLabel>
          <select
            value={draft.labelId}
            onChange={(event) => setDraft({ ...draft, labelId: Number(event.target.value) })}
            data-testid="filter-label"
          >
            <option value={0}>No label</option>
            {data.labels.map((label) => (
              <option key={label.id} value={label.id}>
                {label.name}
              </option>
            ))}
          </select>
        </label>

        <label className="appearance-choice">
          <input
            type="checkbox"
            checked={draft.markRead}
            onChange={(event) => setDraft({ ...draft, markRead: event.target.checked })}
            data-testid="filter-mark-read"
          />
          <span>Mark it read</span>
        </label>

        <label className="appearance-choice">
          <input
            type="checkbox"
            checked={draft.trash}
            onChange={(event) => setDraft({ ...draft, trash: event.target.checked })}
            data-testid="filter-trash"
          />
          <span>Discard it</span>
        </label>

        <div className="composer-actions">
          <button
            type="button"
            className="btn-primary"
            disabled={!loaded || busy}
            onClick={() => void save()}
            data-testid="filter-save"
          >
            {busy ? 'Saving…' : draft.id ? 'Save filter' : 'Add filter'}
          </button>
          {draft.id ? (
            <button
              type="button"
              className="btn-quiet"
              disabled={busy}
              onClick={() => setDraft(EMPTY)}
            >
              Cancel
            </button>
          ) : null}
        </div>
      </div>

      {data.rules.length > 0 ? (
        <ul className="filter-list" data-testid="filter-list">
          {data.rules.map((rule) => (
            <li key={rule.id} className="filter-row">
              <button
                type="button"
                className="btn-quiet"
                onClick={() => setDraft(draftOf(rule))}
                title="Edit this filter"
              >
                {rule.name}
              </button>
              <span className="pane-note">{describe(rule)}</span>
              <button
                type="button"
                className="btn-quiet"
                disabled={busy}
                onClick={() => void remove(rule.id)}
                data-testid={`filter-delete-${rule.id}`}
              >
                Delete
              </button>
            </li>
          ))}
        </ul>
      ) : loaded ? (
        <p className="pane-note">No filters yet. Everything that arrives stays where it lands.</p>
      ) : null}
    </section>
  )
}

/**
 * describe is the sentence a rule reads as. It is built here rather than stored,
 * so a renamed folder changes the sentence and not a second copy of it.
 */
function describe(rule: FilterRule): string {
  const parts: string[] = []
  if (rule.conditions?.from) parts.push(`from “${rule.conditions.from}”`)
  if (rule.conditions?.subject) parts.push(`subject “${rule.conditions.subject}”`)
  if (rule.conditions?.hasAttachment !== undefined) {
    parts.push(rule.conditions.hasAttachment ? 'with an attachment' : 'without an attachment')
  }
  const actions: string[] = []
  for (const action of rule.actions ?? []) {
    if (action.type === 'moveToFolder') actions.push('file it')
    if (action.type === 'markRead') actions.push('mark it read')
    if (action.type === 'trash') actions.push('discard it')
    if (action.type === 'applyLabel') actions.push('label it')
  }
  const when = parts.length > 0 ? `when ${parts.join(' and ')}` : 'always'
  const then = actions.length > 0 ? actions.join(', ') : 'do nothing'
  return `${when}: ${then}.`
}
