#!/usr/bin/env bash
# Prove the Go store works against the frozen schema, on a real Postgres.
#
# Usage: server/scripts/db-check.sh
#
# Starts the disposable database from compose.go-port.yaml, applies
# server/db/schema.sql if it is empty, runs the integration tests, then runs the
# server's own `dbping` against the same database. Exits non-zero on failure.
set -euo pipefail

cd "$(dirname "$0")/../.."

COMPOSE=(docker compose -f compose.go-port.yaml)
DSN="postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
FAILED=0

fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }

wait_for_db() {
  # pg_isready can answer before the server accepts queries; retry a real query.
  for _ in $(seq 1 60); do
    if "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc 'SELECT 1' >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  printf 'database did not accept queries in 60s\n' >&2
  return 1
}

cleanup() { "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true; }
trap cleanup EXIT

printf '== starting db ==\n'
"${COMPOSE[@]}" up -d db
wait_for_db

tables="$("${COMPOSE[@]}" exec -T db psql -U app -d app -tAc \
  "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'" | tr -d '[:space:]')"
if [ "${tables:-0}" -lt 90 ]; then
  printf '== applying frozen schema ==\n'
  "${COMPOSE[@]}" exec -T db psql -U app -d app -v ON_ERROR_STOP=1 -q < server/db/schema.sql > /dev/null
  tables="$("${COMPOSE[@]}" exec -T db psql -U app -d app -tAc \
    "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'" | tr -d '[:space:]')"
fi
if [ "${tables:-0}" -ge 90 ]; then ok "schema present: ${tables} tables"; else fail "schema missing: ${tables} tables"; fi

printf '\n== go integration tests ==\n'
if (cd server && DATABASE_URL="$DSN" go test -tags integration -count=1 ./internal/...); then
  ok "integration tests pass"
else
  fail "store integration tests"
fi

printf '\n== server dbping ==\n'
if (cd server && DATABASE_URL="$DSN" go run ./cmd/plmail dbping); then
  ok "dbping"
else
  fail "dbping"
fi

printf '\n'
if [ "$FAILED" -ne 0 ]; then printf 'DB CHECK FAILED\n'; exit 1; fi
printf 'DB CHECK PASSED\n'
