#!/usr/bin/env bash
# Proof for the folder slice (#88): create, rename and delete over JMAP and over
# the browser routes, the tree with the counters the mailbox rows store, and one
# message filed into a nested folder.
#
# Usage: server/scripts/folders-proof.sh [port]
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), creates one owner through the app's own /api/auth/setup
# route so the cookie is a real session, seeds two messages in INBOX, and drives
# the routes the shell calls. Nothing here touches the shared playground stack.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
JAR="$(mktemp)"
EMAIL="folders-owner@plmail.test"
PASSWORD="folders-password-1"
APP_TOKEN="plmail_folders_$$"
APP_HASH="$(printf '%s' "$APP_TOKEN" | sha256sum | cut -d' ' -f1)"
FAILED=0

step() { printf '\n== %s ==\n' "$1"; }
fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }
check() { if [ "$1" = "1" ]; then ok "$2"; else fail "$2"; fi; }

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")" "$JAR"
}
trap cleanup EXIT

# field reads one key out of a JSON body on stdin.
field() {
  python3 -c 'import json,sys
body = json.load(sys.stdin)
value = body
for part in sys.argv[1].split("."):
    if isinstance(value, list):
        value = value[int(part)]
    else:
        value = value.get(part) if isinstance(value, dict) else None
    if value is None:
        break
print("" if value is None else value)' "$1"
}

# folderID is the id of the folder with one name, read from the tree the shell
# draws. "0" means it is not there.
folderID() {
  curl -s -b "$JAR" "${BASE}/api/mail/folders" | python3 -c 'import json,sys
name = sys.argv[1]
body = json.load(sys.stdin)
for folder in body.get("folders", []):
    if folder.get("name") == name:
        print(folder.get("id"))
        break
else:
    print(0)' "$1"
}

# folderField reads one property of one folder from the tree.
folderField() {
  curl -s -b "$JAR" "${BASE}/api/mail/folders" | python3 -c 'import json,sys
name, key = sys.argv[1], sys.argv[2]
body = json.load(sys.stdin)
for folder in body.get("folders", []):
    if folder.get("name") == name:
        print(folder.get(key))
        break
else:
    print("")' "$1" "$2"
}

# call posts a JSON body with the session cookie and prints "<code>\n<body>".
call() {
  local method="$1" path="$2" body="${3:-}"
  if [ -n "$body" ]; then
    curl -s -b "$JAR" -X "$method" -H 'Content-Type: application/json' -d "$body" -w '\n%{http_code}' "${BASE}${path}"
  else
    curl -s -b "$JAR" -X "$method" -H 'Content-Type: application/json' -w '\n%{http_code}' "${BASE}${path}"
  fi
}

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

# A key this run generates and throws away: it seals the session cookie.
APP_KEY="$(head -c 32 /dev/urandom | base64 -w0)"

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$ROOT/web/dist" \
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 100); do
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break
  sleep 0.1
done

step "the owner and its mailbox"
code="$(curl -s -c "$JAR" -o /tmp/folders-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Folders\",\"nameLast\":\"Owner\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/folders-setup.$$)" >&2
  rm -f /tmp/folders-setup.$$
  exit 1
fi
rm -f /tmp/folders-setup.$$
ok "POST /api/auth/setup -> 200, session cookie stored"

ACCOUNT="$(stack_psql "SELECT a.id FROM account a JOIN \"user\" u ON u.id = a.usr_id WHERE u.email = '${EMAIL}'" | tr -d '[:space:]')"
if [ -z "$ACCOUNT" ]; then
  printf 'setup created no account for %s\n' "$EMAIL" >&2
  exit 1
fi

# An app password, so the JMAP surface is driven too, and two messages the
# folders can be counted from. The stored counters are the ones Mailbox/get
# answers, so they are written here the way the sync writes them.
stack_psql "
INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
SELECT 'folders-proof', '${APP_HASH}', 'folders', now(), now(), u.id
  FROM \"user\" u WHERE u.email = '${EMAIL}';

UPDATE mailbox SET total_messages = 2, unread_messages = 1, special_use = '\Inbox'
 WHERE id = (SELECT min(id) FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'INBOX');

INSERT INTO message (imap_uid, message_id, subject, from_address, from_name, preview,
                     has_attachments, flags, mailbox_id, received_at, created_at, updated_at,
                     cancelled, account_id)
SELECT 1, 'folders-1@example.test', 'Ledger for Q4', 'ada@nordwerk.test', 'Ada Nordwerk',
       'the ledger is attached', false, '[]'::json, id, now(), now(), now(), false, ${ACCOUNT}
  FROM mailbox WHERE id = (SELECT min(id) FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'INBOX');
INSERT INTO message (imap_uid, message_id, subject, from_address, from_name, preview,
                     has_attachments, flags, mailbox_id, received_at, created_at, updated_at,
                     seen_at, cancelled, account_id)
SELECT 2, 'folders-2@example.test', 'Pallet on Friday', 'bo@hafenkran.test', 'Bo Hafenkran',
       'load before seven', false, '[]'::json, id, now(), now(), now(), now(), false, ${ACCOUNT}
  FROM mailbox WHERE id = (SELECT min(id) FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'INBOX');

INSERT INTO message_location (message_id, mailbox_id)
SELECT m.id, m.mailbox_id FROM message m WHERE m.account_id = ${ACCOUNT};
" >/dev/null
ok "seeded an app password and two messages in INBOX"

step "create, and the tree with its counters"
body="$(call POST /api/mail/folders '{"name":"Work"}')"
code="$(printf '%s' "$body" | tail -1)"
check "$([ "$code" = "201" ] && echo 1 || echo 0)" "POST /api/mail/folders {name:Work} -> ${code}, want 201"

WORK="$(folderID Work)"
check "$([ "$WORK" != "0" ] && echo 1 || echo 0)" "the tree lists Work (id ${WORK})"

body="$(call POST /api/mail/folders "{\"name\":\"Invoices\",\"parentId\":\"${WORK}\"}")"
code="$(printf '%s' "$body" | tail -1)"
check "$([ "$code" = "201" ] && echo 1 || echo 0)" "POST a nested folder -> ${code}, want 201"
INVOICES="$(folderID Invoices)"
check "$([ "$INVOICES" != "0" ] && echo 1 || echo 0)" "the tree lists Invoices (id ${INVOICES})"

parent="$(folderField Invoices parentId)"
check "$([ "$parent" = "$WORK" ] && echo 1 || echo 0)" "Invoices hangs under Work (parentId ${parent}, want ${WORK})"
printf '   tree: %s\n' "$(curl -s -b "$JAR" "${BASE}/api/mail/folders")"
check "$([ "$(folderField INBOX total)" = "2" ] && echo 1 || echo 0)" "INBOX total is the 2 messages it holds"
check "$([ "$(folderField INBOX unread)" = "1" ] && echo 1 || echo 0)" "INBOX unread count is the stored 1"
check "$([ "$(folderField Work unread)" = "0" ] && echo 1 || echo 0)" "a new folder counts 0 unread"

step "a message into the nested folder"
MESSAGE="$(stack_psql "SELECT id FROM message WHERE account_id = ${ACCOUNT} AND message_id = 'folders-1@example.test' ORDER BY id LIMIT 1" | tr -d '[:space:]')"
printf '   message id %s\n' "$MESSAGE"
body="$(call POST /api/mail/move "{\"emailId\":\"${MESSAGE}\",\"mailboxId\":\"${INVOICES}\"}")"
code="$(printf '%s' "$body" | tail -1)"
check "$([ "$code" = "200" ] && echo 1 || echo 0)" "POST /api/mail/move into Invoices -> ${code}, want 200"

listed="$(curl -s -b "$JAR" "${BASE}/api/mail/list?mailbox=${INVOICES}" | python3 -c 'import json,sys
body = json.load(sys.stdin)
print(",".join(row["subject"] for row in body.get("emails", [])))')"
check "$([ "$listed" = "Ledger for Q4" ] && echo 1 || echo 0)" "the nested folder lists the moved message (${listed})"

check "$([ "$(folderField Invoices unread)" = "1" ] && echo 1 || echo 0)" "Invoices now counts the unread message"
check "$([ "$(folderField INBOX unread)" = "0" ] && echo 1 || echo 0)" "INBOX no longer counts it"

step "rename"
body="$(call PUT "/api/mail/folders/${WORK}" '{"name":"Job"}')"
code="$(printf '%s' "$body" | tail -1)"
check "$([ "$code" = "200" ] && echo 1 || echo 0)" "PUT rename Work -> Job -> ${code}, want 200"
check "$([ "$(folderID Job)" = "$WORK" ] && echo 1 || echo 0)" "the tree lists Job under the same id"
check "$([ "$(folderID Work)" = "0" ] && echo 1 || echo 0)" "Work is gone from the tree"
check "$([ "$(folderField Invoices parentId)" = "$WORK" ] && echo 1 || echo 0)" "the child followed the rename"

step "delete, refused while it holds a message"
body="$(call DELETE "/api/mail/folders/${INVOICES}")"
code="$(printf '%s' "$body" | tail -1)"
sentence="$(printf '%s' "$body" | head -n -1)"
check "$([ "$code" = "409" ] && echo 1 || echo 0)" "DELETE a folder with a message -> ${code}, want 409"
printf '   refusal: %s\n' "$sentence"
check "$([ "$(folderID Invoices)" = "$INVOICES" ] && echo 1 || echo 0)" "the folder is still there after the refusal"

step "delete, emptying it explicitly"
body="$(call DELETE "/api/mail/folders/${INVOICES}?empty=1")"
code="$(printf '%s' "$body" | tail -1)"
check "$([ "$code" = "200" ] && echo 1 || echo 0)" "DELETE ?empty=1 -> ${code}, want 200"
check "$([ "$(folderID Invoices)" = "0" ] && echo 1 || echo 0)" "Invoices is gone from the tree"
left="$(stack_psql "SELECT count(*) FROM message WHERE account_id = ${ACCOUNT} AND message_id = 'folders-1@example.test'" | tr -d '[:space:]')"
check "$([ "$left" = "0" ] && echo 1 || echo 0)" "the message went with the emptying"

step "Mailbox/set on the JMAP surface"
jmap="$(curl -s -u "${EMAIL}:${APP_TOKEN}" -H 'Content-Type: application/json' \
  -d "{\"using\":[\"urn:ietf:params:jmap:core\",\"urn:ietf:params:jmap:mail\"],\"methodCalls\":[[\"Mailbox/set\",{\"accountId\":\"${ACCOUNT}\",\"create\":{\"keep\":{\"name\":\"Keep\"}}},\"v1\"]]}" \
  "${BASE}/jmap/api/")"
kept="$(printf '%s' "$jmap" | python3 -c 'import json,sys
body = json.load(sys.stdin)
calls = body.get("methodResponses") or []
created = calls[0][1].get("created", {}) if calls else {}
print(created.get("keep", {}).get("id", ""))')"
check "$([ -n "$kept" ] && echo 1 || echo 0)" "Mailbox/set create over JMAP -> id ${kept}"

refused="$(curl -s -u "${EMAIL}:${APP_TOKEN}" -H 'Content-Type: application/json' \
  -d "{\"using\":[\"urn:ietf:params:jmap:core\",\"urn:ietf:params:jmap:mail\"],\"methodCalls\":[[\"Mailbox/set\",{\"accountId\":\"${ACCOUNT}\",\"create\":{\"bad\":{\"name\":\"Keep\"}}},\"v1\"]]}" \
  "${BASE}/jmap/api/" | python3 -c 'import json,sys
body = json.load(sys.stdin)
calls = body.get("methodResponses") or []
bad = calls[0][1].get("notCreated", {}).get("bad", {}) if calls else {}
print(bad.get("type", ""))')"
check "$([ "$refused" = "invalidProperties" ] && echo 1 || echo 0)" "a duplicate name is refused as invalidProperties (${refused})"

printf '\n'
if [ "$FAILED" -ne 0 ]; then
  printf 'FOLDERS PROOF FAILED\n'
  exit 1
fi
printf 'FOLDERS PROOF PASSED\n'
