#!/usr/bin/env bash
# Run one plMail maintenance job the way a timer runs it: dated log, rotation,
# and an alert when the job fails.
#
#   ops/run-scheduled.sh backup   -> scripts/backup.sh
#   ops/run-scheduled.sh drill    -> scripts/restore-drill.sh --latest
#
# WHY A WRAPPER AND NOT StandardOutput=append: the run log has to carry a start
# line, an exit status and a rotated predecessor. A job that writes its own
# output cannot state that it failed to write any.
#
# THE ALERT IS NOT THE JOB'S EXIT CODE: a failed alert never turns a good backup
# into a failed unit, and a failed backup always turns into an alert attempt.
#
# Exit status is the job's, so `systemctl start` and the timer both see the truth.

set -uo pipefail

APP_DIR=${PLMAIL_APP_DIR:-/data/home/appdata/plmail-go}
LOG_DIR=${PLMAIL_LOG_DIR:-${APP_DIR}/backups}
LOG=${LOG_DIR}/run.log
ALERT_LOG=${LOG_DIR}/alerts.log
MAX_BYTES=${PLMAIL_LOG_MAX_BYTES:-5242880}

job=${1:-}
case "$job" in
    backup)
        script="${APP_DIR}/scripts/backup.sh"
        arguments=()
        ;;
    drill)
        script="${APP_DIR}/scripts/restore-drill.sh"
        arguments=(--latest)
        ;;
    *)
        printf 'usage: %s backup|drill\n' "$0" >&2
        exit 2
        ;;
esac

mkdir -p "$LOG_DIR"

# Rotation keeps one predecessor per log, and only when the live file is over
# the cap, so a quiet week does not spend inodes on empty generations.
rotate() {
    local file=$1 size
    [ -f "$file" ] || return 0
    size=$(stat -c %s "$file" 2>/dev/null || printf 0)
    [ "$size" -lt "$MAX_BYTES" ] || mv -f "$file" "${file}.1"
}
rotate "$LOG"
rotate "$ALERT_LOG"

stamp() { date -u +%Y-%m-%dT%H:%M:%SZ; }

printf '=== %s start %s host=%s script=%s\n' "$job" "$(stamp)" "$(hostname)" "$script" >>"$LOG"

out=$(mktemp)
trap 'rm -f "$out"' EXIT
"$script" "${arguments[@]}" >"$out" 2>&1
status=$?

sed 's/^/    /' "$out" >>"$LOG"

if [ "$status" -eq 0 ]; then
    printf '=== %s ok %s exit=0\n' "$job" "$(stamp)" >>"$LOG"
else
    printf '=== %s FAILED %s exit=%s\n' "$job" "$(stamp)" "$status" >>"$LOG"
    "${APP_DIR}/ops/notify.sh" --job "$job" --exit-code "$status" --output "$out" || true
fi

cat "$out"
exit "$status"
