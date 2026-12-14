#!/usr/bin/env bash
# Proof that a message opens: clicking a row of the list draws that message's
# thread, readably, from the server.
#
# Usage: server/scripts/thread-proof.sh [port]
#
# The bug this proves fixed: the list drew real rows, and clicking one did
# nothing at all — the row carried no link — and the thread route answered the
# headers with no body, so the conversation that did open was empty.
#
# It starts a database of its own (lib-stack.sh: own compose project, own port,
# removed at the end), creates one owner through the app's own /api/auth/setup
# route so the browser signs in for real, seeds one thread whose message carries
# an HTML body, an inline image the body references the way the importer's cid
# rewrite does, a folded reply history and one attachment, starts the real server
# on the built bundle, and hands the browser to web/e2e/thread.mjs.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
BLOBS="$(mktemp -d)"
EMAIL="thread-owner@plmail.test"
PASSWORD="thread-password-1"

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -rf "$(dirname "$BIN")" "$BLOBS"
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

# The two files the parts point at, named the way blob.Put names them: the
# SHA-256 of the bytes, so the row and the file agree without a write through the
# app. A 1x1 PNG for the inline image, and the shortest thing that is a PDF.
printf '\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\x00\x00\x01\x00\x00\x00\x01\x08\x06\x00\x00\x00\x1f\x15\xc4\x89\x00\x00\x00\nIDATx\x9cc\x00\x01\x00\x00\x05\x00\x01\r\n-\xb4\x00\x00\x00\x00IEND\xaeB\x60\x82' > "$BLOBS/image.png"
printf '%%PDF-1.4\n1 0 obj<</Type/Catalog>>endobj\ntrailer<</Root 1 0 R>>\n%%%%EOF\n' > "$BLOBS/document.pdf"
IMAGE_PATH="$(sha256sum "$BLOBS/image.png" | cut -d' ' -f1)"
PDF_PATH="$(sha256sum "$BLOBS/document.pdf" | cut -d' ' -f1)"
mv "$BLOBS/image.png" "$BLOBS/${IMAGE_PATH}"
mv "$BLOBS/document.pdf" "$BLOBS/${PDF_PATH}"

# A key this run generates and throws away: it seals the IMAP password setup
# stores and the session cookie. Not printed, and gone with the container.
APP_KEY="$(head -c 32 /dev/urandom | base64 -w0)"

DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$ROOT/web/dist" \
  PLMAIL_BLOB_DIR="$BLOBS" APP_ENCRYPTION_KEY="$APP_KEY" "$BIN" &
SERVER_PID=$!

for _ in $(seq 1 100); do
  if curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null; then break; fi
  sleep 0.1
done

code="$(curl -s -o /tmp/thread-setup.$$ -w '%{http_code}' -X POST "${BASE}/api/auth/setup" \
  -H 'Content-Type: application/json' \
  -d "{\"email\":\"${EMAIL}\",\"password\":\"${PASSWORD}\",\"nameFirst\":\"Proof\",\"nameLast\":\"Owner\",\"imapHost\":\"imap.plmail.test\",\"imapPort\":993,\"imapUser\":\"${EMAIL}\",\"imapPassword\":\"unused-in-this-proof\"}")"
if [ "$code" != "200" ]; then
  printf 'setup answered %s: %s\n' "$code" "$(cat /tmp/thread-setup.$$)" >&2
  rm -f /tmp/thread-setup.$$
  exit 1
fi
rm -f /tmp/thread-setup.$$

ACCOUNT="$(stack_psql "SELECT a.id FROM account a JOIN \"user\" u ON u.id = a.usr_id WHERE u.email = '${EMAIL}'" | tr -d '[:space:]')"
if [ -z "$ACCOUNT" ]; then
  printf 'setup created no account for %s\n' "$EMAIL" >&2
  exit 1
fi

# The Inbox the setup already made for this account, when it made one: its id is
# the setup's, not this script's to choose.
INBOX_ID="$(stack_psql "SELECT id FROM mailbox WHERE account_id = ${ACCOUNT} AND upper(name) = 'INBOX' LIMIT 1" | tr -d '[:space:]')"
if [ -n "$INBOX_ID" ]; then
  stack_psql "UPDATE mailbox SET total_messages = 1, unread_messages = 1 WHERE id = ${INBOX_ID}" >/dev/null
  printf 'inbox: the account already holds mailbox %s\n' "$INBOX_ID"
else
  stack_psql "
INSERT INTO mailbox (id, name, full_path, special_use, total_messages, unread_messages,
                     is_sync_enabled, created_at, updated_at, account_id, is_idle_enabled)
VALUES (1, 'INBOX', 'INBOX', NULL, 1, 1, true, now(), now(), ${ACCOUNT}, true)" >/dev/null
  INBOX_ID=1
  printf 'inbox: created mailbox 1\n'
fi

# One message, in that Inbox, carrying everything a reader needs: a body with the
# new text first, then a reply history the collapser folds away, and an image the
# body names the way the importer's cid rewrite leaves it. The part ids are
# spelled out because the body names one of them.
stack_psql "
INSERT INTO message_thread (id, subject, last_message_at, message_count, unread_count, account_id,
                            threading_method, normalized_subject, attachment_count)
VALUES (21, 'Leiter zurueckbringen', now() - interval '1 hour', 1, 1, ${ACCOUNT}, 'subject',
        'leiter zurueckbringen', 1);

INSERT INTO message (id, imap_uid, subject, from_address, from_name, to_addresses,
                     created_at, updated_at, received_at, preview, has_attachments, flags,
                     mailbox_id, thread_id, cancelled, account_id, body_text, body_html, body_html_safe)
VALUES
  (21, 21, 'Leiter zurueckbringen', 'bo@hafenkran.test', 'Bo Hafenkran',
   '[{\"name\":\"Proof Owner\",\"address\":\"${EMAIL}\"}]'::json,
   now() - interval '1 hour', now(), now() - interval '1 hour',
   'Die Leiter steht am Freitag ab acht im Hof.',
   true, '[]'::json, ${INBOX_ID}, 21, false, ${ACCOUNT},
   'Die Leiter steht am Freitag ab acht im Hof.

Am 20.02.2026 schrieb Bo Hafenkran:
> Fruehere Zusage aus dem Februar.',
   '<p>Die Leiter steht am Freitag ab acht im Hof.</p><p><img src=\"/mail/attachment/31\" alt=\"Hof\"></p><div>Am 20.02.2026 schrieb Bo Hafenkran:</div><blockquote><p>Fruehere Zusage aus dem Februar.</p></blockquote>',
   '<p>Die Leiter steht am Freitag ab acht im Hof.</p><p><img src=\"/mail/attachment/31\" alt=\"Hof\"></p><div>Am 20.02.2026 schrieb Bo Hafenkran:</div><blockquote><p>Fruehere Zusage aus dem Februar.</p></blockquote>');

INSERT INTO message_part (id, content_type, filename, content_id, disposition, size,
                          storage_path, is_inline, message_id)
VALUES
  (31, 'image/png', 'hof.png', '<hof@hafenkran.test>', 'inline', 68, '${IMAGE_PATH}', true, 21),
  (32, 'application/pdf', 'Leihschein.pdf', NULL, 'attachment', 48, '${PDF_PATH}', false, 21);

INSERT INTO message_location (message_id, mailbox_id) VALUES (21, ${INBOX_ID});
" >/dev/null

printf 'seeded %s: one message in INBOX with a body, a quote, an inline image and an attachment\n' "$EMAIL"

GO_BASE="$BASE" LOGIN_EMAIL="$EMAIL" LOGIN_PASSWORD="$PASSWORD" \
  node "$ROOT/web/e2e/thread.mjs"
