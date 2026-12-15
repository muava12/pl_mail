#!/usr/bin/env bash
# Regenerate server/db/schema.sql: the frozen DDL of the 248 Doctrine
# migrations, dumped as plain SQL so the Go server never needs PHP.
#
# Usage: server/scripts/make-schema.sh
#
# Starts a disposable Postgres 18 that belongs to this run (lib-stack.sh: own
# compose project and host port, so the shared playground stack on 54329 is never
# touched), runs the published plMail image once to migrate it, dumps the schema,
# then tears everything down.
set -euo pipefail

ROOT="$(cd "$(dirname "$0")/../.." && pwd)"
cd "$ROOT"

# shellcheck source=server/scripts/lib-stack.sh
source "$ROOT/server/scripts/lib-stack.sh"

OUT="server/db/schema.sql"

export APP_SECRET
APP_SECRET="$(openssl rand -hex 16)"
export APP_ENCRYPTION_KEY
APP_ENCRYPTION_KEY="$(openssl rand -base64 32)"

cleanup() {
  stack_stop
}
trap cleanup EXIT

echo '== starting db =='
stack_open "$ROOT"
echo "   compose project ${STACK_PROJECT} on port ${STACK_PORT}"

# The database is empty on purpose: the point of this script is to build the
# schema by running the migrations, so stack_open (not stack_start) applies none.
echo '== waiting for postgres =='
stack_wait

echo '== applying 248 migrations with the reference image =='
"${COMPOSE[@]}" run --rm --no-deps -T migrate

echo '== dumping schema =='
mkdir -p "$(dirname "$OUT")"
# pg_dump 18 opens the dump with `\restrict <token>` and closes it with
# `\unrestrict <token>`, and the token is random in every dump. Written as it
# comes out, a regeneration dirties two lines of schema.sql and nothing else, and
# the next person commits a diff that says nothing (#167). The two lines are
# psql's own: psql reads them and the wire protocol does not (the Go loader drops
# them, internal/testdb/schema.go). Pinning the token keeps the dump identical
# between two runs; the file stays loadable by psql, which reads any token it was
# given back.
pin_dump_token() {
  sed -E 's#^\\(un)?restrict .*$#\\\1restrict plmail-schema-dump#'
}
"${COMPOSE[@]}" exec -T db pg_dump -U app -d app --schema-only --no-owner --no-privileges \
  | pin_dump_token > "$OUT"

tables="$(grep -c '^CREATE TABLE' "$OUT" || true)"
indexes="$(grep -c '^CREATE .*INDEX' "$OUT" || true)"
extensions="$(grep -c '^CREATE EXTENSION' "$OUT" || true)"
echo "wrote ${OUT}: ${tables} tables, ${indexes} indexes, ${extensions} extensions, $(wc -l < "$OUT") lines"

echo '== verifying the dump applies to an empty database =='
"${COMPOSE[@]}" exec -T db psql -U app -d app -v ON_ERROR_STOP=1 -q -c 'CREATE DATABASE verify'
"${COMPOSE[@]}" exec -T db psql -U app -d verify -v ON_ERROR_STOP=1 -q < "$OUT" > /dev/null
applied_tables="$("${COMPOSE[@]}" exec -T db psql -U app -d verify -tAc \
  "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'" | tr -d '[:space:]')"
applied_exts="$("${COMPOSE[@]}" exec -T db psql -U app -d verify -tAc \
  "SELECT string_agg(extname, ',' ORDER BY extname) FROM pg_extension WHERE extname <> 'plpgsql'" | tr -d '[:space:]')"
applied_fns="$("${COMPOSE[@]}" exec -T db psql -U app -d verify -tAc \
  "SELECT count(*) FROM pg_proc p JOIN pg_namespace n ON n.oid = p.pronamespace WHERE n.nspname='public'" | tr -d '[:space:]')"
echo "verified: ${applied_tables} tables, extensions=${applied_exts}, ${applied_fns} public functions"

if [ "$applied_tables" != "$tables" ]; then
  echo "FAIL: dumped ${tables} tables but ${applied_tables} applied" >&2
  exit 1
fi
for want in pg_trgm btree_gist vector; do
  case ",${applied_exts}," in
    *",${want},"*) ;;
    *) echo "FAIL: extension ${want} missing after apply (${applied_exts})" >&2; exit 1 ;;
  esac
done
echo 'SCHEMA OK'
