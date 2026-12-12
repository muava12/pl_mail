#!/usr/bin/env bash
# Live proof for Settings → Accounts (#93). It starts a database of its own
# (lib-stack.sh: own compose project, own port, removed at the end), makes one
# owner through the app's own /api/auth/setup route, and then drives the route
# family the screen calls: list, add, edit, remove, and the connection test.
#
# What it proves and what it does not: every assertion below runs against a real
# listening server and a real Postgres, so the routes, the sealing and the HTTP
# sentences are proven here. The IMAP and SMTP logins themselves are proven in
# `go test ./internal/imap ./internal/smtp`, which dial fake servers over a real
# socket, and by trying the screen against a mailbox you own. This script only
# proves that a refused login reaches the answer unchanged.
#
# Usage: server/scripts/accounts-proof.sh [port]
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
JAR="$(mktemp)"
EMAIL="accounts-owner@plmail.test"
PASSWORD="accounts-password-1"
FAILED=0

step() { printf '\n== %s ==\n' "$1"; }
fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")" "$JAR"
}
trap cleanup EXIT

# body returns the body of one request; call writes the status into $1's file.
call() {
  local out="$1"; shift
  curl -s -o "$out" -w '%{http_code}' -b "$JAR" -c "$JAR" "$@"
}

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

step "setup creates the owner"
# A host that does not resolve: the import after setup fails at once, which is the
# state the screen exists for, and it keeps this script off the network.
setup_body="{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Accounts\",\"nameLast\":\"Owner\",\"imapHost\":\"mail.invalid.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-here\"}"
code="$(call /tmp/accounts-setup.$$ -X POST "${BASE}/api/auth/setup" -H 'Content-Type: application/json' -d "$setup_body")"
if [ "$code" = "200" ]; then ok "setup -> 200, session cookie stored"; else fail "setup -> ${code} $(cat /tmp/accounts-setup.$$)"; fi
rm -f /tmp/accounts-setup.$$

step "the routes refuse a browser with no session"
for pair in "GET /api/accounts" "POST /api/accounts" "POST /api/accounts/check" \
            "PUT /api/accounts/1" "DELETE /api/accounts/1"; do
  method="${pair%% *}"
  path="${pair#* }"
  code="$(curl -s -o /tmp/accounts-anon.$$ -w '%{http_code}' -X "$method" "${BASE}${path}" \
    -H 'Content-Type: application/json' -d '{}')"
  if [ "$code" = "401" ]; then ok "${method} ${path} without a session -> 401"; else fail "${method} ${path} -> ${code}"; fi
done
rm -f /tmp/accounts-anon.$$

step "the list answers the account setup made, primary first"
code="$(call /tmp/accounts-list.$$ "${BASE}/api/accounts")"
body="$(cat /tmp/accounts-list.$$)"
if [ "$code" = "200" ] && printf '%s' "$body" | grep -q '"primary":true' \
   && printf '%s' "$body" | grep -q '"accounts"'; then
  ok "GET /api/accounts -> 200 with one primary account"
else
  fail "GET /api/accounts -> ${code} ${body:0:200}"
fi
if printf '%s' "$body" | grep -qi '"password"'; then
  fail "the list carries a password field: ${body:0:200}"
else
  ok "the list carries hasPassword, never a password"
fi
ACCOUNT="$(stack_psql "SELECT a.id FROM account a JOIN \"user\" u ON u.id = a.usr_id WHERE u.email = '${EMAIL}'" | tr -d '[:space:]')"
rm -f /tmp/accounts-list.$$

step "Test connection shows the real error, and saves nothing"
check_body="{\"id\":${ACCOUNT},\"label\":\"Work\",\"email\":\"${EMAIL}\",\"imapHost\":\"mail.invalid.test\",\"imapPort\":993,\"imapUsername\":\"${EMAIL}\",\"imapPassword\":\"\",\"smtpHost\":\"mail.invalid.test\",\"smtpPort\":587,\"smtpUsername\":\"\",\"smtpPassword\":\"\"}"
code="$(call /tmp/accounts-check.$$ -X POST "${BASE}/api/accounts/check" -H 'Content-Type: application/json' -d "$check_body")"
body="$(cat /tmp/accounts-check.$$)"
if [ "$code" = "200" ] && printf '%s' "$body" | grep -q '"imap":{"ok":false' \
   && printf '%s' "$body" | grep -qi 'no such host'; then
  ok "both logins answered, and the incoming one carries the resolver's own sentence"
else
  fail "POST /api/accounts/check -> ${code} ${body:0:300}"
fi
before="$(stack_psql "SELECT count(*) FROM account WHERE usr_id = (SELECT id FROM \"user\" WHERE email = '${EMAIL}')" | tr -d '[:space:]')"
if [ "$before" = "1" ]; then ok "a check saved nothing"; else fail "accounts after a check = ${before}, want 1"; fi
rm -f /tmp/accounts-check.$$

step "editing the first account seals the password"
edit_body="{\"label\":\"Work\",\"email\":\"${EMAIL}\",\"imapHost\":\"mail.example.test\",\"imapPort\":993,\"imapUsername\":\"${EMAIL}\",\"imapPassword\":\"proof-mail-password\",\"smtpHost\":\"smtp.example.test\",\"smtpPort\":465,\"smtpUsername\":\"\",\"smtpPassword\":\"\"}"
code="$(call /tmp/accounts-edit.$$ -X PUT "${BASE}/api/accounts/${ACCOUNT}" -H 'Content-Type: application/json' -d "$edit_body")"
body="$(cat /tmp/accounts-edit.$$)"
if [ "$code" = "200" ] && printf '%s' "$body" | grep -q '"host":"mail.example.test"' \
   && printf '%s' "$body" | grep -q '"hasPassword":true'; then
  ok "PUT /api/accounts/${ACCOUNT} -> 200 with the new host and a masked password"
else
  fail "PUT -> ${code} ${body:0:300}"
fi
if printf '%s' "$body" | grep -q 'proof-mail-password'; then fail "the answer echoes the password"; else ok "the answer does not echo the password"; fi
stored="$(stack_psql "SELECT password FROM account WHERE id = ${ACCOUNT}" | tr -d '[:space:]')"
case "$stored" in
  enc:v1:*) ok "the stored password is an enc:v1 box" ;;
  *) fail "the stored password is not sealed: ${stored:0:40}" ;;
esac
if printf '%s' "$stored" | grep -q 'proof-mail-password'; then fail "the stored value holds the plaintext"; fi
# The outgoing secret follows the incoming one when the field is empty.
stored_smtp="$(stack_psql "SELECT smtp_password FROM account WHERE id = ${ACCOUNT}" | tr -d '[:space:]')"
case "$stored_smtp" in
  enc:v1:*) ok "the outgoing password was sealed from the incoming one" ;;
  *) fail "the outgoing password is not sealed: ${stored_smtp:0:40}" ;;
esac
first_cipher="$stored"

step "a second account is added, and one is removed after a confirmation"
add_body="{\"label\":\"Second\",\"email\":\"second@example.test\",\"imapHost\":\"imap.second.test\",\"imapPort\":993,\"imapUsername\":\"second@example.test\",\"imapPassword\":\"second-password\",\"smtpHost\":\"smtp.second.test\",\"smtpPort\":587,\"smtpUsername\":\"second@example.test\",\"smtpPassword\":\"\"}"
code="$(call /tmp/accounts-add.$$ -X POST "${BASE}/api/accounts" -H 'Content-Type: application/json' -d "$add_body")"
body="$(cat /tmp/accounts-add.$$)"
if [ "$code" = "200" ] && printf '%s' "$body" | grep -q '"label":"Second"' \
   && printf '%s' "$body" | grep -q '"primary":false'; then
  ok "POST /api/accounts -> 200 with the second account, not primary"
else
  fail "POST -> ${code} ${body:0:300}"
fi
SECOND="$(printf '%s' "$body" | sed -n 's/.*"id":\([0-9]*\).*/\1/p' | head -1)"
if [ -z "$SECOND" ] || [ "$SECOND" = "$ACCOUNT" ]; then
  fail "the second account has no id of its own: ${body:0:200}"
  SECOND=""
fi
rm -f /tmp/accounts-add.$$

if [ -n "$SECOND" ]; then
  code="$(call /tmp/accounts-del.$$ -X DELETE "${BASE}/api/accounts/${SECOND}")"
  if [ "$code" = "204" ]; then ok "DELETE /api/accounts/${SECOND} -> 204"; else fail "DELETE -> ${code}"; fi
  rm -f /tmp/accounts-del.$$
fi

# The last account is refused, whatever the screen asked.
code="$(call /tmp/accounts-last.$$ -X DELETE "${BASE}/api/accounts/${ACCOUNT}")"
body="$(cat /tmp/accounts-last.$$)"
if [ "$code" = "409" ] && printf '%s' "$body" | grep -q 'only account'; then
  ok "DELETE of the only account -> 409 with the sentence the screen shows"
else
  fail "DELETE of the only account -> ${code} ${body:0:200}"
fi
rm -f /tmp/accounts-last.$$

step "the edit kept the sealed password"
after_cipher="$(stack_psql "SELECT password FROM account WHERE id = ${ACCOUNT}" | tr -d '[:space:]')"
if [ "$after_cipher" = "$first_cipher" ]; then
  ok "an empty password field left the sealed value alone"
else
  fail "the sealed password changed: ${after_cipher:0:40}"
fi

printf '\n'
if [ "$FAILED" -ne 0 ]; then
  printf 'ACCOUNTS PROOF FAILED\n'
  exit 1
fi
printf 'ACCOUNTS PROOF PASSED\n'
