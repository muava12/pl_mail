#!/usr/bin/env bash
# Diagnostic for the move slice: do the rows move, and does something put them back?
set -euo pipefail
cd "$(dirname "$0")/../.."
COMPOSE=(docker compose -f compose.go-port.yaml)
PORT=18204
BASE="http://127.0.0.1:${PORT}"
TOKEN="plmail_moveprobe"
HASH="$(printf '%s' "$TOKEN" | sha256sum | cut -d' ' -f1)"
BIN="$(mktemp -d)/plmail"
q() { "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1"; }
cleanup() { [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true; "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true; rm -rf "$(dirname "$BIN")"; }
trap cleanup EXIT

"${COMPOSE[@]}" up -d db >/dev/null
for _ in $(seq 1 60); do "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc 'SELECT 1' >/dev/null 2>&1 && break; sleep 1; done
[ "$(q "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'")" -ge 90 ] || \
  "${COMPOSE[@]}" exec -T db psql -U app -d app -v ON_ERROR_STOP=1 -q < server/db/schema.sql >/dev/null

"${COMPOSE[@]}" exec -T db psql -U app -d app -q -v ON_ERROR_STOP=1 <<SQL >/dev/null
INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
VALUES ('probe@plmail.test', '["ROLE_USER"]'::json, 'x', 'P', 'Q', now(), now());
INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary, graph_delta_links, incoming_protocol)
SELECT 'probe@plmail.test', 'probe@plmail.test', 'password', now(), now(), id, true, '{}', 'imap' FROM "user" WHERE email='probe@plmail.test';
INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
SELECT 'probe', '${HASH}', 'probe', now(), now(), id FROM "user" WHERE email='probe@plmail.test';
INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
SELECT 'INBOX', 'INBOX', true, true, now(), now(), id FROM account WHERE email='probe@plmail.test';
INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
SELECT 'Archive', 'Archive', true, true, now(), now(), id FROM account WHERE email='probe@plmail.test';
INSERT INTO message (mailbox_id, account_id, imap_uid, message_id, subject, body_text, size, rfc822_size,
                     has_attachments, received_at, flags, cancelled, created_at, updated_at)
SELECT m.id, a.id, 1, 'probe-1@test', 'Probe', 'body', 4, 4, false, now(), '[]'::json, false, now(), now()
FROM mailbox m JOIN account a ON a.id=m.account_id WHERE a.email='probe@plmail.test' AND m.name='INBOX';
INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
SELECT m.mailbox_id, m.imap_uid, m.id, '[]'::json FROM message m WHERE m.message_id='probe-1@test';
SQL

(cd server && go build -o "$BIN" ./cmd/plmail)
DATABASE_URL="postgres://app:app@127.0.0.1:54329/app?sslmode=disable" PLMAIL_ADDR="127.0.0.1:${PORT}" \
  PLMAIL_WEBROOT="$(cd web/dist && pwd)" "$BIN" >/tmp/move-probe-server.log 2>&1 &
SERVER_PID=$!
for _ in $(seq 1 50); do curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break; sleep 0.2; done

echo "== before =="
q "SELECT mailbox_id, COALESCE(imap_uid,-1), message_id FROM message_location ORDER BY mailbox_id"
echo "== message row =="
q "SELECT id, mailbox_id, imap_uid FROM message"

echo "== moving to mailbox 2 =="
curl -s -u "probe@plmail.test:${TOKEN}" -H 'Content-Type: application/json' \
  -d '{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"1","update":{"1":{"mailboxIds":{"2":true}}}},"v1"]]}' \
  "${BASE}/jmap/api/" | head -c 300
echo
echo "== after =="
q "SELECT mailbox_id, COALESCE(imap_uid,-1), message_id FROM message_location ORDER BY mailbox_id"
echo "== triggers on message_location =="
q "SELECT tgname FROM pg_trigger WHERE tgrelid='message_location'::regclass AND NOT tgisinternal"
echo "== counters as written by the move =="
q "SELECT id, name, total_messages, unread_messages FROM mailbox ORDER BY id"
echo "== manual recompute =="
"${COMPOSE[@]}" exec -T db psql -U app -d app -q -v ON_ERROR_STOP=1 <<'SQL' >/dev/null
UPDATE mailbox m SET
  total_messages = (SELECT count(DISTINCT l.message_id) FROM message_location l
                    JOIN message x ON x.id = l.message_id
                    WHERE l.mailbox_id = m.id AND x.vanished_at IS NULL),
  unread_messages = (SELECT count(DISTINCT l.message_id) FROM message_location l
                     JOIN message x ON x.id = l.message_id
                     WHERE l.mailbox_id = m.id AND x.vanished_at IS NULL AND x.seen_at IS NULL);
SQL
q "SELECT id, name, total_messages, unread_messages FROM mailbox ORDER BY id"
echo "== server log =="
grep -E 'move:' /tmp/move-probe-server.log || echo "(no move log)"
echo "== what the join sees =="
q "SELECT l.mailbox_id, l.message_id, x.id IS NOT NULL AS joins, x.vanished_at IS NULL AS live FROM message_location l LEFT JOIN message x ON x.id = l.message_id ORDER BY l.mailbox_id"
