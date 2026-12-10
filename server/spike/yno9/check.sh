#!/usr/bin/env bash
# P00 bakeoff check: proves github.com/yno9/go-jmapserver does dispatch, auth,
# the RFC 8620 envelope and result-reference substitution for us.
#
# Usage: server/spike/yno9/check.sh [port]
set -euo pipefail

PORT="${1:-18101}"
BASE="http://127.0.0.1:${PORT}"
FAILED=0

cd "$(dirname "$0")"

step() { printf '\n== %s ==\n' "$1"; }
fail() { printf 'FAIL: %s\n' "$1"; FAILED=1; }
ok()   { printf 'ok: %s\n' "$1"; }

step "build"
BIN="$(mktemp -d)/spike"
if go build -o "$BIN" . ; then ok "spike built"; else fail "spike build"; exit 1; fi

"$BIN" -addr "127.0.0.1:${PORT}" &
SERVER_PID=$!
trap 'kill "$SERVER_PID" 2>/dev/null || true; rm -rf "$(dirname "$BIN")"' EXIT

for _ in $(seq 1 50); do
  if curl -sf -o /dev/null "${BASE}/.well-known/jmap" 2>/dev/null; then break; fi
  curl -s -o /dev/null "${BASE}/.well-known/jmap" 2>/dev/null && break
  sleep 0.1
done

step "1. session without a credential"
code="$(curl -s -o /dev/null -w '%{http_code}' "${BASE}/.well-known/jmap" || true)"
if [ "$code" = "401" ]; then ok "401 without credential"; else fail "got ${code}, want 401"; fi

step "2. session with an app-password shape"
body="$(curl -s -H 'Authorization: Bearer me@example.com:plmail_spike' "${BASE}/.well-known/jmap" || true)"
if printf '%s' "$body" | grep -q 'urn:ietf:params:jmap:core' \
   && printf '%s' "$body" | grep -q '"accountId"\|"accounts"'; then
  ok "session carries capabilities and accounts"
else
  fail "session body: ${body:0:200}"
fi

step "3. two method calls with a result reference (#ids)"
resp="$(curl -s -X POST "${BASE}/jmap/api/" \
  -H 'Authorization: Bearer me@example.com:plmail_spike' \
  -H 'Content-Type: application/json' \
  -d '{"using":["urn:ietf:params:jmap:core","urn:ietf:params:jmap:mail"],"methodCalls":[["Email/query",{},"c1"],["Email/get",{"#ids":{"resultOf":"c1","name":"Email/query","path":"/ids"}},"c2"]]}' || true)"
if printf '%s' "$resp" | grep -q '"ids":\["M1","M2"\]' \
   && printf '%s' "$resp" | grep -q '"subject":"spike M1"' \
   && printf '%s' "$resp" | grep -q '"methodResponses"' \
   && printf '%s' "$resp" | grep -q '"sessionState"'; then
  ok "Email/get received the ids Email/query produced: reference resolved by the framework"
else
  fail "response: ${resp:0:400}"
fi

printf '\n'
if [ "$FAILED" -ne 0 ]; then printf 'BAKEOFF CHECK FAILED\n'; exit 1; fi
printf 'BAKEOFF CHECK PASSED\n'
