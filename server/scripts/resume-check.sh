#!/usr/bin/env bash
# Prove the importer resumes across a real process death.
#
# Usage: server/scripts/resume-check.sh
#
# Starts the disposable database, applies the frozen schema, creates a mailbox,
# runs `plmail import` and kills it with SIGKILL in the middle of a page, then
# runs it again. The ledger must show a partial floor after the kill and a clean
# zero after the resume, and every message must be stored.
set -euo pipefail

cd "$(dirname "$0")/../.."

COMPOSE=(docker compose -f compose.go-port.yaml)
DSN="postgres://app:app@127.0.0.1:54329/app?sslmode=disable"
BIN="$(mktemp -d)/plmail"
MESSAGES=20
PAGE=5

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

cleanup() {
  "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$(dirname "$BIN")"
}
trap cleanup EXIT

psql_db() { "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1" | tr -d '[:space:]'; }

printf '== starting db ==\n'
"${COMPOSE[@]}" up -d db
wait_for_db

printf '== applying frozen schema ==\n'
"${COMPOSE[@]}" exec -T db psql -U app -d app -v ON_ERROR_STOP=1 -q < server/db/schema.sql > /dev/null

printf '== creating mailbox ==\n'
"${COMPOSE[@]}" exec -T db psql -U app -d app -q -v ON_ERROR_STOP=1 <<'SQL' > /dev/null
INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
VALUES ('resume@plmail.test', '["ROLE_USER"]'::json, 'x', 'Resume', 'Check', now(), now());
INSERT INTO account (username, auth_type, created_at, updated_at, usr_id, is_primary,
                     graph_delta_links, incoming_protocol)
SELECT 'resume@plmail.test', 'password', now(), now(), id, true, '{}', 'imap'
FROM "user" WHERE email = 'resume@plmail.test';
INSERT INTO mailbox (name, full_path, uid_validity, is_sync_enabled, is_idle_enabled,
                     created_at, updated_at, account_id)
SELECT 'INBOX', 'INBOX', 999, true, true, now(), now(), id FROM account
WHERE username = 'resume@plmail.test';
SQL
MAILBOX="$(psql_db "SELECT id FROM mailbox ORDER BY id DESC LIMIT 1")"
printf 'mailbox %s\n' "$MAILBOX"

printf '\n== first run, killed mid-page ==\n'
(cd server && go build -o "$BIN" ./cmd/plmail)
DATABASE_URL="$DSN" "$BIN" import --mailbox "$MAILBOX" --fake-msgs "$MESSAGES" --page "$PAGE" --sleep 200ms &
RUN_PID=$!
sleep 1.6
kill -9 "$RUN_PID" 2>/dev/null || true
wait "$RUN_PID" 2>/dev/null || true

FLOOR_AFTER_KILL="$(psql_db "SELECT COALESCE(import_floor_uid,0) FROM mailbox WHERE id = $MAILBOX")"
TOTAL_AFTER_KILL="$(psql_db "SELECT COALESCE(import_total,0) FROM mailbox WHERE id = $MAILBOX")"
printf 'after kill: floor=%s total=%s\n' "$FLOOR_AFTER_KILL" "$TOTAL_AFTER_KILL"
if [ "$FLOOR_AFTER_KILL" -le 0 ] || [ "$FLOOR_AFTER_KILL" -ge "$MESSAGES" ]; then
  printf 'FAIL: the kill did not land mid-import (floor %s of %s)\n' "$FLOOR_AFTER_KILL" "$MESSAGES" >&2
  exit 1
fi
printf 'ok: kill landed mid-import\n'

printf '\n== second run, resume ==\n'
DATABASE_URL="$DSN" "$BIN" import --mailbox "$MAILBOX" --fake-msgs "$MESSAGES" --page "$PAGE" | tail -2

FLOOR_FINAL="$(psql_db "SELECT COALESCE(import_floor_uid,0) FROM mailbox WHERE id = $MAILBOX")"
LAST_SEEN="$(psql_db "SELECT COALESCE(last_seen_uid,0) FROM mailbox WHERE id = $MAILBOX")"
if [ "$FLOOR_FINAL" != "0" ]; then
  printf 'FAIL: floor after resume = %s, want 0\n' "$FLOOR_FINAL" >&2
  exit 1
fi
if [ "$LAST_SEEN" != "$MESSAGES" ]; then
  printf 'FAIL: last_seen_uid = %s, want %s (the mailbox top the import proved stored)\n' "$LAST_SEEN" "$MESSAGES" >&2
  exit 1
fi
printf 'ok: floor 0, last_seen_uid=%s\n' "$LAST_SEEN"
printf '\nRESUME CHECK PASSED\n'
