import { useCallback, useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import {
  accountsApi,
  filtersApi,
  type FilterAction,
  type FilterCondition,
  type FilterRule,
  type FilterVocabulary,
  type MailAccount,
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
  /**
   * The account this filter belongs to, or 0 for every account of the person
   * (#218). A rule on one account is that account's: it reads that account's
   * folders and labels, and it never touches the other mailbox's mail.
   */
  accountId: number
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
  accountId: 0,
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
    accountId: rule.accountId ?? 0,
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
    accountId: draft.accountId,
    name: draft.name.trim(),
    conditions,
    actions,
    enabled: true,
    stopProcessing: false,
  }
}

export function Filters() {
  const [data, setData] = useState<FilterVocabulary>({ rules: [], mailboxes: [], labels: [] })
  const [draft, setDraft] = useState<Draft>(EMPTY)
  const [loaded, setLoaded] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [hint, setSavedHint] = useState('')
  // The account the screen is showing: a filter names one account's folders and
  // labels, so the screen reads one account at a time (#218).
  const [accounts, setAccounts] = useState<MailAccount[]>([])
  const [account, setAccount] = useState<number | null>(null)

  // One read for the account the screen shows, and one for the accounts the
  // "Applies to" select offers. The first account is the primary one, which is
  // what the screen showed before a person had a second.
  const load = useCallback(async (accountId: number | null) => {
    try {
      const stored = await filtersApi.read(accountId ?? undefined)
      // The body promises three lists. A list the server left out arrives as
      // null, and the first render maps over it, so the screen goes with it
      // (#104): an absent list is an empty one here.
      setData({
        rules: stored.rules ?? [],
        mailboxes: stored.mailboxes ?? [],
        labels: stored.labels ?? [],
      })
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setLoaded(true)
    }
  }, [])

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const list = await accountsApi.list()
        if (cancelled) return
        const known = list.accounts ?? []
        setAccounts(known)
        const first = known.find((entry) => entry.primary) ?? known[0]
        if (first) {
          setAccount(first.id)
          setDraft((current) => (current.accountId === 0 ? { ...current, accountId: first.id } : current))
          void load(first.id)
          return
        }
      } catch {
        // No list is no choice to offer: the rules are every account's, which is
        // what the server answers without a parameter.
      }
      if (!cancelled) void load(null)
    })()
    return () => {
      cancelled = true
    }
  }, [load])

  // showAccount switches the screen to another account's rules, folders and
  // labels, and starts a new rule on that account.
  function showAccount(accountId: number) {
    setAccount(accountId)
    setDraft({ ...EMPTY, accountId })
    setError('')
    setSavedHint('')
    void load(accountId)
  }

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
      const next = await filtersApi.read(account ?? undefined)
      setData(next)
      setDraft({ ...EMPTY, accountId: account ?? 0 })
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
      setData(await filtersApi.read(account ?? undefined))
      if (draft.id === id) setDraft({ ...EMPTY, accountId: account ?? 0 })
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
        {accounts.length > 1 ? (
          <label className="composer-field">
            <FieldLabel>Applies to</FieldLabel>
            {/* One account at a time, because the folders and labels below are
                that account's (#218). "Every account" is the reference's rule
                with no account, and it is the only one that reads two mailboxes.
                A saved rule keeps the account it was made on, so this changes
                which rules are listed, not what a rule matches. */}
            <select
              value={account ?? ''}
              onChange={(event) => showAccount(Number(event.target.value))}
              data-testid="filter-account"
            >
              {accounts.map((entry) => (
                <option key={entry.id} value={entry.id}>
                  {entry.label || entry.email}
                </option>
              ))}
            </select>
          </label>
        ) : null}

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
              onClick={() => setDraft({ ...EMPTY, accountId: account ?? 0 })}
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
