#!/usr/bin/env bash
# Deliver one plMail alert to the owner, or record that no channel is set up yet.
#
#   ops/notify.sh --job backup --exit-code 1 --output /path/to/run/output
#
# TWO CHANNELS, ONE CONFIG FILE, NO SECRET IN THIS FILE
# ───────────────────────────────────────────────────
# ops/notify.conf (mode 600, owned by user, not in git) holds one of:
#
#   PLMAIL_NTFY_TOPIC=<topic>            # ntfy, the shortest path to a phone
#   PLMAIL_NTFY_URL=https://ntfy.sh      # optional, defaults to ntfy.sh
#   PLMAIL_NTFY_TOKEN=<token>            # optional, only for a protected topic
#
#   PLMAIL_TELEGRAM_BOT_TOKEN=<token>    # Telegram, needs both
#   PLMAIL_TELEGRAM_CHAT_ID=<chat id>
#
# With neither channel set, nothing is sent and the attempt lands in
# ${PLMAIL_LOG_DIR:-.../backups}/alerts.log as a FAIL line that names exactly
# what is missing. That is deliberately loud: a backup schedule whose failures
# go nowhere is a schedule the owner hears about on the day the data is gone.
#
# NOTHING HERE PRINTS A SECRET. The topic, the token and the chat id appear in
# no log line, and curl runs with --fail so an HTTP error is caught, not pasted.

set -uo pipefail

APP_DIR=${PLMAIL_APP_DIR:-/data/home/appdata/plmail-go}
CONF=${PLMAIL_NOTIFY_CONF:-${APP_DIR}/ops/notify.conf}
LOG_DIR=${PLMAIL_LOG_DIR:-${APP_DIR}/backups}
ALERT_LOG=${LOG_DIR}/alerts.log

job=unknown
status=unknown
output=

while [ $# -gt 0 ]; do
    case "$1" in
        --job) job=$2; shift 2 ;;
        --exit-code) status=$2; shift 2 ;;
        --output) output=$2; shift 2 ;;
        --text) job=$2; shift 2 ;;
        *) printf 'usage: %s --job NAME --exit-code N [--output FILE]\n' "$0" >&2; exit 2 ;;
    esac
done

mkdir -p "$LOG_DIR"

# A missing config file is not an error: it is the state before the owner adds
# a channel, and the FAIL line below is the report of that state.
if [ -f "$CONF" ]; then
    # shellcheck disable=SC1090
    . "$CONF"
fi

stamp=$(date -u +%Y-%m-%dT%H:%M:%SZ)
tail_text=
if [ -n "$output" ] && [ -f "$output" ]; then
    tail_text=$(tail -n 12 "$output")
fi

title="plMail ${job} FAILED on $(hostname)"
body="plMail ${job} failed on $(hostname) at ${stamp} (exit ${status})."
if [ -n "$tail_text" ]; then
    body="${body}

${tail_text}"
fi

record() {
    printf '%s %s\n' "$(printf '%-4s' "$1")" "$2" >>"$ALERT_LOG"
}

deliver_ntfy() {
    local url=${PLMAIL_NTFY_URL:-https://ntfy.sh}
    local args=(--silent --show-error --fail --max-time 20
        --header "Title: ${title}"
        --header 'Tags: rotating_light'
        --header 'Priority: high'
        --data-binary "$body")
    if [ -n "${PLMAIL_NTFY_TOKEN:-}" ]; then
        args+=(--header "Authorization: Bearer ${PLMAIL_NTFY_TOKEN}")
    fi
    curl "${args[@]}" "${url}/${PLMAIL_NTFY_TOPIC}" >/dev/null 2>&1
}

deliver_telegram() {
    curl --silent --show-error --fail --max-time 20 \
        --data-urlencode "chat_id=${PLMAIL_TELEGRAM_CHAT_ID}" \
        --data-urlencode "text=${title}
${body}" \
        "https://api.telegram.org/bot${PLMAIL_TELEGRAM_BOT_TOKEN}/sendMessage" >/dev/null 2>&1
}

if [ -n "${PLMAIL_NTFY_TOPIC:-}" ]; then
    if deliver_ntfy; then
        record OK "${stamp} job=${job} channel=ntfy exit=${status}"
        exit 0
    fi
    record FAIL "${stamp} job=${job} channel=ntfy: delivery failed; the topic or token in ${CONF} is wrong, or the network is down"
    exit 1
fi

if [ -n "${PLMAIL_TELEGRAM_BOT_TOKEN:-}" ] && [ -n "${PLMAIL_TELEGRAM_CHAT_ID:-}" ]; then
    if deliver_telegram; then
        record OK "${stamp} job=${job} channel=telegram exit=${status}"
        exit 0
    fi
    record FAIL "${stamp} job=${job} channel=telegram: delivery failed; the token or chat id in ${CONF} is wrong, or the network is down"
    exit 1
fi

record FAIL "${stamp} job=${job} exit=${status} NOT DELIVERED: no alert channel configured. Owner: add PLMAIL_NTFY_TOPIC=<topic> (and PLMAIL_NTFY_URL=https://ntfy.sh for a public ntfy server) to ${CONF}, mode 600, or the PLMAIL_TELEGRAM_BOT_TOKEN plus PLMAIL_TELEGRAM_CHAT_ID pair. Until then this line in ${ALERT_LOG} is the only warning there is."
exit 1
