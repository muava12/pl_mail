#!/usr/bin/env bash
# The browser suite for the deployed Go app, signed in from a stored session.
#
# Usage:
#   server/scripts/e2e-go.sh [--state-only]
#
# Every browser check before this one signed in through the login form with a
# password the script owned, because it started the server itself and could seed
# the person. The deployed app has no such account to seed: its owner signs in
# with a password and a TOTP code, and a check that needs either of them is a
# check nobody can rerun. So the session is made once, outside this script, and
# written where every run can read it (server/cmd/plmail-session does the making,
# docs/port/release.md the two commands).
#
# This script does not make a session. It refuses to run without one, because a
# suite that quietly falls back to the login form proves nothing about the
# stored session: it would pass on a laptop with no state file at all.
#
# Env:
#   PLMAIL_E2E_STATE  default /data/home/appdata/plmail-go/ops/browser-state.json,
#                     the box-03 path; a laptop run copies that file once and
#                     points this at the copy
#   GO_BASE           default https://mail.otomates.my.id
#
# --state-only checks the state file and stops: no browser, no network. It is the
# unit a mint is verified with, and it is what tells a failing run whether the
# session or the screen is at fault.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"

STATE="${PLMAIL_E2E_STATE:-/data/home/appdata/plmail-go/ops/browser-state.json}"
GO_BASE="${GO_BASE:-https://mail.otomates.my.id}"
MINT="server/cmd/plmail-session"
STATE_ONLY=0

case "${1:-}" in
  --state-only) STATE_ONLY=1 ;;
  "") ;;
  *)
    printf 'usage: %s [--state-only]\n' "$0" >&2
    exit 2
    ;;
esac

die() {
  printf 'FAIL: %s\n' "$*" >&2
  exit 1
}

# 1. The file is there, and nobody else on the box can read it. A cookie jar is a
# live credential for thirty days: a group-readable copy is a session handed out.
[ -f "$STATE" ] || die "no browser state at ${STATE}
  the suite runs signed in, and it will not sign in for itself
  create the state once: ${MINT} (see docs/port/release.md), or point
  PLMAIL_E2E_STATE at an existing copy"

MODE="$(stat -c '%a' "$STATE" 2>/dev/null || printf '?')"
[ "$MODE" = "600" ] || die "the browser state at ${STATE} is mode ${MODE}, want 600
  fix: chmod 600 ${STATE}"

# 2. The cookie in it is the session cookie, and it has not run out. Playwright
# sends an expired cookie happily and the app answers the login form, so a stale
# file would read as "the screen is broken" instead of "mint a new session".
# node does the reading because the file is JSON and node is already a
# requirement of the suite.
verdict="$(node -e '
const fs = require("node:fs")
const path = process.argv[1]
const want = process.argv[2]
let jar
try {
  jar = JSON.parse(fs.readFileSync(path, "utf8"))
} catch (error) {
  console.log(`bad\tnot JSON: ${String(error.message).slice(0, 120)}`)
  process.exit(0)
}
const cookies = Array.isArray(jar.cookies) ? jar.cookies : []
const session = cookies.filter((c) => c.name === "plmail_session")
if (session.length === 0) {
  console.log(`bad\tno plmail_session cookie among ${cookies.length}`)
  process.exit(0)
}
const cookie = session[0]
const host = new URL(want).hostname
if (cookie.domain !== host) {
  console.log(`bad\tthe cookie is for ${cookie.domain}, not ${host}`)
  process.exit(0)
}
// -1 is Playwright for a cookie with no expiry, which the app never sets: the
// session cookie carries Max-Age. Treat it as "cannot tell" rather than "fine".
const expires = Number(cookie.expires)
if (!Number.isFinite(expires) || expires <= 0) {
  console.log("bad\tthe cookie carries no expiry")
  process.exit(0)
}
const left = Math.round((expires * 1000 - Date.now()) / 1000)
if (left <= 0) {
  console.log(`expired\tits session ran out ${Math.round(-left / 3600)}h ago`)
  process.exit(0)
}
console.log(`ok\t${Math.floor(left / 3600)}h left, ${cookies.length} cookie(s), ${cookie.domain}`)
' "$STATE" "$GO_BASE")"

case "$verdict" in
  ok*)
    printf 'ok: session in %s — %s\n' "$STATE" "$(printf '%s' "$verdict" | cut -f2)"
    ;;
  expired*)
    die "the session in ${STATE} has run out: $(printf '%s' "$verdict" | cut -f2)
  mint a new one: ${MINT} (see docs/port/release.md)"
    ;;
  *)
    die "the browser state at ${STATE} holds no usable session: $(printf '%s' "$verdict" | cut -f2)
  mint it: ${MINT} (see docs/port/release.md)"
    ;;
esac

if [ "$STATE_ONLY" = 1 ]; then
  exit 0
fi

cd "$ROOT"
# The spec reads the same two variables. Nothing here signs in: the browser is
# handed the stored cookie and the specs start on a signed-in page.
PLMAIL_E2E_STATE="$STATE" GO_BASE="$GO_BASE" \
  node web/e2e/session-persist.mjs
