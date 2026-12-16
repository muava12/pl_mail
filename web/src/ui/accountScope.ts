/*
 * The account a page is showing, read from the address (#246).
 *
 * Every mail view route already answers a named account (`?account=N`) and the
 * primary one when a request names none (ADR 0005, docs/adr/0005-multi-account-
 * runtime.md). The sidebar's ACCOUNTS section and every read behind the mail
 * screens therefore agree on one thing: which account the address names. This is
 * where the browser reads it, and where the links that carry it are built, so
 * there is one answer instead of one per screen. It holds no React hook, so
 * web/src/ui/accountScope.test.mjs can call it.
 */

/**
 * accountFromParam reads `?account=N`. Anything that is not a positive whole
 * number names none, which is the primary account: a stale or hand-edited link
 * must open the mail the server answers, never a screen with no account.
 */
export function accountFromParam(raw: string | null | undefined): number | null {
  const id = Number.parseInt((raw ?? '').trim(), 10)
  if (!Number.isFinite(id) || id <= 0) return null
  return id
}

/**
 * withAccount puts an account on a link, so a link shared with somebody else opens
 * the mail it was made from. A null account leaves the path alone: the reader is on
 * the primary account, and naming it would freeze that choice into every link.
 */
export function withAccount(path: string, account: number | null | undefined): string {
  if (account === null || account === undefined) return path
  return `${path}${path.includes('?') ? '&' : '?'}account=${account}`
}

/**
 * currentAccount is the account the page is showing: the one the address names
 * when it names one of this person's accounts, else the primary one, which is
 * what the server answers to a request that names none.
 *
 * An id that is not in the list is the primary one too, never a row of its own: a
 * stale link must not draw a sidebar whose highlight belongs to no row. The list is
 * read as the two fields this needs, so the caller does not have to import the
 * sidebar's own row type to ask.
 */
export function currentAccount(
  param: string | null | undefined,
  accounts: { id: number; primary: boolean }[],
): number | null {
  if (accounts.length === 0) return null
  const named = accountFromParam(param)
  if (named !== null && accounts.some((account) => account.id === named)) return named
  const primary = accounts.find((account) => account.primary)
  return primary?.id ?? accounts[0]?.id ?? null
}
