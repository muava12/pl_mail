#!/usr/bin/env bash
# Deterministic check for the Go server: format, vet, unit tests, and the three
# live assertions on a real listening process.
#
# Usage: server/scripts/check.sh [port]
# Exits non-zero on the first failure and prints what failed.
set -euo pipefail

PORT="${1:-18099}"
BASE="http://127.0.0.1:${PORT}"
BIN="$(mktemp -d)/plmail"
FAILED=0

cd "$(dirname "$0")/.."

step() { printf '\n== %s ==\n' "$1"; }
fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }

step "gofmt"
unformatted="$(gofmt -l . || true)"
if [ -n "$unformatted" ]; then
  fail "gofmt needed on: ${unformatted}"
else
  ok "all files formatted"
fi

step "go vet"
if go vet ./... ; then ok "vet clean"; else fail "go vet reported problems"; fi

step "go test"
if go test ./... ; then ok "unit tests pass"; else fail "unit tests failed"; fi

step "build"
if go build -o "$BIN" ./cmd/plmail ; then ok "binary built"; else fail "build failed"; fi

step "web build"
if [ ! -d ../web/node_modules ]; then
  if (cd ../web && npm install --no-audit --no-fund >/dev/null 2>&1); then ok "web deps installed"; else fail "npm install in web/"; fi
fi
if (cd ../web && npm run build >/dev/null 2>&1); then ok "react bundle built"; else fail "vite build in web/"; fi

step "live assertions on ${BASE}"
PLMAIL_ADDR="127.0.0.1:${PORT}" PLMAIL_WEBROOT="$(cd ../web/dist && pwd)" "$BIN" &
SERVER_PID=$!
trap 'kill "$SERVER_PID" 2>/dev/null || true; wait "$SERVER_PID" 2>/dev/null || true; rm -rf "$(dirname "$BIN")"' EXIT

for _ in $(seq 1 50); do
  if curl -sf -o /dev/null "${BASE}/healthz" 2>/dev/null; then break; fi
  sleep 0.1
done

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

# 3. session with an app-password shape returns a usable Session object
body="$(curl -s -H 'Authorization: Bearer plmail_check' "${BASE}/.well-known/jmap" || true)"
if printf '%s' "$body" | grep -q '"apiUrl":"/jmap/api"' \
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
for path in "/api/calendar/events" "/api/mail/search?q=invoice"; do
  code="$(curl -s -o /tmp/check_view.$$ -w '%{http_code}' "${BASE}${path}" || true)"
  body="$(cat /tmp/check_view.$$ 2>/dev/null || true)"
  rm -f /tmp/check_view.$$
  if [ "$code" = "401" ] && printf '%s' "$body" | grep -q '"error"'; then
    ok "GET ${path%%\?*} without a session -> 401 JSON"
  else
    fail "GET ${path} without a session -> ${code} ${body:0:120}"
  fi
done

# 6. API paths never fall through to the HTML shell
code="$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/jmap/nope" || true)"
if [ "$code" = "404" ]; then
  ok "GET /jmap/nope -> 404, not the shell"
else
  fail "GET /jmap/nope -> ${code}, want 404"
fi

printf '\n'
if [ "$FAILED" -ne 0 ]; then
  printf 'CHECK FAILED\n'
  exit 1
fi
printf 'CHECK PASSED\n'
