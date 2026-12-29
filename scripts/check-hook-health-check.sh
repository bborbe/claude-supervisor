#!/usr/bin/env bash
# Static + behavioural gate for scripts/hook-health-check.sh.
#
# Runs the script against stand-ins only (never the live hook binary) in a temp
# dir with a stub card, and proves: healthy run records the fingerprint; an
# unchanged fingerprint skips the probes; a hanging stand-in fails, calls the
# card and writes the sample; a stale lock is taken over; a live lock is
# respected.
set -euo pipefail

root=$(cd "$(dirname "$0")/.." && pwd)
script="$root/scripts/hook-health-check.sh"

die() { echo "  ✗ $*" >&2; exit 1; }
ok()  { echo "  ✓ $*"; }

[ -x "$script" ] || die "scripts/hook-health-check.sh is missing or not executable"
bash -n "$script" || die "scripts/hook-health-check.sh has a syntax error"

if [ "$(uname -s)" != "Darwin" ]; then
  echo "  · skipped (gtimeout, BSD stat and sample are macOS-only)"
  exit 0
fi

work=$(mktemp -d "${TMPDIR:-/tmp}/hook-health-check.XXXXXX")
cleanup() { rm -rf "$work"; }
trap cleanup EXIT

cat > "$work/healthy.sh" <<'SH'
#!/bin/bash
printf '%s\n' '{"hookSpecificOutput":{"hookEventName":"PreToolUse","permissionDecision":"allow"}}'
SH
chmod +x "$work/healthy.sh"

cat > "$work/hang.sh" <<'SH'
#!/bin/bash
sleep 30
SH
chmod +x "$work/hang.sh"

cat > "$work/stub-card.sh" <<'SH'
#!/bin/bash
echo "CARD $*" >> "$(dirname "$0")/card.log"
exit 0
SH
chmod +x "$work/stub-card.sh"

run() {
  env HOOK_HEALTH_BIN="$1" HOOK_HEALTH_LOG_DIR="$2" HOOK_HEALTH_PROBES=2 \
    HOOK_HEALTH_INTERVAL=0 HOOK_HEALTH_PROBE_TIMEOUT=1 \
    HOOK_HEALTH_CARD="$work/stub-card.sh" "$script"
}

# 1. healthy stand-in: rc 0, fingerprint recorded, log says healthy
mkdir -p "$work/h1"
run "$work/healthy.sh" "$work/h1" || die "healthy run returned non-zero"
grep -q 'healthy: hook answered' "$work/h1/check.log" || die "healthy run did not log healthy"
[ -s "$work/h1/last-state" ] || die "healthy run wrote no last-state"
ok "healthy stand-in: rc 0, state written"

# 2. unchanged fingerprint: exits 0 without probing again
lines=$(wc -l < "$work/h1/check.log")
run "$work/healthy.sh" "$work/h1" || die "rerun returned non-zero"
[ "$(wc -l < "$work/h1/check.log")" -eq "$lines" ] || die "rerun with unchanged fingerprint logged again"
ok "unchanged fingerprint: exits without probing"

# 3. hanging stand-in: rc 1, card called, sample written, state written after the card
mkdir -p "$work/h2"
if run "$work/hang.sh" "$work/h2"; then die "hanging stand-in returned 0"; fi
grep -q 'failure: hook did not answer' "$work/h2/check.log" || die "hanging run did not log failure"
grep -q 'CARD' "$work/card.log" || die "hanging run did not call the card"
[ -f "$work/h2/sample.txt" ] || die "hanging run wrote no sample"
[ -s "$work/h2/last-state" ] || die "hanging run did not record the fingerprint after the card"
ok "hanging stand-in: rc 1, card called, sample written"

# 4. a stale lock is taken over
mkdir -p "$work/h3/lock"
echo 999999 > "$work/h3/lock/pid"
run "$work/healthy.sh" "$work/h3" || die "stale-lock run failed"
grep -q 'healthy: hook answered' "$work/h3/check.log" || die "stale lock was not taken over"
ok "stale lock taken over"

# 5. a live lock makes the run exit 0 without probing
mkdir -p "$work/h4/lock"
echo $$ > "$work/h4/lock/pid"
run "$work/healthy.sh" "$work/h4" || die "live-lock run returned non-zero"
[ ! -f "$work/h4/check.log" ] || die "live lock was ignored"
ok "live lock respected"

# 6. a failing card does not record the fingerprint (the next tick retries)
cat > "$work/fail-card.sh" <<'SH'
#!/bin/bash
exit 1
SH
chmod +x "$work/fail-card.sh"
mkdir -p "$work/h5"
if env HOOK_HEALTH_BIN="$work/hang.sh" HOOK_HEALTH_LOG_DIR="$work/h5" HOOK_HEALTH_PROBES=2 \
  HOOK_HEALTH_INTERVAL=0 HOOK_HEALTH_PROBE_TIMEOUT=1 HOOK_HEALTH_CARD="$work/fail-card.sh" \
  "$script"; then die "hanging run with a failing card returned 0"; fi
[ ! -f "$work/h5/last-state" ] || die "a failing card still recorded the fingerprint"
ok "failing card: fingerprint not recorded"

# 7. a missing gtimeout is reported, not misread as a dead hook
mkdir -p "$work/h6"
if env HOOK_HEALTH_BIN="$work/healthy.sh" HOOK_HEALTH_LOG_DIR="$work/h6" HOOK_HEALTH_PROBES=1 \
  HOOK_HEALTH_INTERVAL=0 HOOK_HEALTH_TIMEOUT="$work/no-such-gtimeout" \
  HOOK_HEALTH_CARD="$work/stub-card.sh" "$script"; then die "missing gtimeout returned 0"; fi
grep -q 'gtimeout missing' "$work/h6/check.log" || die "missing gtimeout was not logged"
ok "missing gtimeout: reported, no probe"
