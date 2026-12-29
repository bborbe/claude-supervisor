#!/bin/bash
#
# hook-health-check — after a claude-wrapper install, does claude-supervisor-hook
# answer?
#
# Started by ~/.local/bin/sign-local-binaries (the launchd local-autosign job)
# through `python3 ... start_new_session=True`, so the check gets its own session
# and launchd does not end it with the autosign job's process group. It runs
# outside every Claude session, so a hanging hook cannot block the check itself.
#
# The autosign job runs every 60 s, not only after an install: the check exits
# at once unless the hook binary changed since the last completed check (its
# resolved target + mtime + inode is compared with $LOG_DIR/last-state).
#
# Probes every 30 s for 5 minutes (10 probes); two missing answers in a row is a
# failure. On failure it samples a hung process, then posts an operator card
# (attention-controller-approve-run) asking for a reinstall — it never reinstalls
# by itself, and needs no Claude session to report.
#
# One check at a time (mkdir lock holding the pid; a lock whose owner is gone is
# stale and is taken over). Log: ~/.claude/state/hook-health/check.log
set -u

HOOK="${HOOK_HEALTH_BIN:-/opt/homebrew/bin/claude-supervisor-hook}"
LOG_DIR="${HOOK_HEALTH_LOG_DIR:-$HOME/.claude/state/hook-health}"
LOG="$LOG_DIR/check.log"
LOCK="$LOG_DIR/lock"
STATE="$LOG_DIR/last-state"
PROBES="${HOOK_HEALTH_PROBES:-10}"
INTERVAL="${HOOK_HEALTH_INTERVAL:-30}"
PROBE_TIMEOUT="${HOOK_HEALTH_PROBE_TIMEOUT:-10}"
GTIMEOUT="${HOOK_HEALTH_TIMEOUT:-/opt/homebrew/bin/gtimeout}"
CARD="${HOOK_HEALTH_CARD:-$HOME/.local/bin/attention-controller-approve-run}"
PAYLOAD='{"hook_event_name":"PreToolUse","tool_name":"Bash","tool_input":{"command":"ls"},"cwd":"/tmp","session_id":"hook-health-check"}'

mkdir -p "$LOG_DIR" || exit 0

# Only check when the hook binary changed since the last completed check.
# realpath resolves a relative cask symlink (macOS `readlink` has no portable
# `-f`); a relative target stat cannot read leaves fp empty and the state would
# lock the check off after the first run. Absolute paths: a coreutils gnubin on
# PATH turns `stat -f` into filesystem mode.
target=$(/usr/bin/python3 -c 'import os,sys; print(os.path.realpath(sys.argv[1]))' "$HOOK" 2>/dev/null || true)
[ -n "$target" ] || target="$HOOK"
fp=$(/usr/bin/stat -f '%m %i' "$target" 2>/dev/null || true)
if [ -n "$fp" ] && [ -f "$STATE" ] && [ "$(cat "$STATE" 2>/dev/null)" = "$fp" ]; then
  exit 0
fi

# One check at a time; a lock whose owner is gone is stale and is taken over
# atomically — `mv` of the stale dir to a unique name, so only one taker wins.
# The pid is verified after writing and the EXIT trap removes the lock only when
# this process still owns it.
if ! mkdir "$LOCK" 2>/dev/null; then
  owner=$(cat "$LOCK/pid" 2>/dev/null || true)
  if [ -n "$owner" ] && kill -0 "$owner" 2>/dev/null; then
    exit 0
  fi
  stale="$LOCK.stale.$$"
  mv "$LOCK" "$stale" 2>/dev/null || exit 0
  rm -rf "$stale"
  mkdir "$LOCK" 2>/dev/null || exit 0
fi
echo $$ > "$LOCK/pid"
if [ "$(cat "$LOCK/pid" 2>/dev/null)" != "$$" ]; then
  exit 0
fi
trap 'if [ "$(cat "$LOCK/pid" 2>/dev/null)" = "$$" ]; then rm -rf "$LOCK"; fi' EXIT

log() { printf '%s %s\n' "$(date '+%F %T')" "$*" >> "$LOG"; }

if [ ! -x "$GTIMEOUT" ]; then
  log "gtimeout missing at $GTIMEOUT — cannot probe"
  exit 1
fi

probe() {
  local out rc
  out=$(printf '%s' "$PAYLOAD" | "$GTIMEOUT" -k 2 "$PROBE_TIMEOUT" "$HOOK" 2>/dev/null)
  rc=$?
  [ "$rc" -eq 0 ] && [ -n "$out" ]
}

log "start: hook=$HOOK -> $target fp=$fp"
bad=0
i=0
while [ "$i" -lt "$PROBES" ]; do
  i=$((i + 1))
  if probe; then
    bad=0
    log "probe $i/$PROBES ok"
  else
    bad=$((bad + 1))
    log "probe $i/$PROBES missing (consecutive=$bad)"
  fi
  if [ "$bad" -ge 2 ]; then
    break
  fi
  if [ "$i" -lt "$PROBES" ]; then
    sleep "$INTERVAL"
  fi
done

if [ "$bad" -lt 2 ]; then
  if [ -n "$fp" ]; then
    printf '%s' "$fp" > "$STATE"
  fi
  log "healthy: hook answered after the install"
  exit 0
fi

# Failure: sample one hung process for 3 s first, then report through an operator
# card. The card runs the reinstall only after the operator answers `run it`.
log "failure: hook did not answer twice in a row; sampling a hung process"
printf '%s' "$PAYLOAD" | "$HOOK" >/dev/null 2>&1 &
pid=$!
sleep 2
/usr/bin/sample "$pid" 3 -file "$LOG_DIR/sample.txt" >/dev/null 2>&1
log "sample: $(ps -o pid,stat,etime,comm -p "$pid" 2>/dev/null | tail -1)"
disown "$pid" 2>/dev/null
kill -9 "$pid" 2>/dev/null

log "posting the reinstall card"
"$CARD" \
  --cmd 'brew reinstall --cask claude-wrapper' \
  --reason "claude-supervisor-hook gave no answer within 10 s, twice in a row, after the claude-wrapper install. Until this is fixed every tool call of every Claude session on this Mac waits behind the hook. Sample: $LOG_DIR/sample.txt. Log: $LOG" \
  --cwd "$LOG_DIR" --wait 60m >> "$LOG" 2>&1
card_rc=$?
log "card done rc=$card_rc"
# Record the fingerprint only after the card was posted and answered; a failed
# post must not suppress every later check until the binary changes.
if [ "$card_rc" -eq 0 ] && [ -n "$fp" ]; then
  printf '%s' "$fp" > "$STATE"
fi
exit 1
