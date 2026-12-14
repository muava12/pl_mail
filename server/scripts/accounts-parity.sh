#!/usr/bin/env bash
# Parity harness for the Mail accounts screen (#206).
#
# The reference is the PHP tree in this repository (templates/settings/_accounts.html.twig,
# templates/account/_form_modal.html.twig, templates/account/_fields.html.twig and
# translations/messages.en.yaml), read as source. There is no live PHP session here
# and none is needed: the words and the structure are in the files.
#
# This script only puts a server in front of web/e2e/accounts-parity.mjs: its own
# database (lib-stack.sh, own compose project, own port, removed at the end), the
# bundle built from this checkout, and an owner with two accounts, so the list has
# a primary row and a row that offers Make primary.
#
#   server/scripts/accounts-parity.sh                every section
#   server/scripts/accounts-parity.sh --only list    one section, for one unit of work
#   server/scripts/accounts-parity.sh --keep         leave the stack up, print its port
#
# The assertions and their names live in the node script, so it can also be
# pointed at a server already running with GO_BASE.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

KEEP=0
ONLY_ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --only) ONLY_ARGS=(--only "${2:-}"); shift 2 ;;
    --keep) KEEP=1; shift ;;
    *) printf 'usage: %s [--only SECTION] [--keep]\n' "$0" >&2; exit 2 ;;
  esac
done

PORT="$(stack_free_port)"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
JAR="$(mktemp)"
EMAIL="accounts-parity-owner@plmail.test"
PASSWORD="accounts-parity-password-1"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  if [ "$KEEP" = 0 ]; then
    stack_stop
  else
    printf 'kept: %s (login %s / %s)\n' "$BASE" "$EMAIL" "$PASSWORD"
  fi
  rm -rf "$(dirname "$BIN")" "$JAR"
}
trap cleanup EXIT

if [ ! -d "$ROOT/web/node_modules/playwright" ]; then
  printf 'playwright is missing; run (cd web && npm ci) first\n' >&2
  exit 1
fi

printf '\n== building web/dist ==\n'
(cd "$ROOT/web" && npm run build >/tmp/accounts-parity-build.$$ 2>&1) || {
  cat /tmp/accounts-parity-build.$$
  rm -f /tmp/accounts-parity-build.$$
  printf 'the bundle did not build\n' >&2
  exit 1
}
rm -f /tmp/accounts-parity-build.$$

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
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" >/tmp/accounts-parity-server.$$ 2>&1 &
SERVER_PID=$!

for _ in $(seq 1 200); do
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break
  sleep 0.1
done
if ! curl -sf -o /dev/null "${BASE}/healthz"; then
  printf 'the server did not answer /healthz\n' >&2
  tail -20 /tmp/accounts-parity-server.$$
  rm -f /tmp/accounts-parity-server.$$
  exit 1
fi

# One owner with one account: a host that does not resolve, so the import after
# setup fails at once and the run stays off the network.
setup="{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Accounts\",\"nameLast\":\"Owner\",\"imapHost\":\"mail.invalid.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}"
code="$(curl -s -o /tmp/accounts-parity-setup.$$ -w '%{http_code}' -c "$JAR" -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' -d "$setup")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/accounts-parity-setup.$$)" >&2
  rm -f /tmp/accounts-parity-setup.$$
  exit 1
fi
rm -f /tmp/accounts-parity-setup.$$

# A second account, so the list holds a primary row and one that can be made
# primary. It is added through the app's own route, with the session setup made.
second="{\"label\":\"Second\",\"email\":\"second@example.test\",\"imapHost\":\"imap.second.test\",\"imapPort\":993,\"imapUsername\":\"second@example.test\",\"imapPassword\":\"second-password\",\"smtpHost\":\"smtp.second.test\",\"smtpPort\":587,\"smtpUsername\":\"\",\"smtpPassword\":\"\"}"
code="$(curl -s -o /tmp/accounts-parity-second.$$ -w '%{http_code}' -b "$JAR" -X POST "${BASE}/api/accounts" \
  -H 'Content-Type: application/json' -d "$second")"
if [ "$code" != "200" ]; then
  printf 'the second account answered %s: %s\n' "$code" "$(cat /tmp/accounts-parity-second.$$)" >&2
  rm -f /tmp/accounts-parity-second.$$
  exit 1
fi
rm -f /tmp/accounts-parity-second.$$
printf 'setup: one owner (%s) with two accounts\n' "$EMAIL"

set +e
GO_BASE="$BASE" PARITY_ONLY=all LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" \
  node "$ROOT/web/e2e/accounts-parity.mjs" "${ONLY_ARGS[@]+"${ONLY_ARGS[@]}"}"
STATUS=$?
set -e

printf '\n'
if [ "$STATUS" -ne 0 ]; then
  printf 'PARITY GAP: the screen is missing what the reference has (see the assertions above)\n'
  exit "$STATUS"
fi
printf 'PARITY HOLDS: every assertion above matches the reference\n'
