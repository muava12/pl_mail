#!/usr/bin/env bash
# One timestamped archive of everything a restore needs, from a running stack.
#
#   scripts/backup.sh [--keep N]
#
# WHAT IS IN THE ARCHIVE, AND WHY EACH MEMBER IS THERE
# ──────────────────────────────────────────────────
#   db.dump        pg_dump --format=custom of the app database: schema, data and
#                  the pgvector extension, restorable with pg_restore on its own.
#   blobs.tar.gz   the blob volume (attachment bytes, flat files named by SHA-256),
#                  tarred read-only. The database points at these files; a dump
#                  without them restores a mail server whose attachments are gone.
#   manifest.txt   what the archive was taken from: host, compose project, images,
#                  server version, and the row counts of the four tables a drill
#                  compares. Written before the dump, read by the drill as the
#                  baseline the backup promises.
#   sha256sums.txt checksums of the two payloads, verified on restore before
#                  anything is written to a database.
#
# WHY UTC FILE NAMES: two hosts, one operator, and a restore is done in a hurry.
# A local-time name cannot be ordered against a log line from another box.
#
# HOW IT STAYS SAFE TO RUN ON THE LIVE STACK: pg_dump takes only ACCESS SHARE
# locks, the blob volume is mounted read-only, and every write lands in a
# temporary directory that only becomes an archive once all four members exist.
# A failed run leaves no half-archive that someone restores from later.

set -euo pipefail
cd "$(dirname "$0")"
. ./deploy-lib.sh

while [ $# -gt 0 ]; do
    case "$1" in
        --keep)
            PLMAIL_KEEP=$2
            shift 2
            ;;
        --keep=*)
            PLMAIL_KEEP=${1#*=}
            shift
            ;;
        -h | --help)
            sed -n '2,9p' "$0" | sed 's/^# \{0,1\}//'
            exit 0
            ;;
        *)
            plmail_die "unknown argument: $1"
            ;;
    esac
done

plmail_check_identifier "$PLMAIL_DB_NAME"
plmail_require_db_service

stamp=$(date -u +%Y%m%dT%H%M%SZ)
name="plmail-${PLMAIL_COMPOSE_PROJECT}-${stamp}"
mkdir -p "$PLMAIL_BACKUP_DIR"
archive="${PLMAIL_BACKUP_DIR}/${name}.tar.gz"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

db_container=$(plmail_compose ps -q "$PLMAIL_DB_SERVICE")
app_container=$(plmail_compose ps -q plmail-go 2>/dev/null || true)

{
    printf 'created_at=%s\n' "$stamp"
    printf 'host=%s\n' "$(hostname)"
    printf 'compose_dir=%s\n' "$PLMAIL_COMPOSE_DIR"
    printf 'compose_project=%s\n' "$PLMAIL_COMPOSE_PROJECT"
    printf 'db_image=%s\n' "$(docker inspect --format '{{.Config.Image}}' "$db_container")"
    if [ -n "$app_container" ]; then
        printf 'app_image=%s\n' "$(docker inspect --format '{{.Config.Image}}' "$app_container")"
    fi
    printf 'postgres_version=%s\n' "$(plmail_pg_version "$PLMAIL_DB_NAME")"
    printf 'database=%s\n' "$PLMAIL_DB_NAME"
    printf 'database_user=%s\n' "$PLMAIL_DB_USER"
    printf 'blob_volume=%s\n' "$PLMAIL_BLOB_VOLUME"
    printf 'blob_files=%s\n' "$(plmail_blob_files "$PLMAIL_BLOB_VOLUME")"
    printf 'blob_bytes=%s\n' "$(plmail_blob_bytes "$PLMAIL_BLOB_VOLUME")"
    for table in $PLMAIL_DRILL_TABLES; do
        printf 'count.%s=%s\n' "$table" "$(plmail_table_count "$PLMAIL_DB_NAME" "$table")"
    done
} > "${work}/manifest.txt"

printf 'dumping %s (%s)\n' "$PLMAIL_DB_NAME" "$PLMAIL_COMPOSE_PROJECT"
plmail_compose exec -T "$PLMAIL_DB_SERVICE" \
    pg_dump --username "$PLMAIL_DB_USER" --dbname "$PLMAIL_DB_NAME" \
    --format=custom --compress=6 --no-owner --no-privileges \
    > "${work}/db.dump"
[ -s "${work}/db.dump" ] || plmail_die "pg_dump produced nothing"

printf 'archiving blob volume %s\n' "$PLMAIL_BLOB_VOLUME"
docker run --rm --volume "${PLMAIL_BLOB_VOLUME}:/blobs:ro" "$(plmail_helper_image)" \
    tar -czf - -C /blobs . > "${work}/blobs.tar.gz"

( cd "$work" && sha256sum db.dump blobs.tar.gz > sha256sums.txt )
tar -czf "$archive" -C "$work" db.dump blobs.tar.gz manifest.txt sha256sums.txt

members=$(tar -tzf "$archive" | wc -l | tr -d ' ')
[ "$members" = 4 ] || plmail_die "$archive does not hold its four members; delete it"

# Retention runs last and only touches files this script named. Deleting an
# archive is the one destructive thing here, so it is bounded: only in
# $PLMAIL_BACKUP_DIR, only the plmail-<project>-*.tar.gz pattern, and never the
# one just written.
removed=0
if [ "$PLMAIL_KEEP" -gt 0 ]; then
    while IFS= read -r old; do
        [ "$old" = "$archive" ] && continue
        printf 'retention: removing %s\n' "$(basename "$old")"
        rm -f "$old"
        removed=$((removed + 1))
    done < <(ls -1t "${PLMAIL_BACKUP_DIR}"/plmail-"${PLMAIL_COMPOSE_PROJECT}"-*.tar.gz 2>/dev/null | tail -n +"$((PLMAIL_KEEP + 1))")
fi

printf '\narchive  %s\n' "$archive"
printf 'bytes    %s\n' "$(stat -c %s "$archive")"
printf 'members  db.dump blobs.tar.gz manifest.txt sha256sums.txt\n'
printf 'kept     %s archive(s) in %s (retention %s, removed %s)\n' \
    "$(ls -1 "${PLMAIL_BACKUP_DIR}"/plmail-"${PLMAIL_COMPOSE_PROJECT}"-*.tar.gz | wc -l | tr -d ' ')" \
    "$PLMAIL_BACKUP_DIR" "$PLMAIL_KEEP" "$removed"
printf '\nrows\n'
sed -n 's/^count\.\([a-z_]*\)=/  \1 /p' "${work}/manifest.txt"
