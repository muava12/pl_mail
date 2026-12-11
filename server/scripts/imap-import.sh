#!/usr/bin/env bash
# Import one real IMAP mailbox into the frozen schema, then prove it landed.
#
# Credentials come from the environment only: IMAP_HOST, IMAP_PORT, IMAP_USER,
# IMAP_PASSWORD. Nothing is echoed, and the password never reaches a file.
#
# Usage: IMAP_HOST=... IMAP_USER=... IMAP_PASSWORD=... server/scripts/imap-import.sh
set -euo pipefail
cd "$(dirname "$0")/../.."

COMPOSE=(docker compose -f compose.go-port.yaml)
: "${IMAP_HOST:?set IMAP_HOST}"
: "${IMAP_USER:?set IMAP_USER}"
: "${IMAP_PASSWORD:?set IMAP_PASSWORD}"
IMAP_PORT="${IMAP_PORT:-993}"
IMAP_MAILBOX="${IMAP_MAILBOX:-INBOX}"
DSN="postgres://app:app@127.0.0.1:54329/app?sslmode=disable"

q() { "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1" | tr -d '[:space:]'; }

"${COMPOSE[@]}" up -d db >/dev/null
for _ in $(seq 1 60); do "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc 'SELECT 1' >/dev/null 2>&1 && break; sleep 1; done
[ "$(q "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'")" -ge 90 ] || \
  "${COMPOSE[@]}" exec -T db psql -U app -d app -v ON_ERROR_STOP=1 -q < server/db/schema.sql >/dev/null

# One account and one mailbox row for the address being imported. Idempotent.
"${COMPOSE[@]}" exec -T db psql -U app -d app -q -v ON_ERROR_STOP=1 -v user="${IMAP_USER}" <<'SQL' >/dev/null
INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
SELECT :'user', '["ROLE_USER"]'::json, 'x', 'Imap', 'Import', now(), now()
WHERE NOT EXISTS (SELECT 1 FROM "user" WHERE email = :'user');
INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
                     graph_delta_links, incoming_protocol, imap_host, imap_port)
SELECT :'user', :'user', 'password', now(), now(), u.id, true, '{}', 'imap', :'user', 993
FROM "user" u WHERE u.email = :'user'
  AND NOT EXISTS (SELECT 1 FROM account WHERE email = :'user');
INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
SELECT 'INBOX', 'INBOX', true, true, now(), now(), a.id FROM account a
WHERE a.email = :'user' AND NOT EXISTS (SELECT 1 FROM mailbox m WHERE m.account_id = a.id);
SQL

MAILBOX_ID="$(q "SELECT m.id FROM mailbox m JOIN account a ON a.id=m.account_id WHERE a.email='${IMAP_USER}' ORDER BY m.id LIMIT 1")"
echo "mailbox row: ${MAILBOX_ID}"

echo "== importing ${IMAP_MAILBOX} from ${IMAP_HOST}:${IMAP_PORT} as ${IMAP_USER} =="
(cd server && DATABASE_URL="$DSN" IMAP_HOST="$IMAP_HOST" IMAP_PORT="$IMAP_PORT" IMAP_USER="$IMAP_USER" \
  IMAP_PASSWORD="$IMAP_PASSWORD" IMAP_MAILBOX="$IMAP_MAILBOX" \
  go run ./cmd/plmail imap-import -mailbox-id "$MAILBOX_ID" -mailbox "$IMAP_MAILBOX") 2>&1 | tail -3

echo "== what landed =="
q "SELECT count(*) FROM message WHERE mailbox_id = ${MAILBOX_ID}"
q "SELECT COALESCE(last_seen_uid,0) FROM mailbox WHERE id = ${MAILBOX_ID}"
q "SELECT count(*) FROM message WHERE mailbox_id = ${MAILBOX_ID} AND search_vector IS NOT NULL"
