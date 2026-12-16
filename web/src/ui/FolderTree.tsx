/*
 * The folder tree in the sidebar (#88).
 *
 * It draws what the server answers — GET /api/mail/folders, which is Mailbox/get
 * plus the parentId the paths give — with the unread counter each mailbox row
 * already stores. Three writes stand beside it: create, rename and delete, and
 * each one goes through Mailbox/set the way a mail client's does.
 *
 * A deletion asks first, and a folder that still holds messages says how many:
 * the server refuses it until the caller sends onDestroyRemoveEmails, so a wrong
 * click cannot lose mail.
 *
 * The section reuses the sidebar's own section classes and adds rows of its own,
 * so the measured inbox chrome beside it does not move (docs/port/ui-parity.md).
 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { NavLink, useSearchParams } from 'react-router-dom'

import { createFolder, deleteFolder, listFolders, renameFolder, type MailFolder } from '../mail/api'
import { ApiError } from '../auth/api'
import { accountFromParam, withAccount } from './accountScope'
import { buildFolderTree, flattenTree, systemFolder, treeFolders, type FolderNode } from './folderTree'
import { Icons } from './icons'
import { usePresence } from './presence'

/** FOLDERS_CHANGED wakes every mounted tree after a write, so the counters on
 *  the sidebar and on the list's move menu come from the server again. */
export const FOLDERS_CHANGED = 'plmail:folders-changed'

/** announceFolders tells the other trees that a folder was written. */
export function announceFolders(): void {
  window.dispatchEvent(new Event(FOLDERS_CHANGED))
}

/**
 * useFolders reads the account's folders, and reads them again when a write
 * anywhere announces itself. A failed read keeps the last answer: a tree that
 * blinks is worse than one a moment out of date.
 *
 * `enabled` is false for a list that cannot move a message: it then reads
 * nothing, so a list nobody can file from costs no request.
 */
export function useFolders(enabled = true): { folders: MailFolder[]; error: string } {
  return useFoldersFor(null, enabled)
}

/** useFoldersFor is useFolders for one account: the tree of the account the page
 *  is on (#246), never the primary account's tree beside another account's mail. */
export function useFoldersFor(account: number | null, enabled = true): { folders: MailFolder[]; error: string } {
  const [folders, setFolders] = useState<MailFolder[]>([])
  const [error, setError] = useState('')
  const [version, setVersion] = useState(0)

  useEffect(() => {
    if (!enabled) return
    const controller = new AbortController()
    void (async () => {
      try {
        const answer = await listFolders(controller.signal, account)
        if (controller.signal.aborted) return
        setFolders(answer.folders)
        setError('')
      } catch (cause) {
        if (controller.signal.aborted) return
        setError(cause instanceof ApiError ? cause.message : 'The folders could not be read.')
      }
    })()
    return () => controller.abort()
  }, [version, enabled, account])

  useEffect(() => {
    const wake = () => setVersion((value) => value + 1)
    window.addEventListener(FOLDERS_CHANGED, wake)
    return () => window.removeEventListener(FOLDERS_CHANGED, wake)
  }, [])

  return { folders, error }
}

/** One state at a time, so a 212px column never shows two forms at once. */
type Draft =
  | { kind: 'idle' }
  | { kind: 'create'; parentId: string; name: string }
  | { kind: 'rename'; id: string; name: string }
  | { kind: 'delete'; node: FolderNode }

export function FolderTree() {
  const [params] = useSearchParams()
  const account = accountFromParam(params.get('account'))
  const { folders, error } = useFoldersFor(account)
  const [draft, setDraft] = useState<Draft>({ kind: 'idle' })
  // The folder whose menu is open, so the three actions do not stand under every
  // row of a narrow column.
  const [menu, setMenu] = useState('')
  const [failure, setFailure] = useState('')
  const [busy, setBusy] = useState(false)
  const inputRef = useRef<HTMLInputElement | null>(null)
  // The button that opened the menu, so Escape can hand the focus back to it.
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  // The menu leaves the way it arrived: it stays one exit duration longer than
  // `menu`, under the row it belongs to.
  const pop = usePresence(menu !== '')
  const [shown, setShown] = useState('')

  const nodes = buildFolderTree(treeFolders(folders))

  useEffect(() => {
    if (menu !== '') setShown(menu)
  }, [menu])

  // A menu closes on Escape and on a press anywhere outside it, and Escape puts
  // the focus back on the button that opened it.
  useEffect(() => {
    if (menu === '') return
    const outside = (event: Event) => {
      if (!(event.target instanceof Node)) return
      if (triggerRef.current?.contains(event.target)) return
      if (event.target instanceof Element && event.target.closest('.tree-pop') !== null) return
      setMenu('')
    }
    const onKey = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      setMenu('')
      triggerRef.current?.focus()
    }
    document.addEventListener('mousedown', outside)
    document.addEventListener('keydown', onKey)
    return () => {
      document.removeEventListener('mousedown', outside)
      document.removeEventListener('keydown', onKey)
    }
  }, [menu])

  useEffect(() => {
    if (draft.kind === 'create' || draft.kind === 'rename') inputRef.current?.focus()
  }, [draft])

  const submit = useCallback(async (run: () => Promise<unknown>) => {
    setBusy(true)
    setFailure('')
    try {
      await run()
      setDraft({ kind: 'idle' })
      setMenu('')
      announceFolders()
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The folder could not be saved.')
    } finally {
      setBusy(false)
    }
  }, [])

  const startCreate = (parentId: string) => {
    setFailure('')
    setMenu('')
    setDraft({ kind: 'create', parentId, name: '' })
  }

  return (
    <section className="side-section folder-tree" aria-label="Folders">
      <header>
        <Icons.ChevronDown size={12} />
        <span className="side-heading">Folders</span>
        <button className="tree-add" type="button" aria-label="New folder" title="New folder" onClick={() => startCreate('')}>
          <Icons.Plus size={12} />
        </button>
      </header>

      {error !== '' ? <p className="side-empty">{error}</p> : null}

      {draft.kind === 'create' ? (
        <form
          className="tree-form"
          onSubmit={(event) => {
            event.preventDefault()
            if (busy || draft.name.trim() === '') return
            const parentId = draft.parentId
            void submit(() => createFolder(draft.name, parentId === '' ? undefined : parentId))
          }}
        >
          <input
            ref={inputRef}
            className="tree-input"
            aria-label="Folder name"
            placeholder={draft.parentId === '' ? 'New folder' : 'New subfolder'}
            value={draft.name}
            onChange={(event) => setDraft({ ...draft, name: event.target.value })}
            onKeyDown={(event) => {
              if (event.key === 'Escape') setDraft({ kind: 'idle' })
            }}
          />
          <button className="tree-confirm" type="submit" disabled={busy || draft.name.trim() === ''}>
            Add
          </button>
        </form>
      ) : null}

      {nodes.length === 0 && draft.kind !== 'create' ? <p className="side-empty">No folders yet</p> : null}

      {nodes.length > 0 ? (
        <ul className="tree">
          {flattenTree(nodes).map((node) => (
            <li className="tree-item" key={node.id} style={{ paddingLeft: `${node.depth * 12}px` }}>
              {draft.kind === 'rename' && draft.id === node.id ? (
                <form
                  className="tree-form"
                  onSubmit={(event) => {
                    event.preventDefault()
                    if (busy || draft.name.trim() === '') return
                    const id = draft.id
                    void submit(() => renameFolder(id, draft.name))
                  }}
                >
                  <input
                    ref={inputRef}
                    className="tree-input"
                    aria-label={`New name for ${node.name}`}
                    value={draft.name}
                    onChange={(event) => setDraft({ ...draft, name: event.target.value })}
                    onKeyDown={(event) => {
                      if (event.key === 'Escape') setDraft({ kind: 'idle' })
                    }}
                  />
                  <button className="tree-confirm" type="submit" disabled={busy || draft.name.trim() === ''}>
                    Save
                  </button>
                </form>
              ) : (
                <>
                  <NavLink className="tree-row" to={withAccount(`/folders/${node.id}`, account)} title={node.name}>
                    <Icons.Folder size={14} />
                    <span className="tree-name">{node.name}</span>
                    {node.unread > 0 ? (
                      <span className="tree-count" aria-label={`${node.unread} unread`}>
                        {node.unread}
                      </span>
                    ) : null}
                  </NavLink>
                  {systemFolder(node) ? null : (
                    <button
                      className="tree-menu-open"
                      type="button"
                      aria-label={`Actions for ${node.name}`}
                      aria-haspopup="menu"
                      aria-expanded={menu === node.id}
                      onClick={(event) => {
                        setFailure('')
                        triggerRef.current = event.currentTarget
                        setMenu(menu === node.id ? '' : node.id)
                      }}
                    >
                      <Icons.Ellipsis size={12} />
                    </button>
                  )}
                  {(menu === node.id || (pop.closing && shown === node.id)) && draft.kind === 'idle' ? (
                    <div
                      className={pop.closing ? 'tree-pop is-closing' : 'tree-pop'}
                      role="menu"
                      aria-label={`Actions for ${node.name}`}
                      data-state={pop.closing ? 'closed' : 'open'}
                    >
                      <button className="tree-pop-item" type="button" role="menuitem" onClick={() => startCreate(node.id)}>
                        New subfolder
                      </button>
                      <button
                        className="tree-pop-item"
                        type="button"
                        role="menuitem"
                        onClick={() => {
                          setFailure('')
                          setMenu('')
                          setDraft({ kind: 'rename', id: node.id, name: node.name })
                        }}
                      >
                        Rename
                      </button>
                      <button
                        className="tree-pop-item is-danger"
                        type="button"
                        role="menuitem"
                        onClick={() => {
                          setFailure('')
                          setMenu('')
                          setDraft({ kind: 'delete', node })
                        }}
                      >
                        Delete
                      </button>
                    </div>
                  ) : null}
                </>
              )}

              {draft.kind === 'delete' && draft.node.id === node.id ? (
                <div className="tree-confirm-box">
                  <p>
                    Delete <strong>{node.name}</strong>
                    {node.total > 0
                      ? ` and the ${node.total} ${node.total === 1 ? 'message' : 'messages'} in it?`
                      : '?'}
                  </p>
                  <div className="tree-actions">
                    <button
                      className="tree-confirm"
                      type="button"
                      disabled={busy}
                      onClick={() => void submit(() => deleteFolder(node.id, node.total > 0))}
                    >
                      Delete
                    </button>
                    <button
                      className="tree-cancel"
                      type="button"
                      onClick={() => {
                        setFailure('')
                        setDraft({ kind: 'idle' })
                      }}
                    >
                      Cancel
                    </button>
                  </div>
                </div>
              ) : null}
            </li>
          ))}
        </ul>
      ) : null}

      {failure !== '' ? <p className="tree-error">{failure}</p> : null}
    </section>
  )
}
