#!/usr/bin/env bash
set -euo pipefail

usage() {
	cat <<'HELP'
Usage: ./manage.sh logs [OPTIONS]
       ./manage.sh restart

Log options:
  -l, --level LEVEL      Show LEVEL and higher (debug < info < warn < error).
  -f, --follow, --watch  Follow new log lines.
  -n, --tail N           Read the last N Docker log lines before filtering.
      --id LOG_ID        Match the exact logID at all levels unless --level is set.

With neither --level nor --id, only WARN and ERROR are shown.
Without --tail, follow starts with new logs; snapshots scan all retained logs.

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

show_logs() {
	local levels=null log_id= tail_lines= follow=false
	local -a args=(logs --no-color --no-log-prefix)

	while (( $# )); do
		case "$1" in
			-l|--level)
				[[ $# -ge 2 ]] || usage_error
				case "${2^^}" in
					DEBUG) levels='["DEBUG","INFO","WARN","ERROR"]' ;;
					INFO) levels='["INFO","WARN","ERROR"]' ;;
					WARN|WARNING) levels='["WARN","ERROR"]' ;;
					ERROR) levels='["ERROR"]' ;;
					*) usage_error ;;
				esac
				shift
				;;
			-f|--follow|--watch) follow=true ;;
			-n|--tail)
				[[ ${2-} =~ ^[0-9]+$ ]] || usage_error
				tail_lines=$2
				shift
				;;
			--id)
				[[ -n ${2-} && $2 != -* ]] || usage_error
				log_id=$2
				shift
				;;
			*) usage_error ;;
		esac
		shift
	done

	if [[ $follow == true ]]; then
		args+=(--follow)
		tail_lines=${tail_lines:-0}
	fi
	if [[ -n $tail_lines ]]; then
		args+=("--tail=$tail_lines")
	fi
	if [[ $levels == null && -z $log_id ]]; then
		levels='["WARN","ERROR"]'
	fi

	docker compose "${args[@]}" crazyzbot |
		jq --unbuffered -Rc --arg id "$log_id" --argjson levels "$levels" '
			fromjson? | objects
			| select($id == "" or .logID == $id)
			| .level as $level
			| select($levels == null or any($levels[]?; . == $level))'
}

CDPATH= cd -- "$(dirname -- "$0")"

case "${1-}" in
	restart)
		[[ $# -eq 1 ]] || usage_error
		exec docker compose restart --no-deps crazyzbot
		;;
	logs)
		shift
		show_logs "$@"
		;;
	*) usage_error ;;
esac
