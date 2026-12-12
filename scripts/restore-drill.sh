#!/usr/bin/env bash
# Prove a backup restores: unpack it into a throwaway database and volume, count
# what came back, compare with the source, then drop both.
#
#   scripts/restore-drill.sh [archive.tar.gz | --latest] [--keep]
#
# WHY THIS EXISTS AND NOT A CHECKLIST
# ───────────────────────────────────
# "We take backups" is a claim nobody can test until the day it matters, and a
# backup that has never been restored is a hypothesis. This script turns it into
# a measurement: the same pg_restore the restore.sh path runs, into a database
# named plmail_drill_<stamp> in the SAME cluster (so no new Postgres is needed),
# followed by a row-count comparison against the live source for message,
# mailbox, account and user, and a file-count and byte comparison for the blob
# volume. It prints a PASS or FAIL line and exits accordingly, which is what
# makes it usable from cron on the day #116 sets a cutover date.
#
# WHAT IT DOES NOT DO: it does not prove the restored stack SERVES mail, only
# that the bytes came back. The encryption key is not in the archive, so a
# restored app password cannot be read until the operator restores the key. Both
# limits are stated in docs/port/release.md rather than papered over here.
#
# THE LIVE STACK IS READ-ONLY HERE, with two exceptions that the drill owns: it
# creates and drops its own throwaway database and its own throwaway volume. It
# never writes to the live database, the live volume, or the running containers.
# The drill database lives in the cluster, so it shares the instance's disk and
# CPU for the length of the restore — minutes on a small mailbox, and it is
# stated in the release doc.

set -euo pipefail
cd "$(dirname "$0")"
. ./deploy-lib.sh

target=--latest
keep=0
while [ $# -gt 0 ]; do
    case "$1" in
        --latest)
            target=--latest
            shift
            ;;
        --keep)
            keep=1
            shift
            ;;
        -h | --help)
            sed -n '2,5p' "$0" | sed 's/^# \{0,1\}//'
            exit 0
            ;;
        *)
            target=$1
            shift
            ;;
    esac
done

plmail_require_db_service

if [ "$target" = --latest ]; then
    archive=$(ls -1t "${PLMAIL_BACKUP_DIR}"/plmail-"${PLMAIL_COMPOSE_PROJECT}"-*.tar.gz 2>/dev/null | head -1 || true)
    [ -n "$archive" ] || plmail_die "no archive in ${PLMAIL_BACKUP_DIR}; run scripts/backup.sh first"
else
    archive=$target
fi

stamp=$(date -u +%Y%m%dT%H%M%SZ | tr 'A-Z' 'a-z')
drill_db="plmail_drill_${stamp}"
drill_volume="plmail_drill_blobs_${stamp}"

work=$(mktemp -d)

cleanup() {
    local status=$?
    if [ "$keep" = 1 ]; then
        printf '\nkept for inspection: database %s, volume %s\n' "$drill_db" "$drill_volume"
    else
        plmail_drop_db "$drill_db" || true
        docker volume rm "$drill_volume" >/dev/null 2>&1 || true
        printf '\ndropped %s and volume %s\n' "$drill_db" "$drill_volume"
    fi
    rm -rf "$work"
    exit "$status"
}
trap cleanup EXIT

printf 'archive   %s\n' "$archive"
plmail_unpack_archive "$archive" "$work"
printf 'taken     %s from %s\n' \
    "$(plmail_manifest_get "${work}/manifest.txt" created_at)" \
    "$(plmail_manifest_get "${work}/manifest.txt" host)"
printf 'checksums verified\n'

printf '\nrestoring database into throwaway %s\n' "$drill_db"
plmail_restore_database "${work}/db.dump" "$drill_db"

printf 'restoring blobs into throwaway volume %s\n' "$drill_volume"
plmail_restore_blobs "${work}/blobs.tar.gz" "$drill_volume"

failures=0
printf '\n%-10s %10s %10s %6s\n' table source restored result
for table in $PLMAIL_DRILL_TABLES; do
    source_rows=$(plmail_table_count "$PLMAIL_DB_NAME" "$table")
    restored_rows=$(plmail_table_count "$drill_db" "$table")
    if [ "$source_rows" = "$restored_rows" ]; then
        result=ok
    else
        result=FAIL
        failures=$((failures + 1))
    fi
    printf '%-10s %10s %10s %6s\n' "$table" "$source_rows" "$restored_rows" "$result"
done

source_files=$(plmail_blob_files "$PLMAIL_BLOB_VOLUME")
source_bytes=$(plmail_blob_bytes "$PLMAIL_BLOB_VOLUME")
restored_files=$(plmail_blob_files "$drill_volume")
restored_bytes=$(plmail_blob_bytes "$drill_volume")
blob_result=ok
if [ "$source_files" != "$restored_files" ] || [ "$source_bytes" != "$restored_bytes" ]; then
    blob_result=FAIL
    failures=$((failures + 1))
fi
printf '%-10s %10s %10s %6s\n' blobs source restored "$blob_result"
printf '%-10s %10s %10s\n' '  files' "$source_files" "$restored_files"
printf '%-10s %10s %10s\n' '  bytes' "$source_bytes" "$restored_bytes"

# A row count cannot fall out of the sky: if the live source has drifted since
# the archive was taken, the comparison above is against a moving target and the
# operator needs to see it next to the PASS.
drift=0
for table in $PLMAIL_DRILL_TABLES; do
    was=$(plmail_manifest_get "${work}/manifest.txt" "count.${table}")
    now=$(plmail_table_count "$PLMAIL_DB_NAME" "$table")
    if [ -n "$was" ] && [ "$was" != "$now" ]; then
        printf 'note      %s was %s when the archive was taken, %s now\n' "$table" "$was" "$now"
        drift=1
    fi
done
if [ "$drift" = 0 ]; then
    printf '\nnote      source unchanged since the archive was taken\n'
fi

if [ "$failures" -gt 0 ]; then
    printf '\nDRILL FAIL  %s does not reproduce the source in box-03: %s mismatch(es)\n' "$(basename "$archive")" "$failures"
    exit 1
fi

printf '\nDRILL PASS  %s restores to the same counts as %s\n' "$(basename "$archive")" "$(hostname)"
printf 'not proven: that the restored stack serves mail, and the APP_ENCRYPTION_KEY, which is not in the archive\n'
