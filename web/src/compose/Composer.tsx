// The compose dock. It opens from the Compose button and from a draft row, and
// it writes through the server's draft routes: save is Email/set, send is
// EmailSubmission/set, and undo is the submission's own cancel.
//
// The undo window is the server's number, read from the send answer, and the
// countdown below only displays it. A browser that never taps Undo still sends,
// because the server holds the deadline, not this component.

import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useState,
  type ReactNode,
} from 'react'
import { ApiError } from '../auth/api'
import { AddressField } from './autocomplete'
import { drafts, formatRecipients, parseRecipients, type Draft } from './api'

type Editor = {
  /** The row this editor writes to, or null for a draft that does not exist yet. */
  id: string | null
  to: string
  subject: string
  body: string
}

type Status =
  | { kind: 'editing' }
  | { kind: 'saving' }
  | { kind: 'saved' }
  /** The submission is recorded and cancelling it is still possible. */
  | { kind: 'pending'; submissionId: string; secondsLeft: number }
  | { kind: 'cancelled' }
  | { kind: 'sent' }

type ComposeValue = {
  openBlank: () => void
  openDraft: (draft: Draft) => void
  close: () => void
  /** Bumped after every write, so a list can refetch what the server holds. */
  version: number
}

const ComposeContext = createContext<ComposeValue | null>(null)

export function useCompose(): ComposeValue {
  const value = useContext(ComposeContext)
  if (!value) throw new Error('useCompose outside ComposeProvider')
  return value
}

export function ComposeProvider({ children }: { children: ReactNode }) {
  const [editor, setEditor] = useState<Editor | null>(null)
  const [status, setStatus] = useState<Status>({ kind: 'editing' })
  const [error, setError] = useState('')
  const [version, setVersion] = useState(0)

  const openBlank = useCallback(() => {
    setEditor({ id: null, to: '', subject: '', body: '' })
    setStatus({ kind: 'editing' })
    setError('')
  }, [])

  const openDraft = useCallback((draft: Draft) => {
    setEditor({
      id: draft.id,
      to: formatRecipients(draft.to),
      subject: draft.subject,
      body: draft.body,
    })
    setStatus({ kind: 'editing' })
    setError('')
  }, [])

  const close = useCallback(() => {
    setEditor(null)
    setStatus({ kind: 'editing' })
    setError('')
  }, [])

  const value = useMemo<ComposeValue>(
    () => ({ openBlank, openDraft, close, version }),
    [openBlank, openDraft, close, version],
  )

  return (
    <ComposeContext.Provider value={value}>
      {children}
      {editor ? (
        <Composer
          editor={editor}
          setEditor={setEditor}
          status={status}
          setStatus={setStatus}
          error={error}
          setError={setError}
          onWritten={() => setVersion((count) => count + 1)}
          onClose={close}
        />
      ) : null}
    </ComposeContext.Provider>
  )
}

type Props = {
  editor: Editor
  setEditor: (editor: Editor) => void
  status: Status
  setStatus: (status: Status) => void
  error: string
  setError: (message: string) => void
  onWritten: () => void
  onClose: () => void
}

const messageOf = (err: unknown) =>
  err instanceof ApiError ? err.message : 'The server did not answer. Try again.'

function Composer({ editor, setEditor, status, setStatus, error, setError, onWritten, onClose }: Props) {
  const busy = status.kind === 'saving'
  const locked = status.kind === 'pending' || status.kind === 'sent'
  const field = (patch: Partial<Editor>) => setEditor({ ...editor, ...patch })

  async function save(): Promise<string | null> {
    setStatus({ kind: 'saving' })
    setError('')
    const fields = {
      to: parseRecipients(editor.to),
      subject: editor.subject,
      body: editor.body,
    }
    try {
      const answer =
        editor.id === null ? await drafts.create(fields) : await drafts.update(editor.id, fields)
      setEditor({ ...editor, id: answer.draft.id })
      setStatus({ kind: 'saved' })
      onWritten()
      return answer.draft.id
    } catch (err) {
      setError(messageOf(err))
      setStatus({ kind: 'editing' })
      return null
    }
  }

  async function send() {
    const id = editor.id ?? (await save())
    if (!id) return

    setStatus({ kind: 'saving' })
    setError('')
    try {
      const answer = await drafts.send(id)
      setStatus({ kind: 'pending', submissionId: answer.submissionId, secondsLeft: answer.undoSeconds })
      onWritten()
    } catch (err) {
      setError(messageOf(err))
      setStatus({ kind: 'editing' })
    }
  }

  async function undo() {
    if (editor.id === null) return
    setError('')
    try {
      await drafts.unsend(editor.id)
      setStatus({ kind: 'cancelled' })
      onWritten()
    } catch (err) {
      setError(messageOf(err))
    }
  }

  return (
    <section className="composer" aria-label="Compose" data-testid="composer">
      <header className="composer-head">
        <h2>{editor.id === null ? 'New message' : 'Draft'}</h2>
        <button type="button" className="icon-btn small" aria-label="Close compose" onClick={onClose}>
          <span aria-hidden="true">×</span>
        </button>
      </header>

      <label className="composer-field">
        <span>To</span>
        {/* The field suggests the addresses the CardDAV import wrote; the server
            ranks them, so this is one component and no ordering rule. */}
        <AddressField
          name="to"
          testId="compose-to"
          placeholder="name@example.com"
          value={editor.to}
          disabled={locked}
          onChange={(to) => field({ to })}
        />
      </label>

      <label className="composer-field">
        <span>Subject</span>
        <input
          type="text"
          name="subject"
          data-testid="compose-subject"
          value={editor.subject}
          disabled={locked}
          onChange={(event) => field({ subject: event.target.value })}
        />
      </label>

      <label className="composer-field composer-body">
        <span>Message</span>
        <textarea
          name="body"
          rows={8}
          data-testid="compose-body"
          value={editor.body}
          disabled={locked}
          onChange={(event) => field({ body: event.target.value })}
        />
      </label>

      {error ? (
        <p className="composer-error" role="alert">
          {error}
        </p>
      ) : null}

      {status.kind === 'pending' ? (
        <UndoWindow
          secondsLeft={status.secondsLeft}
          onUndo={() => void undo()}
          onExpired={() => setStatus({ kind: 'sent' })}
        />
      ) : null}

      {status.kind === 'cancelled' ? (
        <p className="composer-note" data-testid="undo-cancelled" role="status">
          Send cancelled. The message is still a draft.
        </p>
      ) : null}

      {status.kind === 'sent' ? (
        <p className="composer-note" data-testid="send-queued" role="status">
          Sent. It is in the queue for the account's mail server.
        </p>
      ) : null}

      {status.kind === 'saved' ? (
        <p className="composer-note" data-testid="draft-saved" role="status">
          Draft saved.
        </p>
      ) : null}

      <div className="composer-actions">
        <button
          type="button"
          className="btn-primary"
          data-testid="compose-save"
          disabled={busy || locked}
          onClick={() => void save()}
        >
          Save draft
        </button>
        <button
          type="button"
          className="btn-quiet"
          data-testid="compose-send"
          disabled={busy || locked}
          onClick={() => void send()}
        >
          Send
        </button>
      </div>
    </section>
  )
}

/**
 * The countdown that makes the window real. It ticks once a second down to zero
 * and then says the message left, which is what the server did: the row became
 * due and the queue may take it from there.
 */
function UndoWindow({
  secondsLeft,
  onUndo,
  onExpired,
}: {
  secondsLeft: number
  onUndo: () => void
  onExpired: () => void
}) {
  const [left, setLeft] = useState(secondsLeft)

  useEffect(() => {
    setLeft(secondsLeft)
  }, [secondsLeft])

  useEffect(() => {
    const timer = window.setInterval(() => {
      setLeft((value) => (value <= 1 ? 0 : value - 1))
    }, 1000)
    return () => window.clearInterval(timer)
  }, [])

  useEffect(() => {
    if (left === 0) onExpired()
  }, [left, onExpired])

  return (
    <div className="undo-window" data-testid="undo-window" role="status">
      <span>
        Sending in <strong data-testid="undo-seconds">{left}</strong>s
      </span>
      <button type="button" className="btn-quiet" data-testid="undo-send" onClick={onUndo}>
        Undo
      </button>
    </div>
  )
}
