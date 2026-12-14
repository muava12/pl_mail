/*
 * Settings → Mail accounts → Aliases (#206).
 *
 * The reference's subpage (`templates/settings/_aliases.html.twig` in the PHP
 * tree) lists every address an account answers as, with the switch for each one.
 * This server has the read: the `email_alias` rows it already syncs from a
 * provider. So the page lists them, says which account each lands in, and says in
 * one sentence what is not here yet, rather than drawing buttons that would do
 * nothing.
 */
import { useEffect, useState } from 'react'
import { messageOf } from '../auth/AuthGate'
import { accountsApi, type AccountSettings, type Alias } from './api'

export function Aliases() {
  const [aliases, setAliases] = useState<Alias[]>([])
  const [accounts, setAccounts] = useState<AccountSettings[]>([])
  const [loaded, setLoaded] = useState(false)
  const [error, setError] = useState('')

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const [addresses, list] = await Promise.all([accountsApi.aliases(), accountsApi.list()])
        if (cancelled) return
        setAliases(addresses.aliases)
        setAccounts(list.accounts)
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

  return (
    <section className="pane settings-pane" aria-labelledby="aliases-head">
      <div className="pane-head">
        <div className="settings-card-heading">
          <h2 className="pane-title" id="aliases-head">
            Email addresses
          </h2>
          <p className="settings-card-note">Addresses this account sends and receives as.</p>
        </div>
      </div>

      {error ? (
        <p className="auth-error" role="alert">
          {error}
        </p>
      ) : null}

      {!loaded ? (
        <p className="pane-note">Reading the addresses…</p>
      ) : aliases.length === 0 ? (
        <p className="pane-note">No addresses yet.</p>
      ) : (
        <ul className="alias-list">
          {aliases.map((alias) => (
            <li className="alias-row" key={alias.id}>
              <span className="alias-address">{alias.address}</span>
              {alias.name ? <span className="alias-name">{alias.name}</span> : null}
              <span className="alias-account">{accountLabel(accounts, alias.accountId)}</span>
              <span className="alias-status">{alias.status}</span>
            </li>
          ))}
        </ul>
      )}

      <p className="pane-note">
        Adding an address, switching one off, and asking the provider to refresh them are not in this
        server yet. What is here is what the accounts already sync.
      </p>
    </section>
  )
}

/** accountLabel names the account an address lands in, or says it is gone. */
function accountLabel(accounts: AccountSettings[], id: number): string {
  return accounts.find((account) => account.id === id)?.label ?? 'a removed account'
}
