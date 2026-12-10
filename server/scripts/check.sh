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

step "live assertions on ${BASE}"
PLMAIL_ADDR="127.0.0.1:${PORT}" "$BIN" &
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

printf '\n'
if [ "$FAILED" -ne 0 ]; then
  printf 'CHECK FAILED\n'
  exit 1
fi
printf 'CHECK PASSED\n'
