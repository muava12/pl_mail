#!/usr/bin/env bash
# Proof that the form-label convention holds on the page (#210): a required field
# carries no asterisk, and every optional one says "optional".
#
# Usage: server/scripts/form-labels-proof.sh [port]
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), creates one owner through the app's own /api/auth/setup
# route so the browser signs in for real, starts the real server on the built
# bundle, and hands the page to web/e2e/form-labels.mjs.
#
# The check that reads the source (web/src/ui/formLabels.test.mjs) proves which
# field is meant to be optional. This script proves what the browser is actually
# given: the marker's word, its case, its size, and the absence of the asterisk.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
EMAIL="form-labels-owner@plmail.test"
PASSWORD="form-labels-password-1"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -f /tmp/form-labels-setup.$$
  rm -rf "$(dirname "$BIN")"
}
trap cleanup EXIT

if [ ! -f "$ROOT/web/dist/index.html" ]; then
  printf 'web/dist is missing; run (cd web && npm run build) first\n' >&2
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

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$ROOT/web/dist" \
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 100); do
  if curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null; then break; fi
  sleep 0.1
done

code="$(curl -s -o /tmp/form-labels-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Form\",\"nameLast\":\"Labels\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/form-labels-setup.$$)" >&2
  exit 1
fi

printf 'seeded %s; handing the page to the browser\n' "$EMAIL"

GO_BASE="$BASE" LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" \
  node "$ROOT/web/e2e/form-labels.mjs"
