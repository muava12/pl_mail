#!/usr/bin/env bash
# What the backup, restore and restore-drill scripts share.
#
# WHY A LIBRARY AND NOT THREE SELF-CONTAINED SCRIPTS
# ─────────────────────────────────────────────────
# The restore path is the one that has to be right: it is the path nobody
# exercises until the day the data is gone. Two copies of it (one in restore.sh,
# one in restore-drill.sh) means the drill proves a code path the operator never
# runs, which is the failure mode the drill exists to prevent. So there is one
# implementation of "unpack the archive", "put the dump into a database" and
# "put the blobs into a volume", here, and both scripts call it.
#
# THE DEFAULTS ARE THE box-03 DEPLOYMENT, EVERY ONE OVERRIDABLE
# ─────────────────────────────────────────────────────────────
# /data/home/appdata/plmail-go is the throwaway proof stack (#39) that runs the
# Go server against its own Postgres 18 + pgvector (compose project
# plmail-go-t39, volumes pgdata and blobs). Every value below can come from the
# environment instead, so the same scripts serve the real deployment when #116
# cuts over without an edit.
#
# NO SECRET IS READ, PRINTED OR COPIED HERE
# ──────────────────────────────────────────
# The Postgres images authenticate the local socket as trust, so `psql` and
# `pg_dump` inside the database container need no password, which is why none of
# this touches .env. APP_ENCRYPTION_KEY is deliberately absent from the archive:
# a dump of encrypted rows without the key is useless to a thief, and an archive
# without the key is useless to a restore, so the key is backed up separately by
# the operator (docs/port/release.md says how).

set -euo pipefail

PLMAIL_COMPOSE_DIR=${PLMAIL_COMPOSE_DIR:-/data/home/appdata/plmail-go}
PLMAIL_COMPOSE_PROJECT=${PLMAIL_COMPOSE_PROJECT:-plmail-go-t39}
PLMAIL_DB_SERVICE=${PLMAIL_DB_SERVICE:-db}
PLMAIL_DB_NAME=${PLMAIL_DB_NAME:-app}
PLMAIL_DB_USER=${PLMAIL_DB_USER:-app}
PLMAIL_BLOB_VOLUME=${PLMAIL_BLOB_VOLUME:-${PLMAIL_COMPOSE_PROJECT}_blobs}
PLMAIL_BACKUP_DIR=${PLMAIL_BACKUP_DIR:-${PLMAIL_COMPOSE_DIR}/backups}
PLMAIL_KEEP=${PLMAIL_KEEP:-7}
PLMAIL_FORCE=${PLMAIL_FORCE:-0}

# The four tables the drill compares. They are what a mail server is: who may
# log in, what mailboxes exist, and the messages in them. A restore that
# resurrects the schema but loses the messages has restored nothing.
PLMAIL_DRILL_TABLES=${PLMAIL_DRILL_TABLES:-message mailbox account user}

plmail_die() {
    printf 'error: %s\n' "$*" >&2
    exit 1
}

# Every name that reaches SQL is checked first, because the scripts interpolate
# database and table names into statements. Nothing here is operator-typed at
# run time except an override, and an override should not be able to end a
# statement.
plmail_check_identifier() {
    case "$1" in
        '' | [!a-z_]* | *[!a-z0-9_]*)
            plmail_die "'$1' is not a plain lower-case identifier (a-z, 0-9, _)"
            ;;
    esac
}

plmail_compose() {
    docker compose \
        --project-directory "$PLMAIL_COMPOSE_DIR" \
        --file "${PLMAIL_COMPOSE_DIR}/compose.yaml" \
        --project-name "$PLMAIL_COMPOSE_PROJECT" \
        "$@"
}

# The database container has to be up: nothing below can start it, and starting
# it is not this tool's business.
plmail_require_db_service() {
    local id
    id=$(plmail_compose ps -q "$PLMAIL_DB_SERVICE" 2>/dev/null || true)
    [ -n "$id" ] || plmail_die "no container for service '$PLMAIL_DB_SERVICE' in ${PLMAIL_COMPOSE_DIR} (project ${PLMAIL_COMPOSE_PROJECT})"
    [ "$(docker inspect --format '{{.State.Running}}' "$id")" = true ] \
        || plmail_die "container for '$PLMAIL_DB_SERVICE' is not running; these scripts never start it"
}

# An image that already exists on this host, so a backup never depends on a
# registry being reachable. The database image carries a shell, tar and sha256sum.
plmail_helper_image() {
    docker inspect --format '{{.Config.Image}}' "$(plmail_compose ps -q "$PLMAIL_DB_SERVICE")"
}

# psql inside the database container, tuples only: `plmail_psql <database> <sql>`.
plmail_psql() {
    plmail_compose exec -T "$PLMAIL_DB_SERVICE" \
        psql --no-psqlrc --set ON_ERROR_STOP=1 --username "$PLMAIL_DB_USER" --dbname "$1" --tuples-only --no-align --command "$2"
}

plmail_table_count() {
    plmail_psql "$1" "select count(*) from \"$2\""
}

plmail_db_exists() {
    plmail_psql postgres "select count(*) from pg_database where datname = '$1'" | grep -qx 1
}

plmail_create_db() {
    plmail_compose exec -T "$PLMAIL_DB_SERVICE" createdb --username "$PLMAIL_DB_USER" "$1"
}

# DROP DATABASE cannot run inside a transaction block, so it goes as a bare
# statement with autocommit, against the maintenance database.
plmail_drop_db() {
    plmail_psql postgres "DROP DATABASE IF EXISTS \"$1\"" >/dev/null
}

plmail_blob_files() {
    docker run --rm --volume "$1:/blobs:ro" "$(plmail_helper_image)" sh -c 'find /blobs -type f | wc -l' | tr -d ' '
}

# Bytes of the payload, not of the volume bookkeeping: the same measurement is
# taken before and after a restore, so `du` including the root directory entry
# cancels out.
plmail_blob_bytes() {
    docker run --rm --volume "$1:/blobs:ro" "$(plmail_helper_image)" du -sb /blobs | cut -f1
}

plmail_volume_files() {
    docker volume inspect "$1" >/dev/null 2>&1 || { printf '0'; return; }
    plmail_blob_files "$1"
}

plmail_pg_version() {
    plmail_psql "$1" 'show server_version'
}

# The archive is the unit that gets restored, so it is verified as a whole:
# members by name, then the checksums the backup wrote inside it. A truncated
# tarball fails here, before anything writes to a database.
plmail_unpack_archive() {
    local archive=$1 into=$2 member
    [ -f "$archive" ] || plmail_die "no such archive: $archive"
    mkdir -p "$into"
    tar -xzf "$archive" -C "$into" || plmail_die "$archive does not unpack; it is truncated or not one of ours"
    for member in db.dump blobs.tar.gz manifest.txt sha256sums.txt; do
        [ -f "${into}/${member}" ] || plmail_die "$archive has no ${member}; not a plMail backup"
    done
    ( cd "$into" && sha256sum --check --strict sha256sums.txt ) \
        || plmail_die "checksums in $archive do not match its members; do not restore from it"
}

plmail_manifest_get() {
    local file=$1 key=$2
    sed -n "s/^${key}=//p" "$file" | head -1
}

plmail_restore_database() {
    local dump=$1 database=$2
    plmail_check_identifier "$database"
    # createdb rather than `CREATE DATABASE` in the psql call: the shell script
    # has the command, and it fails loudly when the name is taken.
    plmail_create_db "$database" || plmail_die "could not create database '$database'; does it already exist?"
    plmail_compose exec -T "$PLMAIL_DB_SERVICE" \
        pg_restore --username "$PLMAIL_DB_USER" --dbname "$database" \
        --no-owner --no-privileges --exit-on-error --single-transaction \
        < "$dump" \
        || plmail_die "pg_restore into '$database' failed"
}

plmail_restore_blobs() {
    local tarball=$1 volume=$2
    plmail_check_identifier "$volume"
    docker volume create "$volume" >/dev/null
    docker run --rm --interactive --volume "${volume}:/blobs" "$(plmail_helper_image)" \
        tar -xzf - -C /blobs < "$tarball" \
        || plmail_die "could not extract the blob archive into volume '$volume'"
}
