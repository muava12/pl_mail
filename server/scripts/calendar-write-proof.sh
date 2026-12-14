#!/usr/bin/env bash
# Browser proof for #119: the calendar's write surface, driven through the page.
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), makes one owner through the app's own /api/auth/setup route,
# and hands the page to web/e2e/calendar-write.mjs. The calendar the editor writes
# on is the one the month route provisions on its first read, so nothing here seeds
# a calendar by hand: if that is broken, this script says so.
#
# The assertions live in the node script, so it can also be pointed at another
# server with GO_BASE. PLMAIL_WEBROOT names the bundle to serve, which is how the
# same script proves a defect on one build and the fix on another.
#
# Usage: server/scripts/calendar-write-proof.sh [port]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
JAR="$(mktemp)"
EMAIL="calendar-owner@plmail.test"
PASSWORD="calendar-password-1"
WEBROOT="${PLMAIL_WEBROOT:-$ROOT/web/dist}"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")" "$JAR"
}
trap cleanup EXIT

if [ ! -f "$WEBROOT/index.html" ]; then
  printf 'no bundle at %s; run (cd web && npm run build) first\n' "$WEBROOT" >&2
  exit 1
fi
if [ ! -d "$ROOT/web/node_modules/playwright" ]; then
  printf 'playwright is missing; run (cd web && npm ci) first\n' "$WEBROOT" >&2
  exit 1
fi

if ! stack_start "$ROOT"; then
  printf 'could not start a database; nothing to prove against\n' >&2
  exit 1
fi
printf 'database: project %s, port %s, %s tables\n' "$STACK_PROJECT" "$STACK_PORT" "$STACK_TABLES"

if ! go build -o "$BIN" ./cmd/plmail; then
  printf 'the binary did not build\n' >&2
  exit 1
fi

APP_KEY="$(head -c 32 /dev/urandom | base64 -w0)"

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$WEBROOT" \
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 100); do
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break
  sleep 0.1
done

code="$(curl -s -c "$JAR" -o "$JAR.body" -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Calendar\",\"nameLast\":\"Owner\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat "$JAR.body")" >&2
  rm -f "$JAR.body"
  exit 1
fi
rm -f "$JAR.body"
printf 'seeded %s: one owner, and the calendar the month route provisions\n' "$EMAIL"

GO_BASE="$BASE" LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" node "$ROOT/web/e2e/calendar-write.mjs"
