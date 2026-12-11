#!/usr/bin/env bash
# Replay the requests the plMail Android app makes, against the Go server.
#
# The app talks JMAP: it fetches /.well-known/jmap, then posts method calls to the
# apiUrl it found, authenticating with an app password. This script seeds the
# frozen schema with a user, an account, an app password and two messages, then
# asks the server exactly what the app would ask.
#
# Usage: server/scripts/app-check.sh
set -euo pipefail

cd "$(dirname "$0")/../.."

COMPOSE=(docker compose -f compose.go-port.yaml)
PORT="${APP_CHECK_PORT:-18203}"
BASE="http://127.0.0.1:${PORT}"
TOKEN="plmail_appcheck_token"
HASH="$(printf '%s' "$TOKEN" | sha256sum | cut -d' ' -f1)"
CHECK_TMP="$(mktemp -d)"
BIN="${CHECK_TMP}/plmail"
# Part bytes are files under this directory, never rows: the frozen schema keeps a
# path, so the check has one place to look for them.
BLOBDIR="${CHECK_TMP}/blobs"
FAILED=0

fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  "${COMPOSE[@]}" down -v --remove-orphans >/dev/null 2>&1 || true
  rm -rf "$(dirname "$BIN")"
}
trap cleanup EXIT

printf '== database + schema ==\n'
"${COMPOSE[@]}" up -d db >/dev/null
for _ in $(seq 1 60); do
  "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc 'SELECT 1' >/dev/null 2>&1 && break
  sleep 1
done
tables="$("${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'" | tr -d '[:space:]')"
if [ "${tables:-0}" -lt 90 ]; then
  "${COMPOSE[@]}" exec -T db psql -U app -d app -v ON_ERROR_STOP=1 -q < server/db/schema.sql > /dev/null
fi

printf '== seeding a user, an account, an app password and two messages ==\n'
"${COMPOSE[@]}" exec -T db psql -U app -d app -q -v ON_ERROR_STOP=1 <<SQL > /dev/null
INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
VALUES ('app@plmail.test', '["ROLE_USER"]'::json, 'x', 'App', 'Check', now(), now());
INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
                     graph_delta_links, incoming_protocol)
SELECT 'app@plmail.test', 'app@plmail.test', 'password', now(), now(), id, true, '{}', 'imap'
FROM "user" WHERE email = 'app@plmail.test';
INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
SELECT 'android', '${HASH}', 'appchec', now(), now(), id FROM "user" WHERE email = 'app@plmail.test';
INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
SELECT 'INBOX', 'INBOX', true, true, now(), now(), id FROM account WHERE email = 'app@plmail.test';
INSERT INTO message (mailbox_id, account_id, imap_uid, message_id, subject, from_address, from_name,
                     body_text, size, rfc822_size, has_attachments, received_at, flags, cancelled,
                     created_at, updated_at)
SELECT m.id, a.id, 1, 'appcheck-1@test', 'Quarterly numbers', 'priya@example.test', 'Priya Raman',
       'the quarterly numbers are attached', 34, 34, false, '2026-10-01 09:00:00', '[]'::json, false,
       now(), now()
FROM mailbox m JOIN account a ON a.id = m.account_id WHERE a.email = 'app@plmail.test';

INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
SELECT 'Archive', 'Archive', true, true, now(), now(), id FROM account WHERE email = 'app@plmail.test';

INSERT INTO inbox_category (usr_id, name, created_at, updated_at)
SELECT id, 'Primary', now(), now() FROM "user" WHERE email = 'app@plmail.test';
INSERT INTO inbox_category (usr_id, name, created_at, updated_at)
SELECT id, 'Receipts', now(), now() FROM "user" WHERE email = 'app@plmail.test';


-- The importer writes message_location and threading; this seed inserts rows
-- directly, so it must create the membership row the move path looks for, and
-- the thread the message belongs to.
INSERT INTO message_location (mailbox_id, imap_uid, message_id, server_flags)
SELECT m.mailbox_id, m.imap_uid, m.id, '[]'::json FROM message m WHERE m.message_id = 'appcheck-1@test';
INSERT INTO message_thread (id, subject, normalized_subject, threading_method,
                            message_count, unread_count, attachment_count, account_id)
SELECT 1, 'Quarterly numbers', 'quarterly numbers', 'references', 1, 1, 0, a.id
FROM account a WHERE a.email = 'app@plmail.test';
UPDATE message SET thread_id = 1 WHERE message_id = 'appcheck-1@test';
UPDATE mailbox SET total_messages = 1, unread_messages = 1
WHERE account_id = (SELECT id FROM account WHERE email = 'app@plmail.test');
-- Trash is a folder row with a role, so filing into it is the same write as any
-- other folder. It is seeded after the counters so it starts empty.
INSERT INTO mailbox (name, full_path, special_use, is_sync_enabled, is_idle_enabled,
                     created_at, updated_at, account_id)
SELECT 'Trash', 'Trash', '\Trash', true, true, now(), now(), id
FROM account WHERE email = 'app@plmail.test';
SQL

printf '== starting server ==\n'
(cd server && go build -o "$BIN" ./cmd/plmail)
DATABASE_URL="postgres://app:app@127.0.0.1:54329/app?sslmode=disable" \
  PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$(cd web/dist && pwd)" \
  PLMAIL_BLOB_DIR="${BLOBDIR}" \
  "$BIN" >/tmp/app-check-server.log 2>&1 &
SERVER_PID=$!
for _ in $(seq 1 50); do
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null && break
  sleep 0.2
done

printf '\n== what the Android app asks ==\n'
code="$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/.well-known/jmap")"
[ "$code" = "401" ] && ok "session without an app password -> 401" || fail "session without auth -> $code"

session="$(curl -s -u "app@plmail.test:${TOKEN}" "${BASE}/.well-known/jmap")"
printf '%s' "$session" | grep -q '"apiUrl"' && ok "session carries apiUrl" || fail "no apiUrl: ${session:0:200}"
printf '%s' "$session" | grep -q 'urn:ietf:params:jmap:core' && ok "session advertises core" || fail "no core capability"
printf '%s' "$session" | grep -q 'app@plmail.test' && ok "session names the account" || fail "account missing from session"

api_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/query",{"accountId":"1"},"c1"]]}'
resp="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$api_body" "${BASE}/jmap/api/")"
printf '%s' "$resp" | grep -q '"methodResponses"' && ok "Email/query answered" || fail "api response: ${resp:0:300}"
printf '%s' "$resp" | grep -q '"ids"' && ok "Email/query returned ids" || fail "no ids: ${resp:0:300}"

# The three methods the app calls before it can draw a list.
box_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Mailbox/get",{"accountId":"1"},"m1"],["Thread/get",{"accountId":"1","ids":["1"]},"t1"],["Email/changes",{"accountId":"1","sinceState":""},"e1"]]}'
box="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$box_body" "${BASE}/jmap/api/")"
printf '%s' "$box" | grep -q '"totalEmails"' && ok "Mailbox/get answered with counters" || fail "no mailbox counters: ${box:0:300}"
printf '%s' "$box" | grep -q '"emailIds"' && ok "Thread/get answered with email ids" || fail "no email ids: ${box:0:300}"
printf '%s' "$box" | grep -q '"created"' && ok "Email/changes answered the empty state" || fail "no change set: ${box:0:300}"
printf '%s' "$box" | grep -q 'unknownMethod' && fail "a method the app needs is unimplemented"

# Marking a message read must move the stored counter, which is what the app shows.
set_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"1","update":{"1":{"keywords":{"$seen":true}}}},"s1"],["Mailbox/get",{"accountId":"1"},"m2"]]}'
setres="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$set_body" "${BASE}/jmap/api/")"
printf '%s' "$setres" | grep -q '"updated":{"1"' && ok "Email/set marked the message read" || fail "set response: ${setres:0:300}"
printf '%s' "$setres" | grep -q '"unreadEmails":0' && ok "unread counter dropped to 0" || fail "counter did not move: ${setres:0:400}"

# Push: the app opens the EventSource and expects to hear about a change without
# polling. Open the stream, trigger a change, and require the stream to speak.
printf '\n== push ==\n'
curl -s -u "app@plmail.test:${TOKEN}" -N --max-time 6 "${BASE}/jmap/eventsource/?types=*" > /tmp/app-check-sse.txt 2>/dev/null &
SSE_PID=$!
sleep 1
curl -s -o /dev/null -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' \
  -d '{"using":["urn:ietf:params:jmap:core"],"methodCalls":[["Email/set",{"accountId":"1","update":{"1":{"keywords":{"$flagged":true}}}},"s2"]]}' \
  "${BASE}/jmap/api/"
sleep 2
kill "$SSE_PID" 2>/dev/null || true
if grep -qE '^(event|data):' /tmp/app-check-sse.txt 2>/dev/null; then
  ok "eventsource delivered a change event"
else
  fail "eventsource stayed silent: $(head -c 120 /tmp/app-check-sse.txt 2>/dev/null)"
fi
rm -f /tmp/app-check-sse.txt

# Moving replaces folder membership in message_location; counters follow, and the
# message stays read.
move_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"1","update":{"1":{"mailboxIds":{"2":true}}}},"v1"],["Mailbox/get",{"accountId":"1"},"v2"]]}'
moved="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$move_body" "${BASE}/jmap/api/")"
printf '%s' "$moved" | grep -q '"updated":{"1"' && ok "Email/set moved the message" || fail "move refused: ${moved:0:300}"
if printf '%s' "$moved" | python3 -c '
import json,sys
data=json.load(sys.stdin)
boxes={b["name"]: b for b in data["methodResponses"][1][1]["list"]}
assert boxes["INBOX"]["totalEmails"]==0, boxes["INBOX"]
assert boxes["Archive"]["totalEmails"]==1, boxes["Archive"]
assert boxes["Archive"]["unreadEmails"]==0, boxes["Archive"]
'; then ok "counters followed the move: INBOX 0, Archive 1 read"; else fail "counters wrong: ${moved:0:400}"; fi

# Keywords: $draft is kept in the flags mirror; anything else is refused with
# invalidProperties, and the refused patch is not applied in part.
draft_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"1","update":{"1":{"keywords":{"$draft":true}}}},"d1"],["Email/get",{"accountId":"1","ids":["1"]},"d2"]]}'
draft="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$draft_body" "${BASE}/jmap/api/")"
printf '%s' "$draft" | grep -q '"updated":{"1"' && ok "Email/set accepted \$draft" || fail "\$draft refused: ${draft:0:300}"
if printf '%s' "$draft" | python3 -c '
import json,sys
data=json.load(sys.stdin)
kw=data["methodResponses"][1][1]["list"][0]["keywords"]
assert kw.get("$draft") is True, kw
assert kw.get("$seen") is True, kw
'; then ok "Email/get reports \$draft and \$seen"; else fail "keywords wrong: ${draft:0:400}"; fi

unknown_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"1","update":{"1":{"keywords":{"$answered":true,"$flagged":false}}}},"u1"],["Email/get",{"accountId":"1","ids":["1"]},"u2"]]}'
unknown="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$unknown_body" "${BASE}/jmap/api/")"
printf '%s' "$unknown" | grep -q 'invalidProperties' && ok "unknown keyword refused with invalidProperties" || fail "unknown keyword accepted: ${unknown:0:300}"
if printf '%s' "$unknown" | python3 -c '
import json,sys
data=json.load(sys.stdin)
assert "1" not in data["methodResponses"][0][1]["updated"], data["methodResponses"][0][1]
kw=data["methodResponses"][1][1]["list"][0]["keywords"]
assert kw.get("$flagged") is True, kw
assert "$answered" not in kw, kw
'; then ok "refused patch left \$flagged alone"; else fail "patch half applied: ${unknown:0:400}"; fi

# Filing into Trash, then filing into Trash again: the folder the message is
# already in must not gain a second location row.
q() { "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1"; }
trash_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/set",{"accountId":"1","update":{"1":{"mailboxIds":{"3":true}}}},"x1"],["Mailbox/get",{"accountId":"1"},"x2"]]}'
to_trash="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$trash_body" "${BASE}/jmap/api/")"
printf '%s' "$to_trash" | grep -q '"updated":{"1"' && ok "Email/set filed the message into Trash" || fail "move to Trash refused: ${to_trash:0:300}"
if printf '%s' "$to_trash" | python3 -c '
import json,sys
data=json.load(sys.stdin)
boxes={b["name"]: b for b in data["methodResponses"][1][1]["list"]}
assert boxes["INBOX"]["totalEmails"]==0, boxes["INBOX"]
assert boxes["Archive"]["totalEmails"]==0, boxes["Archive"]
assert boxes["Trash"]["totalEmails"]==1, boxes["Trash"]
assert boxes["Trash"]["unreadEmails"]==0, boxes["Trash"]
'; then ok "counters followed the move to Trash: Archive 0, Trash 1"; else fail "Trash counters wrong: ${to_trash:0:400}"; fi
[ "$(q 'SELECT count(*) FROM message_location')" = "1" ] && ok "Trash holds one location" || fail "locations after move to Trash: $(q 'SELECT count(*) FROM message_location')"

again="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$trash_body" "${BASE}/jmap/api/")"
printf '%s' "$again" | grep -q '"updated":{"1"' && ok "Email/set accepted a move to the folder it is already in" || fail "replayed move refused: ${again:0:300}"
[ "$(q 'SELECT count(*) FROM message_location WHERE mailbox_id = 3')" = "1" ] && ok "one location per folder holds after the replay" || fail "duplicate location in Trash: $(q 'SELECT count(*) FROM message_location WHERE mailbox_id = 3')"
if printf '%s' "$again" | python3 -c '
import json,sys
data=json.load(sys.stdin)
boxes={b["name"]: b for b in data["methodResponses"][1][1]["list"]}
assert boxes["Trash"]["totalEmails"]==1, boxes["Trash"]
'; then ok "counter stayed 1 after the replay"; else fail "counter grew on replay: ${again:0:400}"; fi

# Identity: the app needs a sender address before it can compose.
id_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Identity/get",{"accountId":"1"},"i1"],["Identity/set",{"accountId":"1","update":{"1":{"textSignature":"-- \nApp Check"}}},"i2"],["Identity/get",{"accountId":"1"},"i3"]]}'
idents="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$id_body" "${BASE}/jmap/api/")"
printf '%s' "$idents" | grep -q '"email":"app@plmail.test"' && ok "Identity/get named the sender" || fail "no identity: ${idents:0:300}"
if printf '%s' "$idents" | python3 -c '
import json,sys
data=json.load(sys.stdin)
assert "1" in data["methodResponses"][1][1]["updated"], data["methodResponses"][1][1]
sig = data["methodResponses"][2][1]["list"][0].get("textSignature","")
assert "App Check" in sig, sig
'; then ok "Identity/set persisted the signature"; else fail "signature not persisted: ${idents:0:400}"; fi

# Search snippets: the row shows the marked subject, and the marker is the
# reference's sentinel (\u0002 ... \u0003), not an HTML tag.
snip_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["SearchSnippet/get",{"accountId":"1","emailIds":["1"],"filter":{"text":"quarterly"}},"q1"]]}'
snips="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$snip_body" "${BASE}/jmap/api/")"
printf '%s' "$snips" | grep -q '"subject"' && ok "SearchSnippet/get answered" || fail "no snippet: ${snips:0:300}"
printf '%s' "$snips" | grep -q 'u0002' && ok "matched word carries the sentinel" || fail "no highlight sentinel: ${snips:0:400}"

# Sending: the protocol records the request; delivery is the transport slice.
send_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail","urn:ietf:params:jmap:submission"],"methodCalls":[["EmailSubmission/set",{"accountId":"1","create":{"k1":{"emailId":"1"}}},"p1"],["EmailSubmission/get",{"accountId":"1"},"p2"]]}'
send="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$send_body" "${BASE}/jmap/api/")"
printf '%s' "$send" | grep -q '"created".*"k1"' && ok "EmailSubmission/set recorded the send" || fail "submission refused: ${send:0:300}"
printf '%s' "$send" | grep -q '"emailId":"1"' && ok "EmailSubmission/get lists it as pending" || fail "submission missing: ${send:0:400}"

# Import: upload raw RFC 5322 bytes, then turn the blob into a message.
RAW='From: imported@example.test
To: app@plmail.test
Subject: Imported message
Message-Id: <imported-1@test>

imported body
'
BLOB="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: message/rfc822' --data-binary "$RAW" "${BASE}/jmap/upload/?accountId=1" | python3 -c 'import json,sys;print(json.load(sys.stdin)["blobId"])' 2>/dev/null || true)"
case "$BLOB" in
  ''|*[!0-9]*) fail "upload did not return a numeric blob id: ${BLOB:-empty}" ;;
  *) ok "upload returned blob id ${BLOB}" ;;
esac
imp_body="{\"using\":[\"urn:ietf:params:jmap:core\",\"urn:ietf:params:jmap:mail\"],\"methodCalls\":[[\"Email/import\",{\"accountId\":\"1\",\"emails\":{\"e1\":{\"blobId\":\"${BLOB}\",\"mailboxIds\":{\"1\":true}}}},\"r1\"]]}"
imp="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$imp_body" "${BASE}/jmap/api/")"
printf '%s' "$imp" | grep -q '"created".*"e1"' && ok "Email/import created the message" || fail "import refused: ${imp:0:300}"

tabs_body='{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["InboxTab/get",{"accountId":"1"},"t1"],["UnifiedInbox/get",{"accountId":"1"},"u1"]]}'
tabs="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$tabs_body" "${BASE}/jmap/api/")"
printf '%s' "$tabs" | grep -q '"Primary"' && ok "InboxTab/get listed the tabs" || fail "no tabs: ${tabs:0:300}"
printf '%s' "$tabs" | grep -q '"UnifiedInbox/get"' && ok "UnifiedInbox/get answered" || fail "no unified inbox: ${tabs:0:300}"

# Attachments: a message that carries an inline image has to keep the part bytes
# under the blob directory, rewrite the cid: reference in the stored body to the
# attachment route, and answer that route with the image's own type.
printf '\n== attachments ==\n'
PNG_B64='iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJAAAADUlEQVR42mP8z8AAAwAB/AF+rye+AAAAAElFTkSuQmCC'
mkdir -p "${BLOBDIR}"
printf '%s' "$PNG_B64" | base64 -d > "${BLOBDIR}/expected.png"
INLINE_RAW="From: invoice@example.test
To: app@plmail.test
Subject: Inline logo
Message-Id: <inline-1@test>
MIME-Version: 1.0
Content-Type: multipart/related; boundary=APPCHECK

--APPCHECK
Content-Type: text/html; charset=utf-8

<p>your invoice <img src=\"cid:logo@appcheck\" alt=\"logo\"></p>
--APPCHECK
Content-Type: image/png; name=logo.png
Content-Id: <logo@appcheck>
Content-Disposition: inline; filename=logo.png
Content-Transfer-Encoding: base64

${PNG_B64}
--APPCHECK--
"
INLINE_BLOB="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: message/rfc822' \
  --data-binary "$INLINE_RAW" "${BASE}/jmap/upload/?accountId=1" \
  | python3 -c 'import json,sys;print(json.load(sys.stdin)["blobId"])' 2>/dev/null || true)"
case "$INLINE_BLOB" in
  ''|*[!0-9]*) fail "inline-image upload did not return a blob id: ${INLINE_BLOB:-empty}" ;;
  *) ok "uploaded the inline-image message as blob ${INLINE_BLOB}" ;;
esac
inline_body="{\"using\":[\"urn:ietf:params:jmap:core\",\"urn:ietf:params:jmap:mail\"],\"methodCalls\":[[\"Email/import\",{\"accountId\":\"1\",\"emails\":{\"n1\":{\"blobId\":\"${INLINE_BLOB}\",\"mailboxIds\":{\"1\":true}}}},\"n2\"]]}"
inline="$(curl -s -u "app@plmail.test:${TOKEN}" -H 'Content-Type: application/json' -d "$inline_body" "${BASE}/jmap/api/")"
printf '%s' "$inline" | grep -q '"created".*"n1"' && ok "Email/import stored the inline-image message" || fail "inline import refused: ${inline:0:300}"

PART_ID="$(q "SELECT p.id FROM message_part p JOIN message m ON m.id = p.message_id WHERE m.message_id = 'inline-1@test'")"
PART_PATH="$(q "SELECT p.storage_path FROM message_part p JOIN message m ON m.id = p.message_id WHERE m.message_id = 'inline-1@test'")"
case "$PART_PATH" in
  ''|*/*) fail "storage_path is not a blob name: ${PART_PATH:-empty}" ;;
  *) if [ -f "${BLOBDIR}/${PART_PATH}" ]; then ok "part bytes are under the blob directory as ${PART_PATH}"; else fail "no file at ${BLOBDIR}/${PART_PATH}"; fi ;;
esac
SAFE_BODY="$(q "SELECT body_html_safe FROM message WHERE message_id = 'inline-1@test'")"
case "$SAFE_BODY" in
  *"/mail/attachment/${PART_ID}"*) ok "stored body points the image at /mail/attachment/${PART_ID}" ;;
  *) fail "stored body does not reference the part: ${SAFE_BODY:0:160}" ;;
esac

att_download() { curl -s -o "$1" -w '%{http_code} %{content_type}' -u "app@plmail.test:${TOKEN}" "${BASE}$2"; }
[ "$(att_download /tmp/app-check-logo.png "/mail/attachment/${PART_ID}")" = "200 image/png" ] \
  && ok "the attachment route answered the cid image as image/png" \
  || fail "attachment route did not answer the image: $(head -c 80 /tmp/app-check-logo.png 2>/dev/null)"
cmp -s /tmp/app-check-logo.png "${BLOBDIR}/expected.png" \
  && ok "the served bytes are the ones the sender attached" \
  || fail "served bytes differ from the attached image"
JMAP_DL="$(att_download /tmp/app-check-logo-jmap.png "/jmap/download/1/p${PART_ID}/logo.png")"
[ "$JMAP_DL" = "200 image/png" ] && ok "/jmap/download answered the part as image/png" || fail "/jmap/download answered ${JMAP_DL}"
code="$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/mail/attachment/${PART_ID}")"
[ "$code" = "401" ] && ok "the attachment route refuses a request with no app password" || fail "unauthenticated download -> ${code}"
code="$(curl -s -o /dev/null -w '%{http_code}' -u "app@plmail.test:${TOKEN}" "${BASE}/mail/attachment/999999")"
[ "$code" = "404" ] && ok "an unknown part id is not found" || fail "unknown part -> ${code}"
rm -f /tmp/app-check-logo.png /tmp/app-check-logo-jmap.png

printf '\n'
if [ "$FAILED" -ne 0 ]; then printf 'APP CHECK FAILED\n'; exit 1; fi
printf 'APP CHECK PASSED\n'
