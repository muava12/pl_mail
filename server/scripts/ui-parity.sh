#!/usr/bin/env bash
# Both stacks, then the UI parity suite: the PHP reference and the Go port side
# by side, screen by screen, with a report that says what differs.
#
#   server/scripts/ui-parity.sh                     every screen, both viewports
#   server/scripts/ui-parity.sh --screen inbox      one screen
#   server/scripts/ui-parity.sh --keep              leave the stacks running
#
# ── Why a script and not two commands in the docs ───────────────────────────
# The comparison needs four things at once: a Postgres with the frozen DDL, the
# Go server on the built bundle, the PHP reference stack with an account of its
# own, and a signed-in browser session for each. Each piece has its own failure
# mode, and web/e2e/parity.mjs used to report a screenshot of a login form as a
# parity number when one of them was missing. This is them in one place.
#
# ── Why the ports are random and the projects are new ────────────────────────
# Another session keeps its own stacks in this repository (the shared playground
# on 54329, a reference stack on 18443). A run that reused either would compare
# against somebody else's data, or take its port. lib-stack.sh refuses the shared
# project name for that reason; the PHP stack gets the same treatment here.
#
# ── What it leaves behind ───────────────────────────────────────────────────
# docs/port/ui-parity.md (the report, committed) and docs/port/shots/ui/ (the
# image pairs, git-ignored). Both go, and the stacks go with them, unless --keep
# was given.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

KEEP=0
SCREEN_ARGS=()
while [ $# -gt 0 ]; do
  case "$1" in
    --keep) KEEP=1; shift ;;
    --screen) SCREEN_ARGS=(--screen "${2:-}"); shift 2 ;;
    *) printf 'usage: %s [--screen NAME] [--keep]\n' "$0" >&2; exit 2 ;;
  esac
done

PHP_PROJECT="plmail-ui-parity-php-$$-$(date +%s)"

cleanup() {
  [ -n "${GO_PID:-}" ] && kill "$GO_PID" 2>/dev/null || true
  [ -n "${GO_PID:-}" ] && wait "$GO_PID" 2>/dev/null || true
  if [ "$KEEP" = 0 ]; then
    stack_stop
    docker compose -p "$PHP_PROJECT" -f "$ROOT/compose.yaml" down -v --remove-orphans >/dev/null 2>&1 || true
  else
    printf 'kept: Go %s, PHP %s\n' "${GO_BASE:-}" "${PHP_BASE:-}"
  fi
}
trap cleanup EXIT

if [ ! -f "$ROOT/web/dist/index.html" ]; then
  printf 'web/dist is missing; run (cd web && npm run build) first\n' >&2
  exit 1
fi
if [ ! -d "$ROOT/web/node_modules" ]; then
  printf 'web/node_modules is missing; run (cd web && npm install) first\n' >&2
  exit 1
fi

# ── The Go side: its own database, its own port, on the built bundle ────────
if ! stack_start "$ROOT"; then
  printf 'could not start the Go database\n' >&2
  exit 1
fi
GO_PORT="$(stack_free_port)"
GO_BASE="http://127.0.0.1:${GO_PORT}"
GO_BIN="$(mktemp -d)/plmail"
GO_KEY="$(openssl rand -base64 32)"

if ! (cd "$ROOT/server" && go build -o "$GO_BIN" ./cmd/plmail); then
  printf 'the Go server did not build\n' >&2
  exit 1
fi
DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${GO_PORT}" \
  PLMAIL_WEBROOT="$ROOT/web/dist" APP_ENCRYPTION_KEY="$GO_KEY" \
  "$GO_BIN" >"${TMPDIR:-/tmp}/ui-parity-go.log" 2>&1 &
GO_PID=$!
for _ in $(seq 1 60); do
  if curl -sf -o /dev/null "$GO_BASE/"; then break; fi
  sleep 1
done

# ── The PHP side: the reference, on a database nobody has used yet ──────────
# Three ports, not two: compose.yaml publishes 443 for TCP and for the HTTP/3
# listener, and a run that names only HTTPS_PORT leaves the UDP one on 443, where
# it collides with whatever else is on the host.
HTTP_PORT="$(stack_free_port)"
HTTPS_PORT="$(stack_free_port)"
HTTP3_PORT="$(stack_free_port)"
PHP_BASE="https://127.0.0.1:${HTTPS_PORT}"
if ! HTTP_PORT="$HTTP_PORT" HTTPS_PORT="$HTTPS_PORT" HTTP3_PORT="$HTTP3_PORT" \
  APP_SECRET="ui-parity-$(date +%s)" APP_ENCRYPTION_KEY="$(openssl rand -base64 32)" \
  docker compose -p "$PHP_PROJECT" -f "$ROOT/compose.yaml" up -d --wait database secrets-init php; then
  printf 'could not start the PHP reference stack\n' >&2
  exit 1
fi

# ── Wait for the reference to answer at all ────────────────────────────────
# A new database means the stack starts on /install, and the first admin created
# by seed-php.mjs is what ends the install; it then restarts the container. So the
# wait here is only for the socket and the certificate, and the wait after the
# install is seed-php's own.
for _ in $(seq 1 90); do
  if [ "$(curl -sk -o /dev/null -w '%{http_code}' --max-time 5 "$PHP_BASE/" || true)" != "000" ]; then
    break
  fi
  sleep 2
done

# ── Sign both sides in, then compare ───────────────────────────────────────
cd "$ROOT/web"
PHP_BASE="$PHP_BASE" node e2e/seed-php.mjs
GO_BASE="$GO_BASE" node e2e/seed-go.mjs
PHP_BASE="$PHP_BASE" GO_BASE="$GO_BASE" node e2e/ui-parity.mjs "${SCREEN_ARGS[@]+"${SCREEN_ARGS[@]}"}"

printf '\nreport: %s\n' "$ROOT/docs/port/ui-parity.md"
