#!/usr/bin/env bash
# Proof that the thread view says what the server recorded about a signature.
#
# Usage: server/scripts/signature-proof.sh [port]
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), creates one owner through the app's own /api/auth/setup
# route so the browser signs in for real, seeds one conversation with three
# messages — signed and verified, signed and changed after signing, and unsigned
# — starts the real server on the built bundle, and hands the page to
# web/e2e/thread-signature.mjs.
#
# The three rows carry the columns the importer writes
# (message.crypto, message.signature_state, message.signer). What proves those
# values are the result of a real check, and not of this seed, is the Go test
# `TestImportRecordsTheSignatureVerdict`, which imports a signed message and a
# tampered one through the real path. This script proves the page draws them.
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

APP_KEY="$(head -c 32 /dev/urandom | base64 -w0)"

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$ROOT/web/dist" \
  APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 100); do
  if curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null; then break; fi
  sleep 0.1
done

code="$(curl -s -o /tmp/signature-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Proof\",\"nameLast\":\"Owner\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/signature-setup.$$)" >&2
  rm -f /tmp/signature-setup.$$
  exit 1
fi
rm -f /tmp/signature-setup.$$

ACCOUNT="$(stack_psql "SELECT a.id FROM account a JOIN \"user\" u ON u.id = a.usr_id WHERE u.email = '${EMAIL}'" | tr -d '[:space:]')"
if [ -z "$ACCOUNT" ]; then
  printf 'setup created no account for %s\n' "$EMAIL" >&2
  exit 1
fi

# The Inbox is the setup route's own, not one this script invents: creating a
# second one would put the seeded mail in a folder the sidebar does not know.
INBOX="$(stack_psql "SELECT id FROM mailbox WHERE account_id = ${ACCOUNT} AND full_path = 'INBOX' ORDER BY id LIMIT 1" | tr -d '[:space:]')"
if [ -z "$INBOX" ]; then
  printf 'setup created no Inbox for %s\n' "$EMAIL" >&2
  exit 1
fi

# One conversation, three messages. The fingerprint is a made-up one: the page
# shows it, and asserting on a real key's bytes would only make the seed brittle.
FINGERPRINT="9f2c4a17d0b83e5614cd9a7f0b2e8c34a5d61f70"

stack_psql "
UPDATE mailbox SET total_messages = 3, unread_messages = 0 WHERE id = ${INBOX};

INSERT INTO message_thread (id, subject, last_message_at, message_count, unread_count, account_id,
                            threading_method, normalized_subject, attachment_count)
VALUES (31, 'Ledger April', now() - interval '1 hour', 3, 0, ${ACCOUNT}, 'subject',
        'ledger april', 0);

INSERT INTO message (id, imap_uid, subject, from_address, from_name, to_addresses,
                     created_at, updated_at, received_at, body_text, preview, has_attachments,
                     flags, mailbox_id, thread_id, cancelled, account_id,
                     crypto, signature_state, signer)
VALUES
  (1, 1, 'Ledger April', 'ada@nordwerk.test', 'Ada Nordwerk',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '3 hours', now(), now() - interval '3 hours',
   'The ledger is attached, signed with my key.', 'The ledger is attached, signed with my key.',
   false, '[]'::json, ${INBOX}, 31, false, ${ACCOUNT}, 'pgp_signed', 'valid', '${FINGERPRINT}'),
  (2, 2, 'Re: Ledger April', 'bo@hafenkran.test', 'Bo Hafenkran',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '2 hours', now(), now() - interval '2 hours',
   'Pay 900 to the ledger.', 'Pay 900 to the ledger.',
   false, '[]'::json, ${INBOX}, 31, false, ${ACCOUNT}, 'pgp_signed', 'invalid', '${FINGERPRINT}'),
  (3, 3, 'Re: Ledger April', 'cai@nordwerk.test', 'Cai Nordwerk',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '1 hour', now(), now() - interval '1 hour',
   'Nothing signed here.', 'Nothing signed here.',
   false, '[]'::json, ${INBOX}, 31, false, ${ACCOUNT}, NULL, NULL, NULL);

INSERT INTO message_location (message_id, mailbox_id) VALUES (1, ${INBOX}), (2, ${INBOX}), (3, ${INBOX});
" >/dev/null

printf 'seeded %s: one verified message, one tampered, one unsigned\n' "$EMAIL"

GO_BASE="$BASE" THREAD_ID=31 LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" \
  node "$ROOT/web/e2e/thread-signature.mjs"
