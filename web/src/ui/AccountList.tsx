/*
 * The ACCOUNTS section of the sidebar (#246).
 *
 * This is the port of templates/_partials/_account_list.html.twig: one row per
 * account, wearing the same pill as a folder row, the name a link to that
 * account, and a chevron that opens the account's folder list. The reference's
 * partial draws that from the server's own render; here the same rules are the
 * pure functions in sidebarAccounts.ts, and this component only fetches and draws.
 *
 * Two things the partial is emphatic about, and this file keeps:
 *   - the pill is the row, not the link inside it, so the highlight covers the
 *     chevron too;
 *   - the name and the chevron are two controls. Clicking a row toggled once, and
 *     that left no way to ask for the account itself.
 *
 * The folders of an account are read when its chevron is pressed, not before: a
 * sidebar that read every account's folder list on every page would be one request
 * per account for lists nobody opened.
 *
 * The account travels in the URL (`?account=N`), so a row's highlight and the mail
 * beside it cannot disagree, and a link can be shared. Every view route answers a
 * named account already (ADR 0005).
 */
import { useCallback, useEffect, useRef, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'

import { ApiError } from '../auth/api'
import {
  listFolders,
  listSidebarAccounts,
  setAccountExpanded,
  type MailFolder,
  type SidebarAccount,
} from '../mail/api'
import { accountFromParam, currentAccount, withAccount } from './accountScope'
import { buildFolderTree, flattenTree } from './folderTree'
import { Icons } from './icons'
import { accountRows, accountToggleLabel } from './sidebarAccounts'

/** ACCOUNTS_CHANGED wakes the section after something outside it wrote — an
 *  account added in Settings, or an import that changed what a row says. */
export const ACCOUNTS_CHANGED = 'plmail:accounts-changed'

/** announceAccounts tells every mounted section to read the list again. */
export function announceAccounts(): void {
  window.dispatchEvent(new Event(ACCOUNTS_CHANGED))
}

/**
 * useSidebarAccounts reads the accounts of the signed-in person, and reads them
 * again when anything announces a write. A failed read keeps the last answer: a
 * sidebar that blinks away is worse than one a moment out of date.
 */
export function useSidebarAccounts(): { accounts: SidebarAccount[]; error: string; reload: () => void } {
  const [accounts, setAccounts] = useState<SidebarAccount[]>([])
  const [error, setError] = useState('')
  const [version, setVersion] = useState(0)

  useEffect(() => {
    const controller = new AbortController()
    void (async () => {
      try {
        const answer = await listSidebarAccounts(controller.signal)
        if (controller.signal.aborted) return
        setAccounts(answer.accounts ?? [])
        setError('')
      } catch (cause) {
        if (controller.signal.aborted) return
        setError(cause instanceof ApiError ? cause.message : 'The accounts could not be read.')
      }
    })()
    return () => controller.abort()
  }, [version])

  useEffect(() => {
    const wake = () => setVersion((value) => value + 1)
    window.addEventListener(ACCOUNTS_CHANGED, wake)
    return () => window.removeEventListener(ACCOUNTS_CHANGED, wake)
  }, [])

  return { accounts, error, reload: () => setVersion((value) => value + 1) }
}

/**
 * nodesOf arranges one account's folders as the rows its chevron opens.
 *
 * Every folder, including the ones with a role: the four fixed rows at the top of
 * the sidebar belong to the account on screen, and an account's own list has no
 * such rows beside it. That is why the FOLDERS section filters them out and this
 * list does not.
 */
function nodesOf(folders: MailFolder[] | undefined) {
  return folders === undefined ? [] : flattenTree(buildFolderTree(folders))
}

export function AccountList() {
  const { accounts, error } = useSidebarAccounts()
  const [params] = useSearchParams()

  // Which accounts have their folders on screen, and the folders of each one that
  // has been read. Both start from what the server answered: an account it has
  // open is drawn open, not opened after the first paint.
  const [open, setOpen] = useState<number[]>([])
  const [folders, setFolders] = useState<Record<number, MailFolder[]>>({})
  const [failure, setFailure] = useState('')

  // Every account whose folders this page has asked for, so a read that failed is
  // not retried on every render: one message is the answer to a server that is
  // down, not a request per frame.
  const asked = useRef<number[]>([])

  // The row the address names is the highlighted one; with nothing named it is the
  // primary account, which is what the server answers to a request that names none.
  const rows = accountRows(accounts, currentAccount(params.get('account'), accounts))

  const readFolders = useCallback(async (id: number) => {
    if (!asked.current.includes(id)) asked.current.push(id)
    try {
      const answer = await listFolders(undefined, id)
      setFolders((current) => ({ ...current, [id]: answer.folders }))
      setFailure('')
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The folders could not be read.')
    }
  }, [])

  // The accounts the server has open are drawn open, with the folders it already
  // knows they hold: the reference renders those rows in the same response, so the
  // list never arrives one request later and blinks on every visit.
  useEffect(() => {
    const openIDs = accounts.filter((account) => account.expanded).map((account) => account.id)
    setOpen(openIDs)
    for (const id of openIDs) {
      if (!asked.current.includes(id)) void readFolders(id)
    }
  }, [accounts, readFolders])


  // persist remembers the toggle on the person's own row, so the list is open
  // again at the next load and in every browser. A write that fails says so: a
  // chevron that looks saved and comes back closed is worse than a message.
  const persist = useCallback(async (id: number, expanded: boolean) => {
    try {
      await setAccountExpanded(id, expanded)
    } catch (cause) {
      setFailure(cause instanceof ApiError ? cause.message : 'The sidebar could not be saved.')
    }
  }, [])

  // toggle opens or closes one account's folder list. Opening it reads that
  // account's folders the first time and keeps them: the reference's frame is
  // fetched once per open, and a list that reloads on every press blinks.
  const toggle = (id: number) => {
    if (open.includes(id)) {
      setOpen((current) => current.filter((other) => other !== id))
      void persist(id, false)
      return
    }
    setOpen((current) => [...current, id])
    if (folders[id] === undefined && !asked.current.includes(id)) void readFolders(id)
    void persist(id, true)
  }

  return (
    <section className="side-section account-list" aria-label="Accounts">
      <header>
        <Icons.ChevronDown size={12} />
        <span className="side-heading">Accounts</span>
      </header>

      {error !== '' ? <p className="side-empty">{error}</p> : null}

      {error === '' && accounts.length === 0 ? <p className="side-empty side-empty-italic">No accounts yet</p> : null}
      {failure !== '' ? <p className="side-empty" role="alert">{failure}</p> : null}

      {rows.length > 0 ? (
        <ul className="side-accounts">
          {rows.map((row) => {
            const expanded = open.includes(row.id)
            const list = folders[row.id]
            return (
              // The pill is the wrapper, not the link: on the link the highlight
              // would stop before the chevron and cut the row in half, which is
              // what the reference's partial says it got wrong once.
              <li className="account-item" key={row.id}>
                <div className={row.active ? 'account-row active' : 'account-row'}>
                <Link
                  className="account-open"
                  to={row.href}
                  aria-label={row.openLabel}
                  title={row.address}
                  data-account-id={row.id}
                >
                  {/* The account's identity colour, the same tone its rows wear in
                      the lists, so a coloured dot on a message and this dot are the
                      same account. An account that is switched off dims rather than
                      changes hue: still the same account, visibly asleep. */}
                  <span
                    className="side-account-dot"
                    data-index={row.colorIndex}
                    data-dim={row.dim ? 'true' : 'false'}
                    style={row.customColor !== undefined ? { background: row.customColor } : undefined}
                    aria-hidden="true"
                  />
                  <span className="account-name">{row.name}</span>
                </Link>

                {/* The disclosure, apart from the link. `aria-expanded` because
                    which way pressing it goes is not visible to a screen reader,
                    and a name that carries the account because every account
                    renders one of these. */}
                <button
                  type="button"
                  className="account-toggle"
                  aria-label={accountToggleLabel(row.name, expanded)}
                  aria-expanded={expanded}
                  aria-controls={row.foldersId}
                  data-account-toggle={row.id}
                  onClick={() => toggle(row.id)}
                >
                  <span className={expanded ? 'account-chevron is-open' : 'account-chevron'} aria-hidden="true">
                    <Icons.ChevronRight size={12} />
                  </span>
                </button>
                </div>

                {/* The folders of this account, drawn under its own row: outside
                    the pill, as the reference's frame is. Nothing is fetched for
                    an account nobody opened. */}
                <ul className="account-folders" id={row.foldersId} hidden={!expanded}>
                  {nodesOf(list).map((node) => (
                    <li className="account-folder" key={node.id} style={{ paddingLeft: `${node.depth * 12}px` }}>
                      <Link
                        className="tree-row"
                        to={withAccount(`/folders/${node.id}`, row.id)}
                        title={node.name}
                        data-account-folder={node.id}
                      >
                        <Icons.Folder size={14} />
                        <span className="tree-name">{node.name}</span>
                        {node.unread > 0 ? (
                          <span className="tree-count" aria-label={`${node.unread} unread`}>
                            {node.unread}
                          </span>
                        ) : null}
                      </Link>
                    </li>
                  ))}
                  {expanded && list !== undefined && nodesOf(list).length === 0 ? (
                    <li className="side-empty">No folders yet</li>
                  ) : null}
                </ul>
              </li>
            )
          })}
        </ul>
      ) : null}
    </section>
  )
}
