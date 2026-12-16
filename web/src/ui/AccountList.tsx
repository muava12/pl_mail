/*
 * The ACCOUNTS section of the sidebar (#246).
 *
 * This is the port of templates/_partials/_account_list.html.twig: one row per
 * account, wearing the same pill as a folder row, the name a link to that
 * account, and a chevron that opens the account's folder list. The reference's
 * partial draws that from the server's own render; here the same rules are the
 * pure functions in sidebarAccounts.ts, and this component only fetches and draws.
 *
 * The account travels in the URL (`?account=N`), so a row's highlight and the mail
 * beside it cannot disagree, and a link can be shared. Every view route answers a
 * named account already (ADR 0005).
 */
import { useEffect, useState } from 'react'
import { Link, useSearchParams } from 'react-router-dom'

import { ApiError } from '../auth/api'
import { listSidebarAccounts, type SidebarAccount } from '../mail/api'
import { currentAccount } from './accountScope'
import { Icons } from './icons'
import { accountRows } from './sidebarAccounts'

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

export function AccountList() {
  const { accounts, error } = useSidebarAccounts()
  const [params] = useSearchParams()

  const current = currentAccount(params.get('account'), accounts)
  const rows = accountRows(accounts, current)

  return (
    <section className="side-section account-list" aria-label="Accounts">
      <header>
        <Icons.ChevronDown size={12} />
        <span className="side-heading">Accounts</span>
      </header>

      {error !== '' ? <p className="side-empty">{error}</p> : null}

      {error === '' && accounts.length === 0 ? <p className="side-empty side-empty-italic">No accounts yet</p> : null}

      {rows.length > 0 ? (
        <ul className="side-accounts">
          {rows.map((row) => (
            // The pill is the wrapper, not the link: on the link the highlight
            // would stop before the chevron and cut the row in half, which is what
            // the reference's partial says it got wrong once.
            <li className={row.active ? 'account-row active' : 'account-row'} key={row.id}>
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
            </li>
          ))}
        </ul>
      ) : null}
    </section>
  )
}
