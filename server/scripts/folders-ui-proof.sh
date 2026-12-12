#!/usr/bin/env bash
# Browser proof for the folder tree (#88). It starts a database of its own
# (lib-stack.sh: own compose project, own port, removed at the end), makes one
# owner through the app's own /api/auth/setup route so the browser signs in for
# real, seeds two messages in the Inbox, and hands the page to web/e2e/folders.mjs.
#
# The assertions live in the node script, so it can also be pointed at another
# server with GO_BASE.
#
# Usage: server/scripts/folders-ui-proof.sh [port]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
EMAIL="folders-owner@plmail.test"
PASSWORD="folders-password-1"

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

code="$(curl -s -o /tmp/folders-ui-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Folders\",\"nameLast\":\"Owner\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/folders-ui-setup.$$)" >&2
  rm -f /tmp/folders-ui-setup.$$
  exit 1
fi
rm -f /tmp/folders-ui-setup.$$

ACCOUNT="$(stack_psql "SELECT a.id FROM account a JOIN \"user\" u ON u.id = a.usr_id WHERE u.email = '${EMAIL}'" | tr -d '[:space:]')"
if [ -z "$ACCOUNT" ]; then
  printf 'setup created no account for %s\n' "$EMAIL" >&2
  exit 1
fi

# Two messages in the Inbox: one unread, one read. The page starts with no
# folders at all, so the tree's first state is its empty one.
stack_psql "
INSERT INTO message (imap_uid, message_id, subject, from_address, from_name, preview,
                     has_attachments, flags, mailbox_id, received_at, created_at, updated_at,
                     cancelled, account_id)
SELECT 1, 'folders-ui-1@example.test', 'Ledger for Q4', 'ada@nordwerk.test', 'Ada Nordwerk',
       'the ledger is attached', false, '[]'::json, id, now(), now(), now(), false, ${ACCOUNT}
  FROM mailbox WHERE id = (SELECT min(id) FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'INBOX');
INSERT INTO message (imap_uid, message_id, subject, from_address, from_name, preview,
                     has_attachments, flags, mailbox_id, received_at, created_at, updated_at,
                     seen_at, cancelled, account_id)
SELECT 2, 'folders-ui-2@example.test', 'Pallet on Friday', 'bo@hafenkran.test', 'Bo Hafenkran',
       'load before seven', false, '[]'::json, id, now(), now(), now(), now(), false, ${ACCOUNT}
  FROM mailbox WHERE id = (SELECT min(id) FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'INBOX');

INSERT INTO message_location (message_id, mailbox_id)
SELECT m.id, m.mailbox_id FROM message m WHERE m.account_id = ${ACCOUNT};
" >/dev/null

# The counters Mailbox/get answers are the stored ones, so they are written from
# the rows the seed just made.
for mailbox in $(stack_psql "SELECT id FROM mailbox WHERE account_id = ${ACCOUNT}" | tr -d '[:space:]'); do
  stack_psql "
  UPDATE mailbox m SET
    total_messages = (SELECT count(*) FROM message_location l WHERE l.mailbox_id = m.id),
    unread_messages = (SELECT count(*) FROM message_location l JOIN message x ON x.id = l.message_id
                        WHERE l.mailbox_id = m.id AND x.seen_at IS NULL)
   WHERE m.id = ${mailbox}" >/dev/null
done
printf 'seeded %s: two messages in the Inbox, one of them unread\n' "$EMAIL"

GO_BASE="$BASE" LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" node "$ROOT/web/e2e/folders.mjs"
