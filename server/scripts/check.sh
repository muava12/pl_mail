#!/usr/bin/env bash
# Deterministic check for the Go server: format, vet, the tests, and the live
# assertions on a real listening process against a real Postgres.
#
# Usage: server/scripts/check.sh [port]
# Every step runs, and the exit code says whether any of them failed.
#
# THIS IS THE ONE COMMAND THAT RUNS THE SQL SUITES (#178). They live behind
# `//go:build integration`, and a plain `go test ./...` compiles them out without
# saying so: with no -v, go test prints one "ok" line per package and nothing the
# test binary printed. A command that cannot report what it skipped cannot be
# trusted to have run it. So this script starts a database, exports its DSN, runs
# `go test -tags integration -count=1 -v ./...`, and fails when any test skipped.
# `server/internal/testdb` reads that DSN; nothing here names a port.
#
# The live assertions need a database: the server refuses to start without one
# (`no DSN: pass one or set DATABASE_URL`) and its session route verifies the app
# password against the frozen api_token table. This script therefore starts a
# database of its own (lib-stack.sh: own compose project, own port), seeds one
# user with one app password, and removes only what it created. The shared
# playground stack on 54329 is never read, written or stopped (#55).
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT/server"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

# 18099 was the old fixed port; a run now takes a free one unless it is named.
PORT="${1:-$(stack_free_port)}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
FAILED=0
# One app password for the run, hashed the way the server hashes it: only the
# SHA-256 hex is stored, never the secret.
APP_TOKEN="plmail_check_$$"
APP_HASH="$(printf '%s' "$APP_TOKEN" | sha256sum | cut -d' ' -f1)"

step() { printf '\n== %s ==\n' "$1"; }
fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }

cleanup() {
  [ -n "${SERVER_PID:-}" ] && kill "$SERVER_PID" 2>/dev/null || true
  [ -n "${SERVER_PID:-}" ] && wait "$SERVER_PID" 2>/dev/null || true
  stack_stop
  rm -f "${TEST_LOG:-}" "${SERVER_LOG:-}" /tmp/check_healthz.$$ /tmp/check_hdr.$$ /tmp/check_view.$$ \
        /tmp/check_folders.$$ /tmp/check_ops.$$ /tmp/check_nope.$$
  rm -rf "$(dirname "$BIN")"
}
trap cleanup EXIT

step "gofmt"
unformatted="$(gofmt -l . || true)"
if [ -n "$unformatted" ]; then
  fail "gofmt needed on: ${unformatted}"
else
  ok "all files formatted"
fi

step "go vet (the tag included, so the SQL suites are vetted too)"
if go vet -tags integration ./... ; then ok "vet clean"; else fail "go vet reported problems"; fi

step "database"
if stack_start "$ROOT"; then
  ok "this run's database on port ${STACK_PORT} (project ${STACK_PROJECT}), ${STACK_TABLES} tables"
else
  fail "could not start a database; the suites below cannot run"
  printf '\nCHECK FAILED\n'
  exit 1
fi

step "go test (unit tests and the SQL suites, against this run's database)"
TEST_LOG="$(mktemp)"
if DATABASE_URL="$STACK_DSN" go test -tags integration -count=1 -v ./... >"$TEST_LOG" 2>&1; then
  # The harness prints this line only when it found no database of its own. A
  # test that skips for a reason of its own (internal/auth's keyless path does,
  # by design, when the tag injects a key) is not this script's business.
  if grep -q '^testdb: ' "$TEST_LOG"; then
    fail "the suite found no database although this script started one:"
    grep '^testdb: ' "$TEST_LOG" | head -5
  else
    ok "every SQL suite ran against this run's database"
  fi
else
  fail "go test failed; the end of its output:"
  tail -40 "$TEST_LOG"
fi

step "build"
if go build -o "$BIN" ./cmd/plmail ; then ok "binary built"; else fail "build failed"; fi

step "web build"
if [ ! -d ../web/node_modules ]; then
  if (cd ../web && npm install --no-audit --no-fund >/dev/null 2>&1); then ok "web deps installed"; else fail "npm install in web/"; fi
fi
if (cd ../web && npm run build >/dev/null 2>&1); then ok "react bundle built"; else fail "vite build in web/"; fi

# One user with a verified app password: the session route reads the api_token
# row, so the assertion below proves the real authentication path, not a shape.
stack_psql "
INSERT INTO \"user\" (email, roles, password, name_first, name_last, created_at, updated_at)
VALUES ('check@plmail.test', '[\"ROLE_USER\"]'::json, 'x', 'Check', 'Run', now(), now());
INSERT INTO account (username, email, auth_type, created_at, updated_at, usr_id, is_primary,
                     graph_delta_links, incoming_protocol)
SELECT 'check@plmail.test', 'check@plmail.test', 'password', now(), now(), id, true, '{}', 'imap'
FROM \"user\" WHERE email = 'check@plmail.test';
INSERT INTO api_token (name, token_hash, hint, created_at, updated_at, usr_id)
SELECT 'check', '${APP_HASH}', 'check', now(), now(), id FROM \"user\" WHERE email = 'check@plmail.test';
" >/dev/null
ok "seeded check@plmail.test with one app password"

step "live assertions on ${BASE}"

# The bundle this run serves is a copy of dist, taken after this run's build:
# two runs in one checkout share web/, and a build empties the out dir, so the
# server of the other run would serve a directory that is being rewritten (#235).
WEBROOT="$(dirname "$BIN")/webroot"
cp -R ../web/dist "$WEBROOT"
SERVER_LOG="$(mktemp)"

start_server() {
  : >"$SERVER_LOG"
  DATABASE_URL="$STACK_DSN" PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$WEBROOT" \
    "$BIN" >>"$SERVER_LOG" 2>&1 &
  SERVER_PID=$!
}

# alive is whether this run's process still exists. A process that died says why
# in the log: a port another process holds is the usual reason (#235).
alive() { kill -0 "$SERVER_PID" 2>/dev/null; }

# announced is whether THIS RUN's process says it listens on this run's address.
# The line is the server's own, so a port another process holds cannot answer it.
announced() {
  grep -q "plmail listening on 127.0.0.1:${PORT} " "$SERVER_LOG"
}

# ready is alive, announced, and answering. A process that bound the port is the
# process that answers it, so all three together mean the server below is this
# run's and not the one of another run that took the port first (#235).
ready() {
  if ! alive; then return 1; fi
  if ! announced; then return 1; fi
  curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null
}

# wait_for_server answers 0 ready, 1 timed out, 2 the process is gone. The
# assertions below read a page, so a server that never came up must be reported
# as that, not as a page that failed to carry an attribute.
wait_for_server() {
  local _
  for _ in $(seq 1 300); do
    if ready; then return 0; fi
    if ! alive; then return 2; fi
    sleep 0.1
  done
  return 1
}

# A named port is used as given; a free one is taken again when this run lost the
# small window between asking for it and binding it.
start_server
if wait_for_server; then
  ok "this run's server is up on ${BASE}"
else
  if [ "$#" -eq 0 ]; then
    for attempt in 2 3; do
      PORT="$(stack_free_port)"
      BASE="http://127.0.0.1:${PORT}"
      start_server
      if wait_for_server; then
        ok "this run's server is up on ${BASE} (attempt ${attempt})"
        break
      fi
    done
  fi
  if ! ready; then
    fail "the server this run started never answered on ${BASE}; its log:"
    tail -20 "$SERVER_LOG"
    # Nothing on that port is this run's to assert. Reading it anyway is how a
    # failure turns into "shell body: <another server's page>" (#167, #235).
    printf '\nCHECK FAILED\n'
    exit 1
  fi
fi

# 1. healthz returns 200 and the body "ok"
code="$(curl -s -o /tmp/check_healthz.$$ -w '%{http_code}' "${BASE}/healthz" || true)"
body="$(cat /tmp/check_healthz.$$ 2>/dev/null || true)"
rm -f /tmp/check_healthz.$$
if [ "$code" = "200" ] && [ "$body" = "ok" ]; then
  ok "GET /healthz -> 200 ok"
else
  fail "GET /healthz -> ${code} body=${body}"
fi

# 2. session without a credential is a 401 problem+json with a challenge
code="$(curl -s -o /dev/null -w '%{http_code}' -D /tmp/check_hdr.$$ "${BASE}/.well-known/jmap" || true)"
ctype="$(grep -i '^content-type:' /tmp/check_hdr.$$ | tr -d '\r' | head -1 || true)"
challenge="$(grep -ci '^www-authenticate:' /tmp/check_hdr.$$ || true)"
rm -f /tmp/check_hdr.$$
if [ "$code" = "401" ] && [ "$challenge" -ge 1 ] && printf '%s' "$ctype" | grep -qi 'application/problem+json'; then
  ok "GET /.well-known/jmap without auth -> 401 problem+json + challenge"
else
  fail "unauthenticated session -> ${code} ${ctype}"
fi

# 3. session with an app password returns a usable Session object. The password
# is the one seeded above: the server verifies it against api_token, so a made-up
# `plmail_` shape is a 401 and this assertion would prove nothing.
#
# The apiUrl is absolute, because RFC 8620 section 2 requires a URL and the JMAP
# library builds it from the listen address. The assertion used to require the
# relative "/jmap/api", which the server has never answered: the server is right
# here and the expectation was wrong.
body="$(curl -s -u "check@plmail.test:${APP_TOKEN}" "${BASE}/.well-known/jmap" || true)"
if printf '%s' "$body" | grep -qE '"apiUrl":"https?://[^"]*/jmap/api/?"' \
   && printf '%s' "$body" | grep -q 'urn:ietf:params:jmap:core'; then
  ok "session with app password carries apiUrl and core capability"
else
  fail "session body missing apiUrl or core capability: ${body:0:200}"
fi

# 4. the shell is painted by Go with the theme already applied
page="$(curl -s -b 'plmail_theme=dark' "${BASE}/threads" || true)"
if printf '%s' "$page" | grep -q 'data-theme="dark"' \
   && printf '%s' "$page" | grep -q 'data-density="' \
   && printf '%s' "$page" | grep -q 'data-font-scale="' \
   && printf '%s' "$page" | grep -qE '<script type="module" src="/assets/[^"]+\.js"'; then
  ok "GET /threads paints data-theme=dark, density and font scale, and points at the built bundle"
else
  fail "shell body: ${page:0:300}"
fi

# 5. the view routes read one person's mail, so they refuse an anonymous request.
# The account and the session cookie are the auth slice's; the calendar and the
# search box are the only routes that would otherwise answer without one.
for path in "/api/calendar/events" "/api/mail/search?q=invoice" "/api/mail/folders" "/api/accounts" \
            "/api/mail/sidebar/accounts" "/api/mail/writeback"; do
  code="$(curl -s -o /tmp/check_view.$$ -w '%{http_code}' "${BASE}${path}" || true)"
  body="$(cat /tmp/check_view.$$ 2>/dev/null || true)"
  rm -f /tmp/check_view.$$
  if [ "$code" = "401" ] && printf '%s' "$body" | grep -q '"error"'; then
    ok "GET ${path%%\?*} without a session -> 401 JSON"
  else
    fail "GET ${path} without a session -> ${code} ${body:0:120}"
  fi
done

# 5b. The folder writes are the browser's half of Mailbox/set (#88), and the
# accounts routes are Settings → Accounts (#93): both refuse an anonymous request
# before they read anything. A POST and a DELETE name the ones that would
# otherwise write, and the connection test would otherwise dial a mail server.
for pair in "POST /api/calendar/events" "PUT /api/calendar/events/1" "DELETE /api/calendar/events/1" \
              "POST /api/mail/folders" "PUT /api/mail/folders/1" "DELETE /api/mail/folders/1" \
              "POST /api/accounts" "PUT /api/accounts/1" "DELETE /api/accounts/1" \
              "POST /api/accounts/check" "POST /api/mail/sidebar/account-expanded" \
              "POST /api/mail/writeback"; do
  method="${pair%% *}"
  path="${pair#* }"
  code="$(curl -s -o /tmp/check_folders.$$ -w '%{http_code}' -X "$method" "${BASE}${path}" \
    -H 'Content-Type: application/json' -d '{"name":"Nope"}' || true)"
  body="$(cat /tmp/check_folders.$$ 2>/dev/null || true)"
  rm -f /tmp/check_folders.$$
  if [ "$code" = "401" ] && printf '%s' "$body" | grep -q '"error"'; then
    ok "${method} ${path} without a session -> 401 JSON"
  else
    fail "${method} ${path} without a session -> ${code} ${body:0:120}"
  fi
done

# 5c. The operator routes answer for the whole instance, and the self test dials
# every mail server it holds: that is the last thing an anonymous request may
# start, so both refuse before reading anything (#95).
for path in "/api/admin/queue" "/api/admin/selftest"; do
  code="$(curl -s -o /tmp/check_ops.$$ -w '%{http_code}' "${BASE}${path}" || true)"
  body="$(cat /tmp/check_ops.$$ 2>/dev/null || true)"
  rm -f /tmp/check_ops.$$
  if [ "$code" = "401" ] && printf '%s' "$body" | grep -q '"error"'; then
    ok "GET ${path} without a session -> 401 JSON"
  else
    fail "GET ${path} without a session -> ${code} ${body:0:120}"
  fi
done

# 6. API paths never fall through to the HTML shell. The JMAP surface proves the
# credential before it routes (#30), so an anonymous /jmap/ path is a 401 rather
# than a 404: either is fine, the app shell is not.
code="$(curl -s -o /tmp/check_nope.$$ -w '%{http_code}' "${BASE}/jmap/nope" || true)"
body="$(head -c 200 /tmp/check_nope.$$ 2>/dev/null || true)"
rm -f /tmp/check_nope.$$
if { [ "$code" = "401" ] || [ "$code" = "404" ]; } && ! printf '%s' "$body" | grep -qi 'data-theme\|<!doctype html'; then
  ok "GET /jmap/nope -> ${code}, not the shell"
else
  fail "GET /jmap/nope -> ${code}, want 401 or 404 and not the shell: ${body:0:120}"
fi

printf '\n'
if [ "$FAILED" -ne 0 ]; then
  printf 'CHECK FAILED\n'
  exit 1
fi
printf 'CHECK PASSED\n'
