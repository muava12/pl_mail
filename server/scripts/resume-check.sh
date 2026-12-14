#!/usr/bin/env bash
# Prove the importer resumes across a real process death.
#
# Usage: server/scripts/resume-check.sh
#
# Starts a database that belongs to this run (lib-stack.sh: own compose project,
# own port and its own schema), creates a mailbox, runs `plmail import` and
# kills it with SIGKILL in the middle of a page, then runs it again. The ledger
# must show a partial floor after the kill and a clean zero after the resume,
# and every message must be stored. The shared playground stack on 54329 is
# never touched (#55, #66).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

BIN="$(mktemp -d)/plmail"
MESSAGES=20
PAGE=5

cleanup() {
  stack_stop
  rm -rf "$(dirname "$BIN")"
}
trap cleanup EXIT

psql_db() { "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1" | tr -d '[:space:]'; }

printf '== starting db ==\n'
stack_start "$ROOT"
DSN="$STACK_DSN"
printf '   compose project %s on port %s, %s tables\n' "$STACK_PROJECT" "$STACK_PORT" "${STACK_TABLES:-0}"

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
