/*
 * The ACCOUNTS section of the sidebar, as data (#246).
 *
 * The reference is templates/_partials/_account_list.html.twig, which draws one
 * row per account into the same pill as a folder, its name a link to that
 * account, and a chevron that opens its folder list. What that partial decides at
 * render time — which row is the one on screen, what each control is called out
 * loud, which id its folder frame wears — is decided here instead, so this module
 * can be tested without a browser: web/src/ui/sidebarAccounts.test.mjs imports it
 * with node --test.
 *
 * This module holds no React, and no fetch: the component in AccountList.tsx does
 * both, and reads every answer through the functions below.
 */

/** One account as GET /api/mail/sidebar/accounts answers it. */
export type SidebarAccount = {
  id: number
  /** The account's own name. Empty when nobody gave it one. */
  label: string
  /** The address it signs in with. What a row shows when it has no name. */
  address: string
  primary: boolean
  /** Which identity colour the account wears. Never its sort order: reordering
   *  accounts must not re-colour them (the partial says why). */
  colorIndex: number
  customColor?: string
  /** The account's receive switch. An account that is off dims rather than
   *  changes hue: still the same account, visibly asleep. */
  mailEnabled: boolean
  /** Whether the server has this account's folder list open. */
  expanded: boolean
}

/** One row of the section, as the component draws it. */
export type AccountRow = {
  id: number
  /** What the name reads: the account's name, or its address when it has none. */
  name: string
  address: string
  /** Where the name goes: that account's view, with the account in the URL. */
  href: string
  /** Whether this is the account the address names, so the pill is highlighted. */
  active: boolean
  expanded: boolean
  /** The identity colour, clamped to the eight the palette paints. */
  colorIndex: number
  customColor?: string
  /** Whether the dot dims. */
  dim: boolean
  /** The name's accessible label. The span it hides is `truncate`, and a name a
   *  screen reader reads as "kontakt@…" because CSS ran out of room is not a
   *  name. */
  openLabel: string
  /** The chevron's accessible label, carrying the account's name: every account
   *  renders one of these, so "Toggle account folders" three times over is three
   *  controls nobody can tell apart. */
  toggleLabel: string
  /** The id the folder list wears, so the chevron can say what it controls. */
  foldersId: string
}

/** howManyColors is the size of the palette in styles.css. An index outside it
 *  would paint nothing, so a stored value from another version is clamped. */
export const ACCOUNT_COLORS = 8

/** accountName is what a row reads: the account's name, or its address when the
 *  name is blank. The reference's label is its nickname else its address, so a
 *  row is never empty and never just whitespace. */
export function accountName(account: SidebarAccount): string {
  const label = account.label.trim()
  return label !== '' ? label : account.address.trim()
}

/** accountColor is the palette index the dot paints, clamped into the palette. */
export function accountColor(account: SidebarAccount): number {
  const index = Math.trunc(account.colorIndex)
  if (!Number.isFinite(index) || index < 0) return 0
  return index >= ACCOUNT_COLORS ? ACCOUNT_COLORS - 1 : index
}

/** accountToggleLabel is what the chevron is called: the account it belongs to and
 *  what pressing it does. Every account renders one of these, so a name without
 *  the account is three controls a screen reader cannot tell apart. */
export function accountToggleLabel(name: string, expanded: boolean): string {
  return `${expanded ? 'Hide' : 'Show'} the folders of ${name}`
}

/** accountHref is where the name goes. The account travels in the URL, which is
 *  the shape every view route already answers (`?account=N`, ADR 0005), so the
 *  address can be shared and the row it highlights is the one it names. */
export function accountHref(account: SidebarAccount): string {
  return `/?account=${account.id}`
}

/**
 * accountRows turns the server's list into the rows the section draws, in the
 * server's order: the primary account first, then the person's own order.
 *
 * `active` is decided from the account the page is showing rather than by the
 * router's path match: every account's name links to the same route, so only the
 * query tells them apart.
 */
export function accountRows(accounts: SidebarAccount[], currentId: number | null): AccountRow[] {
  return accounts.map((account) => {
    const name = accountName(account)
    return {
      id: account.id,
      name,
      address: account.address,
      href: accountHref(account),
      active: currentId !== null && account.id === currentId,
      expanded: account.expanded,
      colorIndex: accountColor(account),
      customColor: account.customColor,
      dim: !account.mailEnabled,
      openLabel: `Open the mail of ${name}`,
      toggleLabel: accountToggleLabel(name, account.expanded),
      foldersId: `account-folders-${account.id}`,
    }
  })
}

/** expandedIds is the accounts whose folders the server has open, for the render
 *  that follows a reload: the state comes back with the rows, not from the
 *  browser remembering it. */
export function expandedIds(accounts: SidebarAccount[]): number[] {
  return accounts.filter((account) => account.expanded).map((account) => account.id)
}
