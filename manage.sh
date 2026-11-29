#!/usr/bin/env bash
set -euo pipefail

usage() {
	cat <<'HELP'
Usage: ./manage.sh logs watch
       ./manage.sh logs id LOG_ID
       ./manage.sh restart

Restart briefly interrupts the bot and does not reload .env.
HELP
}

usage_error() {
	usage >&2
	exit 2
}

if [[ $# -eq 1 && ( $1 == -h || $1 == --help ) ]]; then
	usage
	exit 0
fi

CDPATH= cd -- "$(dirname -- "$0")"

case "${1-}" in
	restart)
		[[ $# -eq 1 ]] || usage_error
		exec docker compose restart --no-deps crazyzbot
		;;
	logs) ;;
	*) usage_error ;;
esac

bot_logs() {
	docker compose logs --no-color --no-log-prefix "$@" crazyzbot
}

case "${2-}" in
	watch)
		[[ $# -eq 2 ]] || usage_error
		bot_logs --tail=0 --follow |
			jq --unbuffered -Rc 'fromjson? | objects | select(.level == "WARN" or .level == "ERROR")'
		;;
	id)
		[[ $# -eq 3 && -n $3 ]] || usage_error
		bot_logs |
			jq -Rc --arg id "$3" 'fromjson? | objects | select(.logID == $id)'
		;;
	*) usage_error ;;
esac
