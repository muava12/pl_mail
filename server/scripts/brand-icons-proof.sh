#!/usr/bin/env bash
# Browser proof for the shell's icons and manifest (#149).
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), builds the server, and hands the page to
# web/e2e/brand-icons.mjs. No user and no mail are seeded: the icons and the
# manifest are the same for everybody, and the shell draws its <head> before it
# knows who is reading.
#
# The assertions live in the node script, so it can also be pointed at another
# server with GO_BASE.
#
# Usage: server/scripts/brand-icons-proof.sh [port]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")"
}
trap cleanup EXIT

if [ ! -f "$ROOT/web/dist/index.html" ]; then
  printf 'web/dist is missing; run (cd web && npm run build) first\n' >&2
  exit 1
fi
if [ ! -d "$ROOT/web/node_modules/playwright" ]; then
  printf 'playwright is missing; run (cd web && npm ci) first\n' >&2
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
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break
  sleep 0.1
done

GO_BASE="$BASE" node "$ROOT/web/e2e/brand-icons.mjs"
