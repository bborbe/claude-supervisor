#!/usr/bin/env bash
# Run the parent task's SC2 per-row CPU probe over both baseline subjects.
#
# The probe is the one-shot `-sweep-gate-mode render` over the two named
# subjects, summing `user`+`sys` from `/usr/bin/time -p` and comparing each
# reading against its pinned bar:
#
#   Echo Sky Run                                 -> under 2.23 CPU-seconds
#   The Strategy Factory Decides What a Rule Can Decide -> under 1.68 CPU-seconds
#
# The binary reads its task rows through vault-api, so the vault-api instance
# behind --vault-api-url must serve the same frozen snapshot as --vault (start a
# vault-api with -vault-path <snapshot> -vault-name <basename> on a spare port).
# The URL is the API ROOT, including `/api/v1` (the client appends the routes).
#
# A run whose stdout is empty (render failed / fail-open) is an ERROR, never a
# tiny PASS: the CPU sum of a failed process says nothing about the per-row cost.
#
# Usage:
#   testdata/sweepgate/cpu-probe.sh [--vault DIR] [--vault-api-url URL]
#                                   [--binary PATH] [--runs N]
set -eu

REPO_ROOT=$(cd "$(dirname "$0")/../.." && pwd)
VAULT="${SWEEPGATE_FROZEN_SNAPSHOT:-/tmp/sweepgate-snapshot/private-personal}"
VAULT_API_URL="${VAULT_API_URL:-http://127.0.0.1:9091/api/v1}"
BINARY=""
RUNS=1

while [ $# -gt 0 ]; do
    case "$1" in
        --vault)
            VAULT=$2
            shift 2
            ;;
        --vault-api-url)
            VAULT_API_URL=$2
            shift 2
            ;;
        --binary)
            BINARY=$2
            shift 2
            ;;
        --runs)
            RUNS=$2
            shift 2
            ;;
        -*)
            echo "unknown option: $1" >&2
            exit 2
            ;;
        *)
            echo "unexpected argument: $1" >&2
            exit 2
            ;;
    esac
done

if [ ! -d "$VAULT" ]; then
    echo "missing frozen snapshot: $VAULT" >&2
    exit 1
fi

if [ -z "$BINARY" ]; then
    BINARY="$(mktemp -d)/claude-wrapper-sweepgate-probe"
    (cd "$REPO_ROOT" && go build -o "$BINARY" .)
fi

SUBJECTS=(
    "Echo Sky Run|2.23"
    "The Strategy Factory Decides What a Rule Can Decide|1.68"
)

failures=0
for entry in "${SUBJECTS[@]}"; do
    subject="${entry%%|*}"
    bar="${entry##*|}"
    best=""
    failed_run=0
    for run in $(seq 1 "$RUNS"); do
        state_dir="$(mktemp -d)"
        time_file="$(mktemp)"
        stdout_file="$(mktemp)"
        rc=0
        SWEEP_GATE_STATE_DIR="$state_dir" \
        SWEEP_GATE_SETTLED_DIR="$state_dir/settled" \
        /usr/bin/time -p -o "$time_file" \
            "$BINARY" -sweep-gate-mode render -sweep-gate-vault "$VAULT" \
            -sweep-gate-topic "$subject" -vault-api-url "$VAULT_API_URL" \
            >"$stdout_file" 2>/dev/null || rc=$?
        # 0 (no change) and 10 (change) are the render's success exits; any
        # other code is a failure path, and an empty stdout is a fail-open.
        if [ "$rc" -ne 0 ] && [ "$rc" -ne 10 ]; then
            failed_run=1
        fi
        if [ ! -s "$stdout_file" ]; then
            failed_run=1
        fi
        user=$(awk '/^user /{print $2}' "$time_file")
        sys=$(awk '/^sys /{print $2}' "$time_file")
        cpu=$(awk -v u="$user" -v s="$sys" 'BEGIN { printf "%.2f", u + s }')
        rm -rf "$state_dir" "$time_file" "$stdout_file"
        if [ -z "$best" ] || awk -v a="$cpu" -v b="$best" 'BEGIN { exit !(a < b) }'; then
            best=$cpu
        fi
    done
    if [ "$failed_run" -ne 0 ]; then
        printf '%s: cpu=%s bar=%s verdict=ERROR (render failed or wrote no frame)\n' \
            "$subject" "$best" "$bar"
        failures=$((failures + 1))
        continue
    fi
    if awk -v c="$best" -v b="$bar" 'BEGIN { exit !(c < b) }'; then
        verdict=PASS
    else
        verdict=FAIL
        failures=$((failures + 1))
    fi
    printf '%s: cpu=%s bar=%s verdict=%s\n' "$subject" "$best" "$bar" "$verdict"
done

exit "$failures"
