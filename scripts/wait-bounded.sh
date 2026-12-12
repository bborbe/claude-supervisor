#!/usr/bin/env bash
# Poll a condition until it holds, or until the bound elapses.
#
#   wait-bounded.sh <seconds> <condition-command...>
#
# Exits 0 as soon as the condition succeeds, and 124 (the timeout(1) convention)
# when the bound is reached first. Every path prints exactly one terminal line, so
# a caller — or a reader of a transcript — can tell "held" from "timed out" without
# inferring it from silence.
#
# This exists because the Bash guard denies an unbounded shell loop: a `while true`
# poll started from a tool call outlives the session that started it, is reparented
# to init, and keeps calling `gh` forever (eleven of them on 2026-12-12, alive for up
# to 2 days). The loop here is bounded by construction — a C-style `for` over a count
# derived from the bound — so it cannot outlive anything.
set -uo pipefail

usage() {
	echo "usage: wait-bounded.sh <seconds> <condition-command...>" >&2
	exit 2
}

[ "$#" -ge 2 ] || usage

bound=$1
shift
case $bound in
'' | *[!0-9]*) usage ;;
esac
[ "$bound" -gt 0 ] || usage

interval=${WAIT_BOUNDED_INTERVAL:-5}
case $interval in
'' | *[!0-9]* | 0) interval=5 ;;
esac

# One immediate attempt, then one per interval, with the last landing on the bound.
attempts=$((bound / interval + 1))

for ((i = 1; i <= attempts; i++)); do
	if "$@" >/dev/null 2>&1; then
		echo "wait-bounded: condition held after ${i} attempt(s) within ${bound}s: $*"
		exit 0
	fi
	if [ "$i" -lt "$attempts" ]; then
		sleep "$interval"
	fi
done

echo "wait-bounded: timed out after ${bound}s (${attempts} attempt(s)): $*" >&2
exit 124
