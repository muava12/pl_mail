/*
 * What an account's password field says when a secret is already stored (#165).
 *
 * Settings → Accounts showed `•••••••• (saved)` in the incoming password field
 * but never in the outgoing one: that field's placeholder was the hard-coded
 * sentence "Same as the incoming password", although the answer carries
 * `smtp.hasPassword` (web/src/settings/api.ts:84, filled from
 * server/internal/auth/handlers.go:114-121). An account whose SMTP secret is its
 * own therefore read as an account that has none.
 *
 * Both fields are one rule: a field that already holds a sealed secret shows the
 * mask, and a field that will fall back to another secret says which one.
 *
 * This module holds no React: web/src/settings/passwordMask.test.mjs imports it
 * with node --test.
 */

/** The dots a password field shows instead of the secret it holds. */
export const SAVED_MASK = '••••••••'

/** The hint that the stored secret is what an empty field keeps. */
const SAVED_HINT = `${SAVED_MASK} (saved)`

/**
 * savedPasswordHint is the incoming password field's placeholder: the mask when
 * the account has a sealed secret, nothing when it has none, because a new
 * account has nothing saved to mask.
 */
export function savedPasswordHint(stored: boolean): string {
  return stored ? SAVED_HINT : ''
}

/**
 * outgoingPasswordHint is the outgoing password field's placeholder. The
 * outgoing login follows the incoming one when this account stored no secret of
 * its own, so that case says so; a stored secret of its own is masked like any
 * other.
 */
export function outgoingPasswordHint(stored: boolean): string {
  return stored ? SAVED_HINT : 'Same as the incoming password'
}
