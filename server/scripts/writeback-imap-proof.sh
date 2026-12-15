#!/usr/bin/env bash
# Prove the write-back on a real IMAP mailbox (#141): a move made here leaves the
# server's folder it was in and arrives in the destination folder, carrying the
# UID the server answered with, and the same move made again does not move it
# twice.
#
# The mailbox is somebody's real one, so this script touches exactly one message:
# the one it appends itself, under a subject tag nothing else uses. It moves that
# message out of INBOX into IMAP_DEST and back, and deletes it at the end, in a
# `trap`, so an interrupted run does not leave the test message behind. Nothing
# else in the mailbox is written: the import reads with BODY.PEEK, and the
# write-back only speaks for the rows this run marked.
#
# Credentials come from the environment only: IMAP_HOST, IMAP_USER, IMAP_PASSWORD.
# Nothing is echoed, and the password never reaches a file.
#
# The database belongs to this run (lib-stack.sh: own compose project, own port),
# so the shared playground stack on 54329 is never touched (#55, #66).
#
# Point it at a mailbox you may append to. The pass is `plmail writeback`, the
# same one POST /api/mail/writeback starts; the route is not used here because it
# reads the account's stored password, and this throwaway database holds no key.
#
# Usage: IMAP_HOST=... IMAP_USER=... IMAP_PASSWORD=... server/scripts/writeback-imap-proof.sh
#   IMAP_DEST  destination folder for the first move (default INBOX/lists)
set -euo pipefail
ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

: "${IMAP_HOST:?set IMAP_HOST}"
: "${IMAP_USER:?set IMAP_USER}"
: "${IMAP_PASSWORD:?set IMAP_PASSWORD}"
IMAP_PORT="${IMAP_PORT:-993}"
IMAP_DEST="${IMAP_DEST:-INBOX/lists}"
export IMAP_HOST IMAP_USER IMAP_PASSWORD IMAP_PORT

TAG="plmail-writeback-proof-$$"
SUBJECT="plMail writeback proof ${TAG}"
PORT="${PROOF_PORT:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
TOKEN="plmail_writebackproof_$$"
HASH="$(printf '%s' "$TOKEN" | sha256sum | cut -d' ' -f1)"
WORK="$(mktemp -d)"
BIN="$WORK/plmail"
PROOF_UID=""

q() { "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1" | tr -d '[:space:]'; }
qi() { "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1"; }

cleanup() {
  if [ -n "${SERVER_PID:-}" ]; then kill "$SERVER_PID" 2>/dev/null || true; fi
  # The test message must not outlive the run, whichever way it ended.
  if [ -n "${STACK_PROJECT:-}${SERVER_PID:-}${PROOF_UID:-}" ]; then
    IMAP_DEST="$IMAP_DEST" TAG_SUBJECT="$SUBJECT" python3 - <<'PY' || true
import imaplib, os
c = imaplib.IMAP4_SSL(os.environ["IMAP_HOST"], int(os.environ["IMAP_PORT"]))
c.login(os.environ["IMAP_USER"], os.environ["IMAP_PASSWORD"])
try:
    for box in ("INBOX", os.environ.get("IMAP_DEST", "INBOX/lists")):
        c.select(box)
        found = c.uid("SEARCH", None, "SUBJECT", '"%s"' % os.environ["TAG_SUBJECT"])
        for uid in (found[1][0] or b"").split():
            c.uid("STORE", uid, "+FLAGS", r"\Deleted")
        c.expunge()
finally:
    c.logout()
PY
  fi
  stack_stop
  rm -rf "$WORK"
}
trap cleanup EXIT

# The one python helper: append the test message, list where it is, delete it.
imap() {
  local action="$1"
  IMAP_ACTION="$action" TAG_SUBJECT="$SUBJECT" IMAP_DEST="$IMAP_DEST" python3 - <<'PY'
import imaplib, os, email.message, time

host = os.environ["IMAP_HOST"]
port = int(os.environ["IMAP_PORT"])
user = os.environ["IMAP_USER"]
pw = os.environ["IMAP_PASSWORD"]
subject = os.environ["TAG_SUBJECT"]
dest = os.environ["IMAP_DEST"]
action = os.environ["IMAP_ACTION"]

c = imaplib.IMAP4_SSL(host, port)
c.login(user, pw)


def search(box):
    c.select(box, readonly=True)
    typ, data = c.uid("SEARCH", None, "SUBJECT", '"%s"' % subject)
    return [u.decode() for u in (data[0] or b"").split()]


def listing(box):
    c.select(box, readonly=True)
    typ, data = c.uid("SEARCH", None, "ALL")
    uids = (data[0] or b"").split()
    return len(uids), [u.decode() for u in uids[-3:]]


try:
    if action == "append":
        msg = email.message.EmailMessage()
        msg["From"] = user
        msg["To"] = user
        msg["Subject"] = subject
        msg["Date"] = email.utils.formatdate(localtime=True)
        msg["Message-ID"] = "<%s@plmail.test>" % subject.split()[-1]
        msg.set_content(
            "This message was appended by server/scripts/writeback-imap-proof.sh "
            "to prove the write-back (#141). It is deleted by the same script.\n")
        c.append("INBOX", None, None, msg.as_bytes())
        print("appended to INBOX, uid in INBOX now:", search("INBOX"))
    elif action == "where":
        for box in ("INBOX", dest):
            total, newest = listing(box)
            print("%-12s uid(subject)=%-8s messages=%-5d newest=%s"
                  % (box, ",".join(search(box)) or "-", total, ",".join(newest) or "-"))
    elif action == "delete":
        # By subject, never by the uid recorded earlier: a move gives the copy a
        # new uid, so the old number names nothing (or worse, somebody's message).
        for box in ("INBOX", dest):
            # Read-write on purpose: search() selects read-only, and a STORE
            # against a read-only mailbox is answered NO without deleting
            # anything, which is how a run that looked like a cleanup left the
            # message behind once.
            c.select(box)
            typ, data = c.uid("SEARCH", None, "SUBJECT", '"%s"' % subject)
            found = [u.decode() for u in (data[0] or b"").split()]
            for uid in found:
                c.uid("STORE", uid, "+FLAGS", r"(\Deleted)")
            c.expunge()
            print("deleted %s from %s" % (",".join(found) or "nothing", box))
        # Verified on a fresh connection: the expunged uid still answered a
        # SEARCH on the connection that ran the expunge, on one real server.
        c.logout()
        c = imaplib.IMAP4_SSL(host, port)
        c.login(user, pw)
        for box in ("INBOX", dest):
            print("after delete %-12s uid(subject)=%s" % (box, ",".join(search(box)) or "-"))
    else:
        raise SystemExit("unknown action %r" % action)
finally:
    c.logout()
PY
}

echo "== mailbox =="
imap where

echo "== appending one test message =="
imap append

echo "== stack =="
stack_start "$ROOT"
printf 'compose project %s on port %s, %s tables\n' "$STACK_PROJECT" "$STACK_PORT" "${STACK_TABLES:-0}"

"${COMPOSE[@]}" exec -T db psql -U app -d app -q -v ON_ERROR_STOP=1 \
  -v user="${IMAP_USER}" -v host="${IMAP_HOST}" -v port="${IMAP_PORT}" \
  -v dest="${IMAP_DEST}" -v hash="${HASH}" <<'SQL' >/dev/null
INSERT INTO "user" (email, roles, password, name_first, name_last, created_at, updated_at)
VALUES (:'user', '["ROLE_USER"]'::json, 'x', 'Write', 'Back', now(), now());
INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
                     graph_delta_links, incoming_protocol, imap_host, imap_port, imap_encryption, password)
SELECT :'user', :'user', 'password', now(), now(), id, true, '{}', 'imap', :'host', :port, 'ssl', ''
FROM "user" WHERE email = :'user';
INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
SELECT 'proof', :'hash', 'proof', now(), now(), id FROM "user" WHERE email = :'user';
INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
SELECT 'INBOX', 'INBOX', true, true, now(), now(), id FROM account WHERE username = :'user';
INSERT INTO mailbox (name, full_path, is_sync_enabled, is_idle_enabled, created_at, updated_at, account_id)
SELECT split_part(:'dest', '/', 2), :'dest', true, true, now(), now(), id FROM account WHERE username = :'user';
SQL

ACCOUNT_ID="$(q "SELECT id FROM account WHERE username = '${IMAP_USER}'")"
INBOX_ID="$(q "SELECT id FROM mailbox WHERE account_id = ${ACCOUNT_ID} AND full_path = 'INBOX'")"
DEST_ID="$(q "SELECT id FROM mailbox WHERE account_id = ${ACCOUNT_ID} AND full_path = '${IMAP_DEST}'")"
if [ -z "$DEST_ID" ]; then
  echo "no mailbox row for ${IMAP_DEST}" >&2
  exit 1
fi
printf 'account %s, INBOX %s, %s %s\n' "$ACCOUNT_ID" "$INBOX_ID" "$IMAP_DEST" "$DEST_ID"

echo "== import the newest page of INBOX (reads only, BODY.PEEK) =="
(cd server && DATABASE_URL="$STACK_DSN" PLMAIL_BLOB_DIR="$WORK/uploads" \
  IMAP_HOST="$IMAP_HOST" IMAP_PORT="$IMAP_PORT" \
  IMAP_USER="$IMAP_USER" IMAP_PASSWORD="$IMAP_PASSWORD" IMAP_MAILBOX=INBOX \
  go run ./cmd/plmail imap-import -mailbox-id "$INBOX_ID" -mailbox INBOX) 2>&1 | tail -2

MESSAGE_ID="$(q "SELECT id FROM message WHERE subject = '${SUBJECT}'")"
PROOF_UID="$(q "SELECT imap_uid FROM message WHERE id = ${MESSAGE_ID}")"
printf 'test message row %s at INBOX uid %s\n' "$MESSAGE_ID" "$PROOF_UID"
if [ -z "$MESSAGE_ID" ] || [ -z "$PROOF_UID" ]; then
  echo "the test message did not land in the import" >&2
  exit 1
fi

echo "== what the write-back owes before anything moves =="
printf 'pending=%s\n' "$(q "SELECT count(*) FROM message WHERE account_id = ${ACCOUNT_ID} AND (labels_touched_at IS NOT NULL OR flags_touched_at IS NOT NULL)")"

echo "== local move to ${IMAP_DEST} through the app's own JMAP route =="
(cd server && go build -o "$BIN" ./cmd/plmail)
WEBROOT="${WEBROOT:-$ROOT/web/dist}"
if [ ! -f "$WEBROOT/.vite/manifest.json" ]; then
  # A worktree that has never built the bundle: the shared checkout has one, and
  # this proof asks the shell for nothing.
  WEBROOT="$ROOT/../../web/dist"
fi
DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$WEBROOT" \
  "$BIN" >/tmp/writeback-proof-server.log 2>&1 &
SERVER_PID=$!
up=0
for _ in $(seq 1 60); do
  if curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null; then up=1; break; fi
  sleep 0.2
done
if [ "$up" = 0 ]; then
  echo "the server never answered ${BASE}/healthz, see /tmp/writeback-proof-server.log" >&2
  exit 1
fi

move() {
  local target="$1"
  curl -s -u "${IMAP_USER}:${TOKEN}" -H 'Content-Type: application/json' \
    -d "{\"using\":[\"urn:ietf:params:jmap:core\",\"urn:ietf:params:jmap:mail\"],\"methodCalls\":[[\"Email/set\",{\"accountId\":\"${ACCOUNT_ID}\",\"update\":{\"${MESSAGE_ID}\":{\"mailboxIds\":{\"${target}\":true}}}},\"v1\"]]}" \
    "${BASE}/jmap/api/"
  echo
}
move "$DEST_ID"

echo "== the row after the local move (the server has not heard it yet) =="
qi "SELECT m.id, m.mailbox_id, m.imap_uid, m.labels_touched_at IS NOT NULL AS move_pending FROM message m WHERE m.id = ${MESSAGE_ID}"
echo "-- server, before the pass --"
imap where

echo "== the write-back pass =="
(cd server && DATABASE_URL="$STACK_DSN" IMAP_HOST="$IMAP_HOST" IMAP_PORT="$IMAP_PORT" \
  IMAP_USER="$IMAP_USER" IMAP_PASSWORD="$IMAP_PASSWORD" IMAP_MAILBOX="$IMAP_DEST" \
  go run ./cmd/plmail writeback -account-id "$ACCOUNT_ID") 2>&1 | tail -2

echo "== the row after the pass (uid is the server's answer) =="
qi "SELECT m.id, m.mailbox_id, m.imap_uid, m.labels_touched_at IS NOT NULL AS move_pending FROM message m WHERE m.id = ${MESSAGE_ID}"
echo "-- server, after the pass --"
imap where

echo "== running the pass a second time moves nothing =="
(cd server && DATABASE_URL="$STACK_DSN" IMAP_HOST="$IMAP_HOST" IMAP_PORT="$IMAP_PORT" \
  IMAP_USER="$IMAP_USER" IMAP_PASSWORD="$IMAP_PASSWORD" IMAP_MAILBOX="$IMAP_DEST" \
  go run ./cmd/plmail writeback -account-id "$ACCOUNT_ID") 2>&1 | tail -1
imap where

echo "== moving it back to INBOX =="
move "$INBOX_ID"
(cd server && DATABASE_URL="$STACK_DSN" IMAP_HOST="$IMAP_HOST" IMAP_PORT="$IMAP_PORT" \
  IMAP_USER="$IMAP_USER" IMAP_PASSWORD="$IMAP_PASSWORD" IMAP_MAILBOX="$IMAP_DEST" \
  go run ./cmd/plmail writeback -account-id "$ACCOUNT_ID") 2>&1 | tail -1
qi "SELECT m.id, m.mailbox_id, m.imap_uid, m.labels_touched_at IS NOT NULL AS move_pending FROM message m WHERE m.id = ${MESSAGE_ID}"
imap where

echo "== deleting the test message =="
imap delete
PROOF_UID=""

echo "== what the write-back still owes =="
printf 'pending rows for account %s: %s\n' "$ACCOUNT_ID" \
  "$(q "SELECT count(*) FROM message WHERE account_id = ${ACCOUNT_ID} AND (labels_touched_at IS NOT NULL OR flags_touched_at IS NOT NULL)")"
echo "== proof done =="
