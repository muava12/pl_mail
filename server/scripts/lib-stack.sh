#!/usr/bin/env bash
# A Postgres that belongs to one script run, and to nothing else.
#
# compose.go-port.yaml carries `name: plmail-go-port`, and the playground stack
# on port 54329 uses it. Other agents keep their work in that database, so a
# check script must never stop it: `down -v` against the shared project is what
# wiped another agent's import twice (#55).
#
# Each run therefore gets its own compose project name and its own host port, and
# cleanup removes only that project. Sourced, never executed:
#
#   source "$(dirname "$0")/lib-stack.sh"
#   stack_start "$ROOT"      # sets COMPOSE, STACK_PROJECT, STACK_PORT, STACK_DSN
#   stack_psql 'SELECT 1'    # one query against this run's database
#   trap stack_stop EXIT     # removes this run's container and volume only
#
# A caller that builds the schema itself takes stack_open and stack_wait
# instead of stack_start, and gets an empty database.

# stack_free_port asks the kernel for a port nobody holds. There is a small
# window before compose binds it; stack_start retries on a fresh port when it
# loses that race.
stack_free_port() {
  python3 - <<'PY'
import socket
s = socket.socket()
s.bind(("127.0.0.1", 0))
print(s.getsockname()[1])
s.close()
PY
}

# stack_project refuses the shared project name: a run that answered to it could
# remove somebody else's database.
stack_project() {
  local name="$1"
  if [ -z "$name" ] || [ "$name" = "plmail-go-port" ]; then
    printf 'refusing compose project %q: it is the shared playground stack\n' "$name" >&2
    return 1
  fi
  printf '%s' "$name"
}

# stack_open gives this run a compose project and a host port of its own, and
# starts `db` on it. It applies no schema: a caller that migrates the database
# itself (make-schema.sh) needs it empty. Sets COMPOSE, STACK_PROJECT,
# STACK_FILE, STACK_PORT and STACK_DSN.
stack_open() {
  local root="$1"
  STACK_PROJECT="$(stack_project "${PLMAIL_STACK_PROJECT:-plmail-check-$$-$(date +%s%N)}")" || return 1
  STACK_FILE="$root/compose.go-port.yaml"
  export PLMAIL_PG_PORT
  local fixed_port="${PLMAIL_PG_PORT:-}"
  local attempt
  for attempt in 1 2 3; do
    STACK_PORT="${fixed_port:-$(stack_free_port)}"
    PLMAIL_PG_PORT="$STACK_PORT"
    COMPOSE=(docker compose -p "$STACK_PROJECT" -f "$STACK_FILE")
    if "${COMPOSE[@]}" up -d db >/dev/null 2>&1; then
      break
    fi
    if [ "$attempt" = 3 ]; then
      printf 'could not start a database on port %s\n' "$STACK_PORT" >&2
      return 1
    fi
  done
  STACK_DSN="postgres://app:app@127.0.0.1:${STACK_PORT}/app?sslmode=disable"
}

# stack_wait returns once this run's database accepts a real query.
stack_wait() {
  local _
  for _ in $(seq 1 90); do
    if "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc 'SELECT 1' >/dev/null 2>&1; then
      return 0
    fi
    sleep 1
  done
  printf 'database on port %s did not accept queries in 90s\n' "$STACK_PORT" >&2
  return 1
}

# stack_start is a database of this run's own, with the frozen DDL in place.
stack_start() {
  local root="$1"
  stack_open "$root" || return 1
  stack_wait || return 1
  stack_apply_schema "$root"
}

# stack_apply_schema loads the frozen DDL into a database that has none. The Go
# server never creates tables, so a client's own schema has to be there first.
stack_apply_schema() {
  local root="$1"
  local tables
  tables="$(stack_psql "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'" | tr -d '[:space:]')"
  if [ "${tables:-0}" -lt 90 ]; then
    "${COMPOSE[@]}" exec -T db psql -U app -d app -v ON_ERROR_STOP=1 -q < "$root/server/db/schema.sql" >/dev/null
    tables="$(stack_psql "SELECT count(*) FROM information_schema.tables WHERE table_schema='public' AND table_type='BASE TABLE'" | tr -d '[:space:]')"
  fi
  STACK_TABLES="$tables"
}

# stack_psql runs one query on this run's database and prints the result.
stack_psql() {
  "${COMPOSE[@]}" exec -T db psql -U app -d app -tAc "$1"
}

# stack_stop removes this run's container and volume, and only that. It is safe
# to call when the run never started, and twice.
stack_stop() {
  if [ -n "${STACK_PROJECT:-}" ] && [ "${STACK_PROJECT}" != "plmail-go-port" ]; then
    docker compose -p "$STACK_PROJECT" -f "${STACK_FILE}" \
      down -v --remove-orphans >/dev/null 2>&1 || true
    STACK_PROJECT=""
  fi
}
