#!/usr/bin/env bash
# Reader-side half of the sweep-gate / sweep-reader agreement fixtures.
#
# The gate side is the Go test pkg/sweepgate/reader_agreement_test.go. The reader
# has no code — its rules are the prompt in agents/goal-sweep-reader.md — so its
# half is this saved, re-runnable check: it runs the REAL
# supervisor:goal-sweep-reader agent on the same four fixture pages in a scratch
# vault with isolated state (XDG_STATE_HOME and MANAGER_PREDISPATCH_STATE_DIR),
# reads the bucket file it writes, and exits non-zero on any difference from the
# settled expected bucket.
#
# ⚠️ `--write-buckets` now classifies the subject through pkg/sweepgate via
# vault-api (on demand, for any subject), so the bucket half of this check needs
# a vault-api serving the scratch fixture vault (set VAULT_API_URL); without one
# the reader's `--write-buckets` call refuses and this script exits non-zero.
# The classifier's own agreement with the settled buckets is pinned by
# pkg/sweepgate/reader_agreement_test.go.
#
# HOME is NOT overridden: the claude CLI needs the operator's auth under
# ~/.claude. Every reader input is supplied in the prompt, and all reader state
# (readings, bucket file, tracked set) lives under the isolated XDG dirs.
#
# Usage: scripts/check-sweep-reader-fixtures.sh
# Env:   CLAUDE_BIN (default claude), READER_TIMEOUT (default 600 s)
set -euo pipefail

REPO_ROOT="${REPO_ROOT:-$(cd "$(dirname "$0")/.." && pwd)}"
CLAUDE_BIN="${CLAUDE_BIN:-claude}"
READER_TIMEOUT="${READER_TIMEOUT:-600}"
SUBJECT="Sweep Reader Fixtures"

WORK="$(mktemp -d "${TMPDIR:-/tmp}/sweep-reader-fixtures.XXXXXX")"
trap 'rm -rf "$WORK"' EXIT

export XDG_STATE_HOME="$WORK/state"
export MANAGER_PREDISPATCH_STATE_DIR="$XDG_STATE_HOME/claude-supervisor/manager-predispatch"
RECEIPTS="$XDG_STATE_HOME/claude-supervisor/manager-receipts"
VAULT="$WORK/vault"
# `manager-predispatch` refuses a vault root that holds neither `24 Goals` nor
# `23 Topics`, and `--write-buckets` reads the vault's runbook for the declared
# bucket set (`65 Runbooks/Manager Session.md`); the fixture vault carries both.
mkdir -p "$VAULT/25 Tasks" "$VAULT/24 Goals" "$VAULT/23 Topics" "$VAULT/65 Runbooks" \
  "$RECEIPTS" "$MANAGER_PREDISPATCH_STATE_DIR" "$WORK/bin"

cat > "$VAULT/65 Runbooks/Manager Session.md" <<'RUNBOOK'
# Manager Session (fixture)

**Step 4 — Classify into the full bucket set** — **this is the canonical set; there is no second one.** (progressing / stuck / waiting-on-human / waiting-approval / parked-on-unregistered-gate / waiting-external / waiting-declared / done / ready-to-start / blocked-upstream / close-me / orphaned)

- **Non-bucket dispositions — `hold`, `backlog` and `👤 YOURS`.** These are not among the canonical set.
RUNBOOK

# Build this checkout's claude-wrapper so the reader's Bash calls
# (round-readings --verify, manager-predispatch --write-buckets, box-table,
# session-ids) use the code under test, not a stale install.
( cd "$REPO_ROOT" && go build -o "$WORK/bin/claude-wrapper" . )
export PATH="$WORK/bin:$PATH"

write_page() {
  local path="$1" body="$2"
  printf '%s' "$body" > "$path"
}

write_page "$VAULT/25 Tasks/Orphaned Row.md" '---
status: in_progress
phase: execution
claude_session_id: dead-session-0001
---
Tags: [[Task]]

---

An ownerless in_progress row: its session is dead. Expected bucket: orphaned.
'

write_page "$VAULT/25 Tasks/External Wait Row.md" '---
status: in_progress
phase: execution
claude_session_id: ext-session-0001
---
Tags: [[Task]]

---

A row whose newest Stop record declares a machine wait (⏰ Ends:). Expected bucket: waiting-external.
'

write_page "$VAULT/25 Tasks/Human Wait Row.md" '---
status: in_progress
phase: execution
claude_session_id: gate-session-0001
---
Tags: [[Task]]

---

A row with an open gate the worker asked the human on. Expected bucket: waiting-on-human.
'

write_page "$VAULT/25 Tasks/Document the Record in docs-record.md.md" '---
status: completed
phase: done
---
Tags: [[Task]]

---

A completed row whose title ends in .md. Expected bucket: done, keyed with ONE .md removed.
'

TODAY="$(date +%Y-%m-%d)"
NOW="$(date +%H:%M)"
NOW_EPOCH="$(date +%s)"

# The readings file the reader must verify (input 16). Values mirror the verdict
# maps passed in the prompt below.
cat > "$RECEIPTS/sweep-reader-fixtures.readings" <<EOF
{
  "subject": "$SUBJECT",
  "recorded_at": $NOW_EPOCH,
  "recorded_at_iso": "$(date -u +%Y-%m-%dT%H:%M:%SZ)",
  "round_started_at": 0,
  "park_threshold_seconds": 900,
  "feed_state": "read",
  "feed_counts": {"gated": 1, "clear": 3, "unread": 0},
  "resolution": {"state": "resolved", "resolved_rows": 4, "unresolved": [], "unrecorded": []},
  "probes": [],
  "mcp_server": "",
  "rows": {
    "Orphaned Row": {"ids": ["dead-session-0001"], "liveness": "ABSENT", "in_flight": "quiet", "feed": "clear", "external_wait": "none", "task_mtime": $NOW_EPOCH, "stuck": "none", "stuck_reason": "", "resolved": true},
    "External Wait Row": {"ids": ["ext-session-0001"], "liveness": "ABSENT", "in_flight": "quiet", "feed": "clear", "external_wait": "external", "task_mtime": $NOW_EPOCH, "stuck": "none", "stuck_reason": "", "resolved": true},
    "Human Wait Row": {"ids": ["gate-session-0001"], "liveness": "LIVE", "in_flight": "quiet", "feed": "gated", "external_wait": "none", "task_mtime": $NOW_EPOCH, "stuck": "none", "stuck_reason": "", "resolved": true},
    "Document the Record in docs-record.md": {"ids": [], "liveness": "ABSENT", "in_flight": "quiet", "feed": "clear", "external_wait": "none", "task_mtime": $NOW_EPOCH, "stuck": "none", "stuck_reason": "", "resolved": true}
  }
}
EOF

cat > "$WORK/prompt.txt" <<EOF
Sweep the tracked set below in mode: snapshot. All inputs are supplied; do not probe anything yourself.

- tracked set (task file paths):
  - $VAULT/25 Tasks/Orphaned Row.md
  - $VAULT/25 Tasks/External Wait Row.md
  - $VAULT/25 Tasks/Human Wait Row.md
  - $VAULT/25 Tasks/Document the Record in docs-record.md.md
- vault: $VAULT
- mode: snapshot
- timestamp: $NOW
- today: $TODAY
- liveness verdicts (input 10): Orphaned Row → ABSENT · External Wait Row → ABSENT · Human Wait Row → LIVE · Document the Record in docs-record.md → ABSENT
- in-flight verdicts (input 11): Orphaned Row → quiet · External Wait Row → quiet · Human Wait Row → quiet · Document the Record in docs-record.md → quiet
- feed verdicts (input 12): Orphaned Row → clear · External Wait Row → clear · Human Wait Row → gated · Document the Record in docs-record.md → clear
- external-wait verdicts (input 13): Orphaned Row → none · External Wait Row → external · Human Wait Row → none · Document the Record in docs-record.md → none
- park threshold (input 14): none
- readings file (input 16): $RECEIPTS/sweep-reader-fixtures.readings — subject "$SUBJECT", interval 900
- topic member goals: none
- declared-optional set: none

Render the table and persist it with:
  claude-wrapper manager-predispatch --vault "$VAULT" --subject "$SUBJECT" --write-payload
Then run the classifier-backed bucket write (no stdin):
  claude-wrapper manager-predispatch --vault "$VAULT" --subject "$SUBJECT" --write-buckets
EOF

# Stage the tracked set the reader's step-4 `--blocked-verdicts` call reads
# (`<slug>.tracked.txt`); without it that call exits usage. The tracked set is
# task FILE PATHS (the reader's input 1): a bare name that itself ends in `.md`
# is normalised to the bare stem by `--write-tracked`, which would key the
# `.md.md` row one `.md` short; a path loses exactly its single `.md` suffix.
printf '%s\n' "$VAULT/25 Tasks/Orphaned Row.md" "$VAULT/25 Tasks/External Wait Row.md" \
  "$VAULT/25 Tasks/Human Wait Row.md" "$VAULT/25 Tasks/Document the Record in docs-record.md.md" \
  | claude-wrapper manager-predispatch --vault "$VAULT" --subject "$SUBJECT" --write-tracked

echo "Running supervisor:goal-sweep-reader on the fixture vault ($VAULT)…"
( cd "$VAULT" && timeout "$READER_TIMEOUT" "$CLAUDE_BIN" -p --plugin-dir "$REPO_ROOT" \
    --agent supervisor:goal-sweep-reader "$(cat "$WORK/prompt.txt")" ) > "$WORK/reader.out" 2>&1 || {
  echo "reader run failed (exit $?) — tail of output:" >&2
  tail -20 "$WORK/reader.out" >&2
}

BUCKETS="$MANAGER_PREDISPATCH_STATE_DIR/sweep-reader-fixtures.buckets.json"
if [ ! -f "$BUCKETS" ]; then
  echo "FAIL: the reader wrote no bucket file at $BUCKETS" >&2
  tail -30 "$WORK/reader.out" >&2
  exit 1
fi

python3 - "$BUCKETS" <<'PY'
import json, sys
buckets = json.load(open(sys.argv[1]))
name_to_bucket = {}
for bucket, names in buckets.items():
    for name in names:
        name_to_bucket.setdefault(name, bucket)
expected = {
    "Orphaned Row": "orphaned",
    "External Wait Row": "waiting-external",
    "Human Wait Row": "waiting-on-human",
    "Document the Record in docs-record.md": "done",
}
bad = 0
for name, want in expected.items():
    got = name_to_bucket.get(name, "ABSENT")
    status = "ok" if got == want else "DIFF"
    if got != want:
        bad += 1
    print(f"{status}: {name} — reader={got} expected={want}")
if "Document the Record in docs-record" in name_to_bucket:
    print("DIFF: the reader stripped .md twice (bucket key 'Document the Record in docs-record')")
    bad += 1
sys.exit(1 if bad else 0)
PY
