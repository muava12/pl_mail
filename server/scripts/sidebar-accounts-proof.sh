#!/usr/bin/env bash
# Browser proof for the sidebar's ACCOUNTS section (#246). It starts a database of
# its own (lib-stack.sh: own compose project, own port, removed at the end), makes
# one owner through the app's own /api/auth/setup route so the browser signs in for
# real, adds a second account to that person, and hands the page to
# web/e2e/sidebar-accounts.mjs.
#
# The reference is templates/_partials/_account_list.html.twig: one row per account,
# the name opens that account, a chevron opens its folders, and the URL says which
# account the page is on.
#
# The assertions live in the node script, so it can also be pointed at another
# server with GO_BASE.
#
# Usage: server/scripts/sidebar-accounts-proof.sh [port]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
EMAIL="sidebar-owner@plmail.test"
PASSWORD="sidebar-password-1"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")" /tmp/sidebar-accounts-setup.$$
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

code="$(curl -s -o /tmp/sidebar-accounts-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Sidebar\",\"nameLast\":\"Owner\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/sidebar-accounts-setup.$$)" >&2
  exit 1
fi

USER_ID="$(stack_psql "SELECT id FROM \"user\" WHERE email = '${EMAIL}'" | tr -d '[:space:]')"
if [ -z "$USER_ID" ]; then
  printf 'setup created no user for %s\n' "$EMAIL" >&2
  exit 1
fi

# The first account is the one setup made; it gets the name the sidebar draws and
# the first colour of the palette.
stack_psql "UPDATE account SET name = 'Sidebar Owner' WHERE usr_id = ${USER_ID}" >/dev/null

# The second account, written the way the app writes one (store.InsertAccount): the
# same columns, the same defaults, one more sort_order and no primary flag. Nothing
# in this proof reaches an IMAP server, so the host is a name that never answers.
stack_psql "
INSERT INTO account (name, email, username, auth_type, password,
                     imap_host, imap_port, imap_encryption,
                     smtp_host, smtp_port, smtp_encryption, smtp_username, smtp_password,
                     created_at, updated_at, usr_id, is_primary, graph_delta_links,
                     incoming_protocol, sort_order, color_index, settings,
                     mail_enabled, send_enabled, calendar_enabled, contacts_enabled, tasks_enabled)
VALUES ('Sidebar Work', 'sidebar-work@plmail.test', 'sidebar-work@plmail.test', 'password', NULL,
        'imap.plmail.test', 993, 'ssl',
        'smtp.plmail.test', 465, 'ssl', 'sidebar-work@plmail.test', NULL,
        now(), now(), ${USER_ID}, false, '{}'::json,
        'imap', (SELECT COALESCE(MAX(sort_order), 0) + 1 FROM account WHERE usr_id = ${USER_ID}), 3, '{}'::jsonb,
        true, true, true, true, false)
" >/dev/null

WORK_ID="$(stack_psql "SELECT id FROM account WHERE usr_id = ${USER_ID} AND name = 'Sidebar Work'" | tr -d '[:space:]')"
if [ -z "$WORK_ID" ]; then
  printf 'the second account was not written\n' >&2
  exit 1
fi

# A mailbox of its own on the second account, so the chevron has a list to open and
# the two accounts cannot be told apart by an empty one.
stack_psql "
INSERT INTO mailbox (name, full_path, special_use, account_id, created_at, updated_at,
                     total_messages, unread_messages, is_sync_enabled, is_idle_enabled)
VALUES ('Archive', 'Archive', NULL, ${WORK_ID}, now(), now(), 0, 0, false, false)
" >/dev/null

printf 'seeded %s: two accounts, %s (primary) and %s\n' "$EMAIL" "$USER_ID" "$WORK_ID"

GO_BASE="$BASE" LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" node "$ROOT/web/e2e/sidebar-accounts.mjs"
