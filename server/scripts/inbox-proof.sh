#!/usr/bin/env bash
# Proof that the inbox draws the signed-in person's own rows, and nothing from
# the bundle.
#
# Usage: server/scripts/inbox-proof.sh [port]
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), creates one owner through the app's own /api/auth/setup
# route so the browser signs in for real, seeds four messages for that account
# (three in INBOX, one in Archive), starts the real server on the built bundle,
# and hands both phases to web/e2e/inbox.mjs:
#
#   rows   three rows, matching the ids JMAP Email/query answers, archive row
#          excluded, and no fixture text anywhere in the DOM;
#   empty  the same mailbox with its rows removed draws the empty state and no
#          sample rows.
#
# The assertions live in the node script, so it can also be pointed at another
# server with GO_BASE.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
EMAIL="proof-owner@plmail.test"
PASSWORD="proof-password-1"
APP_TOKEN="plmail_inbox_$$"
APP_HASH="$(printf '%s' "$APP_TOKEN" | sha256sum | cut -d' ' -f1)"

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

if ! stack_start "$ROOT"; then
  printf 'could not start a database; nothing to prove against\n' >&2
  exit 1
fi
printf 'database: project %s, port %s, %s tables\n' "$STACK_PROJECT" "$STACK_PORT" "$STACK_TABLES"

if ! go build -o "$BIN" ./cmd/plmail; then
  printf 'the binary did not build\n' >&2
  exit 1
fi

# A key this run generates and throws away: it seals the IMAP password setup
# stores and the session cookie. Not printed, and gone with the container.
APP_KEY="$(head -c 32 /dev/urandom | base64 -w0)"

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$ROOT/web/dist" \
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 100); do
  if curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null; then break; fi
  sleep 0.1
done

# The owner comes from the app's own setup route, so the password hash and the
# session cookie are the ones a browser gets.
code="$(curl -s -o /tmp/inbox-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Proof\",\"nameLast\":\"Owner\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/inbox-setup.$$)" >&2
  rm -f /tmp/inbox-setup.$$
  exit 1
fi
rm -f /tmp/inbox-setup.$$

ACCOUNT="$(stack_psql "SELECT a.id FROM account a JOIN \"user\" u ON u.id = a.usr_id WHERE u.email = '${EMAIL}'" | tr -d '[:space:]')"
if [ -z "$ACCOUNT" ]; then
  printf 'setup created no account for %s\n' "$EMAIL" >&2
  exit 1
fi

# An app password for the JMAP side of the comparison, hashed the way the
# session route checks one.
stack_psql "
INSERT INTO api_token (id, name, token_hash, hint, created_at, updated_at, usr_id)
SELECT 1, 'inbox-proof', '${APP_HASH}', 'inbox', now(), now(), u.id
  FROM \"user\" u WHERE u.email = '${EMAIL}'" >/dev/null

# Four messages: three in INBOX, one in Archive, with subjects unlike the demo
# rows the bundle used to carry. The Archive message is the one the Inbox must
# not draw.
# The setup already made this account's Inbox for it, so its id is the setup's:
# the counters are set here, and only a missing Inbox is created.
INBOX_ID="$(stack_psql "SELECT id FROM mailbox WHERE account_id = ${ACCOUNT} AND upper(name) = 'INBOX' LIMIT 1" | tr -d '[:space:]')"
if [ -n "$INBOX_ID" ]; then
  stack_psql "UPDATE mailbox SET total_messages = 3, unread_messages = 1 WHERE id = ${INBOX_ID}" >/dev/null
else
  stack_psql "INSERT INTO mailbox (id, name, full_path, special_use, total_messages, unread_messages,
                       is_sync_enabled, created_at, updated_at, account_id, is_idle_enabled)
  VALUES (1, 'INBOX', 'INBOX', NULL, 3, 1, true, now(), now(), ${ACCOUNT}, true)" >/dev/null
  INBOX_ID=1
fi

stack_psql "
INSERT INTO mailbox (id, name, full_path, special_use, total_messages, unread_messages,
                     is_sync_enabled, created_at, updated_at, account_id, is_idle_enabled)
VALUES (2, 'Archive', 'Archive', NULL, 1, 0, true, now(), now(), ${ACCOUNT}, true);

INSERT INTO message_thread (id, subject, last_message_at, message_count, unread_count, account_id,
                            threading_method, normalized_subject, attachment_count)
VALUES
  (11, 'Quarterly ledger 2026-04', now() - interval '3 hours', 1, 1, ${ACCOUNT}, 'subject', 'quarterly ledger 2026-04', 1),
  (12, 'Re: Pallet delivery on Friday', now() - interval '2 hours', 1, 1, ${ACCOUNT}, 'subject', 're: pallet delivery on friday', 0),
  (13, 'Invoice 9931 settled', now() - interval '1 hour', 1, 1, ${ACCOUNT}, 'subject', 'invoice 9931 settled', 0),
  (14, 'Old lease copy', now() - interval '30 days', 1, 0, ${ACCOUNT}, 'subject', 'old lease copy', 0);

INSERT INTO message (id, imap_uid, subject, from_address, from_name, to_addresses,
                     created_at, updated_at, received_at, preview, has_attachments, flags,
                     mailbox_id, thread_id, cancelled, account_id)
VALUES
  (1, 1, 'Quarterly ledger 2026-04', 'ada@nordwerk.test', 'Ada Nordwerk',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '3 hours', now(), now() - interval '3 hours',
   'The ledger for the fourth quarter is attached, signed by both partners.',
   true, '[]'::json, ${INBOX_ID}, 11, false, ${ACCOUNT}),
  (2, 2, 'Re: Pallet delivery on Friday', 'bo@hafenkran.test', 'Bo Hafenkran',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '2 hours', now(), now() - interval '2 hours',
   'The pallet fits on the early van if we load it before seven.',
   false, '[]'::json, ${INBOX_ID}, 12, false, ${ACCOUNT}),
  (3, 3, 'Invoice 9931 settled', 'cai@nordwerk.test', 'Cai Nordwerk',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '1 hour', now(), now() - interval '1 hour',
   'Payment arrived this morning; nothing is outstanding.',
   false, '[]'::json, ${INBOX_ID}, 13, false, ${ACCOUNT}),
  (4, 4, 'Old lease copy', 'ada@nordwerk.test', 'Ada Nordwerk',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '30 days', now(), now() - interval '30 days',
   'Filed in the archive for reference.',
   false, '[]'::json, 2, 14, false, ${ACCOUNT});

INSERT INTO message_location (message_id, mailbox_id)
VALUES (1, ${INBOX_ID}), (2, ${INBOX_ID}), (3, ${INBOX_ID}), (4, 2);
" >/dev/null

printf 'seeded %s: three messages in INBOX, one in Archive\n' "$EMAIL"

GO_BASE="$BASE" PHASE=rows LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" \
  JMAP_USER="$EMAIL" JMAP_TOKEN="$APP_TOKEN" \
  node "$ROOT/web/e2e/inbox.mjs"

# The same mailbox with nothing in it, for the empty state. It is this run's own
# throwaway database, so removing the rows costs nobody their mail.
stack_psql "
DELETE FROM message_location WHERE mailbox_id IN (1, 2);
DELETE FROM message WHERE account_id = ${ACCOUNT};
UPDATE mailbox SET total_messages = 0, unread_messages = 0 WHERE account_id = ${ACCOUNT};
" >/dev/null
printf 'removed the seeded rows for the empty-state phase\n'

GO_BASE="$BASE" PHASE=empty LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" \
  node "$ROOT/web/e2e/inbox.mjs"
