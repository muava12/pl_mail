#!/usr/bin/env bash
# Browser proof for the Add account form (#204). It starts a database of its own
# (lib-stack.sh: own compose project, own port, removed at the end), builds the
# bundle and the binary, makes one owner through the app's own /api/auth/setup
# route so the browser signs in for real, and hands the page to
# web/e2e/accounts.mjs.
#
# The assertions live in the node script, so it can also be pointed at another
# server with GO_BASE. This script only puts a server there to drive.
#
# What it proves: the IMAP/OAuth switch swaps the form, the provider preset fills
# host, port and TLS on both halves and leaves a typed password alone, the screen
# refuses a half-filled form field by field, the route answers 400 with the same
# sentence, and Test connection reports a real mail server's refusal.
#
# What it does not prove: that a mailbox imports over the TLS mode it saved. That
# is `go test -tags integration ./internal/imap` (a fake server over a real socket)
# and an import against a mailbox you own; nothing here sends or fetches mail.
#
# Usage: server/scripts/accounts-ui-proof.sh [port]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
EMAIL="accounts-ui-owner@plmail.test"
PASSWORD="accounts-ui-password-1"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")"
}
trap cleanup EXIT

if [ ! -d "$ROOT/web/node_modules/playwright" ]; then
  printf 'playwright is missing; run (cd web && npm ci) first\n' >&2
  exit 1
fi

# The bundle the server serves has to be the one this checkout builds: a stale
# web/dist would drive a screen that does not carry the change.
printf '\n== building web/dist ==\n'
(cd "$ROOT/web" && npm run build >/tmp/accounts-ui-build.$$ 2>&1) || {
  cat /tmp/accounts-ui-build.$$
  rm -f /tmp/accounts-ui-build.$$
  printf 'the bundle did not build\n' >&2
  exit 1
}
rm -f /tmp/accounts-ui-build.$$

printf '\n== database ==\n'
if ! stack_start "$ROOT"; then
  printf 'could not start a database; nothing to prove against\n' >&2
  exit 1
fi
printf 'database: project %s, port %s, %s tables\n' "$STACK_PROJECT" "$STACK_PORT" "$STACK_TABLES"

printf '\n== server ==\n'
if ! go build -o "$BIN" ./cmd/plmail; then
  printf 'the binary did not build\n' >&2
  exit 1
fi

APP_KEY="$(head -c 32 /dev/urandom | base64 -w0)"

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$ROOT/web/dist" \
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 200); do
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break
  sleep 0.1
done
if ! curl -sf -o /dev/null "${BASE}/healthz"; then
  printf 'the server did not answer /healthz\n' >&2
  exit 1
fi
printf 'listening on %s\n' "$BASE"

# One owner, with an account whose host does not resolve: the import after setup
# fails at once, which is the state the screen exists for, and it keeps this script
# off the network until the one deliberate dial below.
setup="{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Accounts\",\"nameLast\":\"Owner\",\"imapHost\":\"mail.invalid.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}"
code="$(curl -s -o /tmp/accounts-ui-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' -d "$setup")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/accounts-ui-setup.$$)" >&2
  rm -f /tmp/accounts-ui-setup.$$
  exit 1
fi
rm -f /tmp/accounts-ui-setup.$$
printf 'setup: one owner (%s) with one account\n' "$EMAIL"

GO_BASE="$BASE" LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" node "$ROOT/web/e2e/accounts.mjs"
