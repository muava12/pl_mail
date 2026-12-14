#!/usr/bin/env bash
# Browser proof for #165: the sidebar's Starred and Sent rows, the topbar clock,
# and the outgoing password's mask in Settings → Accounts.
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), makes one owner through the app's own /api/auth/setup
# route, adds a second account whose outgoing password is its own, seeds one
# starred Inbox message and one Sent message, and hands the page to
# web/e2e/ui-slice.mjs.
#
# The assertions live in the node script, so it can also be pointed at another
# server with GO_BASE. PLMAIL_WEBROOT names the bundle to serve, which is how the
# same script proves the defects on the old build and the fix on the new one.
#
# Usage: server/scripts/ui-slice-proof.sh [port]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
JAR="$(mktemp)"
EMAIL="ui-slice-owner@plmail.test"
PASSWORD="ui-slice-password-1"
WEBROOT="${PLMAIL_WEBROOT:-$ROOT/web/dist}"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")" "$JAR"
}
trap cleanup EXIT

if [ ! -f "$WEBROOT/index.html" ]; then
  printf 'no bundle at %s; run (cd web && npm run build) first\n' "$WEBROOT" >&2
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

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$WEBROOT" \
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 100); do
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break
  sleep 0.1
done

code="$(curl -s -c "$JAR" -o "$JAR.body" -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"UI\",\"nameLast\":\"Slice\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat "$JAR.body")" >&2
  rm -f "$JAR.body"
  exit 1
fi
rm -f "$JAR.body"

# A second account whose outgoing password is its own. The primary account has
# none of its own, so the two rows answer the two halves of the mask rule.
code="$(curl -s -b "$JAR" -o /dev/null -w '%{http_code}' -X POST "${BASE}/api/accounts" \
  -H 'Content-Type: application/json' \
  -d '{"label":"Work","email":"work@plmail.test","imapHost":"imap.plmail.test","imapPort":993,"imapUsername":"work@plmail.test","imapPassword":"work-imap-secret","smtpHost":"smtp.plmail.test","smtpPort":587,"smtpUsername":"work@plmail.test","smtpPassword":"work-smtp-secret"}')"
if [ "$code" != "200" ]; then
  printf 'the second account answered %s\n' "$code" >&2
  exit 1
fi

ACCOUNT="$(stack_psql "SELECT a.id FROM account a JOIN \"user\" u ON u.id = a.usr_id WHERE u.email = '${EMAIL}' AND a.email = '${EMAIL}'" | tr -d '[:space:]')"
if [ -z "$ACCOUNT" ]; then
  printf 'setup created no account for %s\n' "$EMAIL" >&2
  exit 1
fi

# A Sent folder the account's own folders carry, with the role Mailbox/get answers
# for it (special_use is what the role is read from).
stack_psql "
INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
                     created_at, updated_at, account_id)
VALUES ('Sent', 'Sent', '\Sent', false, false, now(), now(), ${ACCOUNT})" >/dev/null

INBOX="$(stack_psql "SELECT min(id) FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'INBOX'" | tr -d '[:space:]')"
SENT="$(stack_psql "SELECT min(id) FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'Sent'" | tr -d '[:space:]')"
if [ -z "$INBOX" ] || [ -z "$SENT" ]; then
  printf 'the seeding found no Inbox (%s) or Sent (%s) folder\n' "$INBOX" "$SENT" >&2
  exit 1
fi

# One starred Inbox message, one plain one, and one in Sent. starred_at is what
# Email/get answers as the $flagged keyword the starred list reads.
stack_psql "
INSERT INTO message (imap_uid, message_id, subject, from_address, from_name, preview,
                     has_attachments, flags, mailbox_id, received_at, created_at, updated_at,
                     starred_at, cancelled, account_id)
VALUES (1, 'ui-slice-starred@example.test', 'Starred ledger for Q4', 'ada@nordwerk.test', 'Ada Nordwerk',
        'the ledger is attached', false, '[]'::json, ${INBOX}, now(), now(), now(), now(), false, ${ACCOUNT}),
       (2, 'ui-slice-plain@example.test', 'Pallet on Friday', 'bo@hafenkran.test', 'Bo Hafenkran',
        'load before seven', false, '[]'::json, ${INBOX}, now(), now(), now(), NULL, false, ${ACCOUNT}),
       (3, 'ui-slice-sent@example.test', 'Re: Pallet on Friday', '${EMAIL}', 'UI Slice',
        'seven works', false, '[]'::json, ${SENT}, now(), now(), now(), NULL, false, ${ACCOUNT});

INSERT INTO message_location (message_id, mailbox_id)
SELECT m.id, m.mailbox_id FROM message m WHERE m.account_id = ${ACCOUNT};" >/dev/null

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
printf 'seeded %s: one starred Inbox message, one Sent message, and a second account with its own outgoing secret\n' "$EMAIL"

GO_BASE="$BASE" LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" node "$ROOT/web/e2e/ui-slice.mjs"
