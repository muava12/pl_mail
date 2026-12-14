#!/usr/bin/env bash
# Prove the Go store works against the frozen schema, on a real Postgres.
#
# Usage: server/scripts/db-check.sh
#
# Starts a database that belongs to this run (lib-stack.sh: own compose project,
# own port), runs the integration tests against it, then runs the server's own
# `dbping` against the same database, then removes only what this run created.
# The shared playground stack on 54329 is never touched. Exits non-zero on failure.
set -euo pipefail

cd "$(dirname "$0")/../.."
ROOT="$(pwd)"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

FAILED=0

fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }

trap stack_stop EXIT

printf '== starting db ==\n'
stack_start "$ROOT"
printf '   compose project %s on port %s\n' "$STACK_PROJECT" "$STACK_PORT"
if [ "${STACK_TABLES:-0}" -ge 90 ]; then ok "schema present: ${STACK_TABLES} tables"; else fail "schema missing: ${STACK_TABLES:-0} tables"; fi

printf '\n== go integration tests ==\n'
# ./... and not ./internal/...: cmd/plmail holds the end-to-end suites, and the
# one command that runs the SQL suites must run all of them (#178).
if (cd server && DATABASE_URL="$STACK_DSN" go test -tags integration -count=1 ./...); then
  ok "integration tests pass"
else
  fail "store integration tests"
fi

printf '\n== server dbping ==\n'
if (cd server && DATABASE_URL="$STACK_DSN" go run ./cmd/plmail dbping); then
  ok "dbping"
else
  fail "dbping"
fi

printf '\n'
if [ "$FAILED" -ne 0 ]; then
  printf 'DB CHECK FAILED\n'
  exit 1
fi
printf 'DB CHECK PASSED\n'
