#!/usr/bin/env bash
# Put an archive back: the database into a database, the blobs into a volume.
#
#   scripts/restore.sh <archive.tar.gz> [database] [blob-volume]
#   PLMAIL_FORCE=1 scripts/restore.sh <archive> … to overwrite a target that is not empty
#
# WHAT IT REFUSES, AND WHY THOSE REFUSALS ARE THE POINT
# ────────────────────────────────────────────────────
# A restore is the one operation that can turn a recoverable outage into an
# unrecoverable one, so the defaults are the timid ones:
#
#   * the target database must not exist (or must be empty, with PLMAIL_FORCE=1).
#     Restoring over the live database of a running stack is a decision, not a
#     default.
#   * the target blob volume defaults to <project>_blobs_restored, never to the
#     volume the running server has mounted, and an existing non-empty volume
#     needs PLMAIL_FORCE=1 too.
#   * the archive is checksum-verified before the first write, so a truncated
#     tarball cannot half-restore a database.
#
# The database is restored with --single-transaction: either the whole dump
# lands or nothing does, which is what makes a failed restore retryable.
#
# THE ENCRYPTION KEY IS NOT IN THE ARCHIVE. server/internal/enc decrypts
# app-password and OAuth secrets with APP_ENCRYPTION_KEY, so a restore without
# that key gives a working stack whose stored credentials cannot be read. Keep
# the key somewhere else, and restore it into the compose environment by hand.

set -euo pipefail
cd "$(dirname "$0")"
. ./deploy-lib.sh

if [ $# -lt 1 ] || [ "$1" = -h ] || [ "$1" = --help ]; then
    sed -n '2,7p' "$0" | sed 's/^# \{0,1\}//'
    exit 1
fi

archive=$1
database=${2:-$PLMAIL_DB_NAME}
volume=${3:-${PLMAIL_COMPOSE_PROJECT}_blobs_restored}

plmail_check_identifier "$database"
plmail_check_identifier "$volume"
plmail_require_db_service

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

printf 'verifying %s\n' "$archive"
plmail_unpack_archive "$archive" "$work"

if plmail_db_exists "$database"; then
    existing=$(plmail_psql "$database" "select count(*) from information_schema.tables where table_schema = 'public'" || printf '1')
    if [ "$existing" = 0 ]; then
        plmail_drop_db "$database"
    elif [ "$PLMAIL_FORCE" = 1 ]; then
        printf 'replacing %s, as PLMAIL_FORCE=1 asks\n' "$database"
        plmail_drop_db "$database"
    else
        plmail_die "database '$database' already has $existing table(s); set PLMAIL_FORCE=1 to restore over it"
    fi
fi

if [ "$(plmail_volume_files "$volume")" != 0 ] && [ "$PLMAIL_FORCE" != 1 ]; then
    plmail_die "volume '$volume' is not empty; set PLMAIL_FORCE=1 to add files into it"
fi

printf 'restoring database into %s\n' "$database"
plmail_restore_database "${work}/db.dump" "$database"

printf 'restoring blobs into volume %s\n' "$volume"
plmail_restore_blobs "${work}/blobs.tar.gz" "$volume"

printf '\ntaken     %s from %s\n' \
    "$(plmail_manifest_get "${work}/manifest.txt" created_at)" \
    "$(plmail_manifest_get "${work}/manifest.txt" host)"
printf 'volume    %s (%s files, %s bytes)\n' "$volume" "$(plmail_blob_files "$volume")" "$(plmail_blob_bytes "$volume")"
printf '\nrows\n'
for table in $PLMAIL_DRILL_TABLES; do
    printf '  %-8s %7s  (backup said %s)\n' \
        "$table" \
        "$(plmail_table_count "$database" "$table")" \
        "$(plmail_manifest_get "${work}/manifest.txt" "count.${table}")"
done
printf '\nrestored. Point the server at it, then restore APP_ENCRYPTION_KEY by hand.\n'
