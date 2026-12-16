// The compose dock. It opens from the Compose button, from a draft row, and from
// the three buttons on a message: Reply, Reply all and Forward. It writes through
// the server's draft routes: save is Email/set, send is EmailSubmission/set, and
// undo is the submission's own cancel.
//
// What a reply *is* is not decided here. The recipients, the subject and the quote
// come from POST /api/compose/reply (internal/compose on the server), so a phone
// client and this window cannot disagree about who an answer goes to. The signature
// arrives with the same answer and is drawn as its own block: it is appended once
// when the queue assembles the message, so it is never stored in the draft and an
// edit cannot produce a second copy.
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
  useRef,
  useState,
  type ChangeEvent,
  type ReactNode,
} from 'react'
import { ApiError } from '../auth/api'
import { accountsApi, type MailAccount } from '../settings/api'
import { AddressField } from './autocomplete'
import {
  attachmentsOf,
  blobs,
  compose,
  drafts,
  formatRecipients,
  formatSize,
  identity,
  type Attachment,
  type ComposeMode,
  type Draft,
} from './api'
import { savePayload } from './format'
import { Icons } from '../ui/icons'
import { FieldLabel } from '../ui/FieldLabel'

type Editor = {
  /** The row this editor writes to, or null for a draft that does not exist yet. */
  id: string | null
  /**
   * The mail account this message is written in, and so the address it leaves
   * from (#218). Chosen on a new message, and fixed once the window answers a
   * message or reopens a draft: a reply goes out of the mailbox it came into, and
   * a saved draft belongs to the account that holds it.
   */
  accountId: number
  /** Which of the three answers this is, or "new" for a message written from scratch. */
  mode: ComposeMode | 'new'
  /**
   * The message this one answers, as the seed named it, or an empty string for a
   * message written from scratch and for a forward. It travels into the create
   * once, and the server stores it as the draft's thread chain (#97).
   */
  messageId: string
  to: string
  cc: string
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
  openDraft: (draft: Draft, accountId?: number) => void
  /** Seeds the window from a message: Reply, Reply all or Forward. */
  openReply: (messageId: string, mode: ComposeMode, accountId?: number) => Promise<void>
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

const messageOf = (err: unknown) =>
  err instanceof ApiError ? err.message : 'The server did not answer. Try again.'

export function ComposeProvider({ children }: { children: ReactNode }) {
  const [editor, setEditor] = useState<Editor | null>(null)
  // One identity per mail account (#218): the composer offers them, and the one
  // it sends from is the account, because the queue reads the From address and
  // the SMTP credentials off the account the draft is filed in.
  const [accounts, setAccounts] = useState<MailAccount[]>([])
  const primary = accounts.find((account) => account.primary) ?? accounts[0]
  const [status, setStatus] = useState<Status>({ kind: 'editing' })
  const [signature, setSignature] = useState('')
  const [error, setError] = useState('')
  const [version, setVersion] = useState(0)

  // The accounts are read once per session, not per window: they change on the
  // settings screen, and a window opened after that reads the new list.
  useEffect(() => {
    let live = true
    void accountsApi
      .list()
      .then((list) => {
        if (live) setAccounts(list.accounts)
      })
      .catch(() => {
        // No list is one identity fewer offered, never a window that will not open.
        if (live) setAccounts([])
      })
    return () => {
      live = false
    }
  }, [])

  const openBlank = useCallback(() => {
    setEditor({
      id: null,
      accountId: primary?.id ?? 0,
      mode: 'new',
      messageId: '',
      to: '',
      cc: '',
      subject: '',
      body: '',
    })
    setStatus({ kind: 'editing' })
    setError('')
    // The sign-off is read once per window rather than stored in the bundle: it is
    // the signed-in person's, and the settings screen may have just changed it.
    void identity
      .read(primary?.id)
      .then((who) => setSignature(who.signature))
      .catch(() => setSignature(''))
  }, [primary?.id])

  const openDraft = useCallback((draft: Draft, accountId?: number) => {
    setEditor({
      id: draft.id,
      accountId: accountId ?? primary?.id ?? 0,
      mode: 'new',
      // The row already holds the chain the seed wrote, so reopening a saved
      // reply does not have to name its parent again.
      messageId: '',
      to: formatRecipients(draft.to ?? []),
      cc: formatRecipients(draft.cc ?? []),
      subject: draft.subject,
      body: draft.body,
    })
    setStatus({ kind: 'editing' })
    setError('')
    void identity
      .read(accountId ?? primary?.id)
      .then((who) => setSignature(who.signature))
      .catch(() => setSignature(''))
  }, [primary?.id])

  const openReply = useCallback(async (messageId: string, mode: ComposeMode, accountId?: number) => {
    setStatus({ kind: 'editing' })
    setError('')
    const account = accountId ?? primary?.id
    try {
      const seed = await compose.reply(messageId, mode, account)
      setEditor({
        id: null,
        accountId: account ?? 0,
        mode,
        // A forward starts its own conversation, so it names no message to
        // answer; a reply does, from the seed the server answered.
        messageId: mode === 'forward' ? '' : seed.messageId,
        to: formatRecipients(seed.to ?? []),
        cc: formatRecipients(seed.cc ?? []),
        subject: seed.subject,
        body: seed.body,
      })
      setSignature(seed.signature)
    } catch (err) {
      // Nothing opens, and the reason is said in the window that did not open:
      // silence would read as a reply that was written.
      setEditor(null)
      setError(messageOf(err))
    }
  }, [primary?.id])

  const close = useCallback(() => {
    setEditor(null)
    setStatus({ kind: 'editing' })
    setError('')
  }, [])

  const value = useMemo<ComposeValue>(
    () => ({ openBlank, openDraft, openReply, close, version }),
    [openBlank, openDraft, openReply, close, version],
  )

  return (
    <ComposeContext.Provider value={value}>
      {children}
      {editor ? (
        <Composer
          accounts={accounts}
          editor={editor}
          setEditor={setEditor}
          status={status}
          setStatus={setStatus}
          signature={signature}
          error={error}
          setError={setError}
          onWritten={() => setVersion((count) => count + 1)}
          onClose={close}
        />
      ) : null}
      {!editor && error ? (
        <p className="composer-error floating" role="alert" data-testid="compose-error">
          {error}
        </p>
      ) : null}
    </ComposeContext.Provider>
  )
}

type Props = {
  accounts: MailAccount[]
  editor: Editor
  setEditor: (editor: Editor) => void
  status: Status
  setStatus: (status: Status) => void
  signature: string
  error: string
  setError: (message: string) => void
  onWritten: () => void
  onClose: () => void
}

const TITLES: Record<Editor['mode'], string> = {
  new: 'New message',
  reply: 'Reply',
  'reply-all': 'Reply all',
  forward: 'Forward',
}

function Composer({
  accounts,
  editor,
  setEditor,
  status,
  setStatus,
  signature,
  error,
  setError,
  onWritten,
  onClose,
}: Props) {
  const busy = status.kind === 'saving'
  const locked = status.kind === 'pending' || status.kind === 'sent'
  const field = (patch: Partial<Editor>) => setEditor({ ...editor, ...patch })

  const [attachments, setAttachments] = useState<Attachment[]>([])
  const [attaching, setAttaching] = useState(false)
  const filePicker = useRef<HTMLInputElement | null>(null)

  // The strip follows the row the editor writes to. A draft that is not saved yet
  // has no row, so it has no attachments: the server hangs them on one.
  useEffect(() => {
    let live = true
    void attachmentsOf(editor.id, editor.accountId || undefined)
      .then((list) => {
        if (live) setAttachments(list)
      })
      .catch(() => {
        if (live) setAttachments([])
      })
    return () => {
      live = false
    }
  }, [editor.id, editor.accountId])

  async function save(): Promise<string | null> {
    setStatus({ kind: 'saving' })
    setError('')
    const fields = savePayload(editor)
    try {
      const account = editor.accountId || undefined
      const answer =
        editor.id === null
          ? await drafts.create(fields, account)
          : await drafts.update(editor.id, fields, account)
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

  /**
   * attach uploads each picked file once and hangs it on the draft. A draft that
   * has never been saved is saved first with what is in the window, because the
   * server stores an attachment on a row and not on a form.
   */
  async function attach(event: ChangeEvent<HTMLInputElement>) {
    const picked = Array.from(event.target.files ?? [])
    if (picked.length === 0) return

    setAttaching(true)
    setError('')
    try {
      const id = editor.id ?? (await save())
      if (!id) return
      for (const file of picked) {
        const uploaded = await blobs.upload(file)
        await drafts.attach(id, uploaded, editor.accountId || undefined)
      }
      setAttachments(await attachmentsOf(id, editor.accountId || undefined))
      onWritten()
    } catch (err) {
      setError(messageOf(err))
    } finally {
      setAttaching(false)
      if (filePicker.current) filePicker.current.value = ''
    }
  }

  async function detach(partId: number) {
    if (editor.id === null) return
    setError('')
    try {
      await drafts.detach(editor.id, partId, editor.accountId || undefined)
      setAttachments(await attachmentsOf(editor.id, editor.accountId || undefined))
      onWritten()
    } catch (err) {
      setError(messageOf(err))
    }
  }

  async function send() {
    const id = editor.id ?? (await save())
    if (!id) return

    setStatus({ kind: 'saving' })
    setError('')
    try {
      const answer = await drafts.send(id, editor.accountId || undefined)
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
      await drafts.unsend(editor.id, editor.accountId || undefined)
      setStatus({ kind: 'cancelled' })
      onWritten()
    } catch (err) {
      setError(messageOf(err))
    }
  }

  return (
    <section className="composer" aria-label="Compose" data-testid="composer">
      <header className="composer-head">
        <h2>{editor.id === null ? TITLES[editor.mode] : 'Draft'}</h2>
        <button type="button" className="icon-btn small" aria-label="Close compose" onClick={onClose}>
          <Icons.Xmark />
        </button>
      </header>

      {accounts.length > 1 ? (
        <label className="composer-field">
          <FieldLabel>From</FieldLabel>
          {/* One identity per account (#218). Disabled once the window answers a
              message or holds a saved draft: a reply leaves from the mailbox it
              came into, and a draft belongs to the account that holds it. */}
          <select
            name="from"
            data-testid="compose-from"
            value={editor.accountId}
            disabled={locked || editor.id !== null || editor.mode !== 'new'}
            onChange={(event) => field({ accountId: Number(event.target.value) })}
          >
            {accounts.map((account) => (
              <option key={account.id} value={account.id}>
                {account.label || account.email}
              </option>
            ))}
          </select>
        </label>
      ) : null}

      <label className="composer-field">
        <FieldLabel>To</FieldLabel>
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
        <FieldLabel optional>Cc</FieldLabel>
        <AddressField
          name="cc"
          testId="compose-cc"
          placeholder="Anyone the answer copies"
          value={editor.cc}
          disabled={locked}
          onChange={(cc) => field({ cc })}
        />
      </label>

      <label className="composer-field">
        <FieldLabel optional>Subject</FieldLabel>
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
        <FieldLabel>Message</FieldLabel>
        <textarea
          name="body"
          rows={8}
          data-testid="compose-body"
          value={editor.body}
          disabled={locked}
          onChange={(event) => field({ body: event.target.value })}
        />
      </label>

      {signature ? (
        <div className="composer-signature" data-testid="compose-signature">
          <span className="composer-signature-label">Signature</span>
          {/* Drawn, not typed: it is the identity's, and the queue appends it to
              the message once even though the draft never holds it. */}
          <p className="composer-signature-text">{signature}</p>
        </div>
      ) : null}

      <div className="composer-attachments" data-testid="compose-attachments">
        {attachments.map((file) => (
          <span className="attachment-chip" key={file.partId} data-testid="compose-attachment">
            <span className="attachment-name">{file.name}</span>
            <span className="attachment-size">{formatSize(file.size)}</span>
            <button
              type="button"
              className="icon-btn small"
              aria-label={`Remove ${file.name}`}
              disabled={locked}
              onClick={() => void detach(file.partId)}
            >
              <Icons.Xmark />
            </button>
          </span>
        ))}
        <button
          type="button"
          className="btn-quiet"
          data-testid="compose-attach"
          disabled={busy || locked || attaching}
          onClick={() => filePicker.current?.click()}
        >
          {attaching ? 'Attaching…' : 'Attach a file'}
        </button>
        <input
          ref={filePicker}
          type="file"
          multiple
          hidden
          data-testid="compose-file"
          onChange={(event) => void attach(event)}
        />
      </div>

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
