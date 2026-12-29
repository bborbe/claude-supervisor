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
# vault-api (on demand, for any subject), so this script starts a small fake
# vault-api serving the scratch fixture vault and points VAULT_API_URL at it;
# the classifier's own agreement with the settled buckets is also pinned by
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
VAULT_API_PID=""
trap 'kill "${VAULT_API_PID:-}" 2>/dev/null || true; rm -rf "$WORK"' EXIT

export XDG_STATE_HOME="$WORK/state"
export MANAGER_PREDISPATCH_STATE_DIR="$XDG_STATE_HOME/claude-supervisor/manager-predispatch"
export SWEEP_GATE_FEED_DIR="$WORK/attention"
export SWEEP_GATE_STORE_URL="http://127.0.0.1:1"
export SWEEP_GATE_BASE="$WORK/loop"
RECEIPTS="$XDG_STATE_HOME/claude-supervisor/manager-receipts"
VAULT="$WORK/vault"
# `manager-predispatch` refuses a vault root that holds neither `24 Goals` nor
# `23 Topics`, and `--write-buckets` reads the vault's runbook for the declared
# bucket set (`65 Runbooks/Manager Session.md`); the fixture vault carries both.
mkdir -p "$VAULT/25 Tasks" "$VAULT/24 Goals" "$VAULT/23 Topics" "$VAULT/65 Runbooks" \
  "$RECEIPTS" "$MANAGER_PREDISPATCH_STATE_DIR" "$SWEEP_GATE_FEED_DIR" "$SWEEP_GATE_BASE" "$WORK/bin"

cat > "$VAULT/24 Goals/Sweep Reader Fixtures.md" <<'GOAL'
---
page_type: goal
status: in_progress
phase: execution
---
# Tasks
GOAL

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

# A minimal vault-api over the scratch vault, so `--write-buckets` can classify
# the subject on demand through pkg/sweepgate (task/subject sources read the
# index, not the filesystem). It serves only the routes the classifier reads.
cat > "$WORK/fake_vault_api.py" <<'PY'
import json, os, re, sys, time
from http.server import BaseHTTPRequestHandler, HTTPServer
from urllib.parse import unquote, urlparse, parse_qs

VAULT_DIR, PORT_FILE = sys.argv[1], sys.argv[2]
VAULT_NAME = os.path.basename(os.path.normpath(VAULT_DIR))
FM = re.compile(r"(?s)^---\n(.*?)\n---")
FOLDERS = {"task": "25 Tasks", "goal": "24 Goals", "topic": "23 Topics"}
SEGMENTS = {"tasks": "task", "goals": "goal", "topics": "topic"}

def scalar(block, key):
    m = re.search(r"(?m)^" + re.escape(key) + r":\s*(.+)$", block)
    return m.group(1).strip().strip("'\"") if m else ""

def yaml_list(block, key):
    out, collecting = [], False
    for line in block.splitlines():
        if re.match(r"^" + re.escape(key) + r":\s*$", line):
            collecting = True
            continue
        if collecting:
            m = re.match(r"^\s+-\s+(.*)$", line)
            if m:
                out.append(m.group(1).strip().strip("'\""))
            elif line.strip() and not line.startswith(" "):
                break
    return out

def pages(kind):
    folder = os.path.join(VAULT_DIR, FOLDERS[kind])
    try:
        names = sorted(os.listdir(folder))
    except OSError:
        names = []
    rows = []
    for name in names:
        if not name.endswith(".md"):
            continue
        path = os.path.join(folder, name)
        text = open(path, encoding="utf-8").read()
        m = FM.match(text)
        block = m.group(1) if m else ""
        title = name[:-3]
        rows.append({
            "id": title, "title": title, "path": FOLDERS[kind] + "/" + name,
            "vault": VAULT_NAME, "status": scalar(block, "status"),
            "phase": scalar(block, "phase"),
            "flag": scalar(block, "flag").lower() in ("true", "yes", "on", "y"),
            "flag_set_by": scalar(block, "flag_set_by"), "role": scalar(block, "role"),
            "mode": scalar(block, "mode"),
            "claude_session_id": scalar(block, "claude_session_id"),
            "metrics_sessions": re.findall(r"(?m)^\s+-\s*session_id:\s*(\S+)$", block),
            "goals": yaml_list(block, "goals"), "blocked_by": yaml_list(block, "blocked_by"),
            "defer_date": scalar(block, "defer_date"),
            "declared_wait": scalar(block, "declared_wait"),
            "updated_at": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(os.path.getmtime(path))),
        })
    return rows

def page_body(kind, page_id):
    path = os.path.join(VAULT_DIR, FOLDERS[kind], page_id + ".md")
    if not os.path.isfile(path):
        return None
    return open(path, encoding="utf-8").read()

class Handler(BaseHTTPRequestHandler):
    def log_message(self, *args):
        pass

    def do_GET(self):
        parsed = urlparse(self.path)
        parts = [unquote(p) for p in parsed.path.split("/") if p]
        if len(parts) < 3 or parts[0] != "api" or parts[1] != "v1":
            self.send_error(404)
            return
        kind = SEGMENTS.get(parts[2])
        if not kind:
            self.send_error(404)
            return
        if len(parts) == 3:
            vault = (parse_qs(parsed.query).get("vault") or [""])[0]
            rows = pages(kind)
            if vault:
                rows = [r for r in rows if r["vault"] == vault]
            self.reply({"items": rows})
            return
        if len(parts) == 4 and kind == "task":
            page_id = parts[3]
        elif len(parts) == 5 and kind != "task" and parts[4] == "content":
            page_id = parts[3]
        else:
            self.send_error(404)
            return
        body = page_body(kind, page_id)
        if body is None:
            self.send_error(404)
            return
        payload = {"body": body}
        if kind != "task" and "## Goals" in body:
            goals = body.split("## Goals", 1)[1]
            payload["members"] = re.findall(r"(?m)^\s*-\s*\[\[(.+?)\]\]", goals)
        self.reply(payload)

    def reply(self, payload):
        data = json.dumps(payload).encode()
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(data)))
        self.end_headers()
        self.wfile.write(data)

server = HTTPServer(("127.0.0.1", 0), Handler)
open(PORT_FILE, "w").write(str(server.server_port))
server.serve_forever()
PY
python3 "$WORK/fake_vault_api.py" "$VAULT" "$WORK/vault_api_port" &
VAULT_API_PID=$!
for _ in $(seq 1 50); do [ -s "$WORK/vault_api_port" ] && break; sleep 0.1; done
VAULT_API_PORT="$(cat "$WORK/vault_api_port")"
export VAULT_API_URL="http://127.0.0.1:${VAULT_API_PORT}/api/v1"

write_page() {
  local path="$1" body="$2"
  printf '%s' "$body" > "$path"
}

write_page "$VAULT/25 Tasks/Orphaned Row.md" '---
status: in_progress
phase: execution
claude_session_id: dead-session-0001
goals:
    - '"'"'[[Sweep Reader Fixtures]]'"'"'
---
Tags: [[Task]]

---

An ownerless in_progress row: its session is dead. Expected bucket: orphaned.
'

write_page "$VAULT/25 Tasks/External Wait Row.md" '---
status: in_progress
phase: execution
claude_session_id: ext-session-0001
goals:
    - '"'"'[[Sweep Reader Fixtures]]'"'"'
---
Tags: [[Task]]

---

A row whose newest Stop record declares a machine wait (⏰ Ends:). Expected bucket: waiting-external.
'

write_page "$VAULT/25 Tasks/Human Wait Row.md" '---
status: in_progress
phase: execution
claude_session_id: gate-session-0001
goals:
    - '"'"'[[Sweep Reader Fixtures]]'"'"'
---
Tags: [[Task]]

---

A row with an open gate the worker asked the human on. Expected bucket: waiting-on-human.
'

write_page "$VAULT/25 Tasks/Document the Record in docs-record.md.md" '---
status: completed
phase: done
goals:
    - '"'"'[[Sweep Reader Fixtures]]'"'"'
---
Tags: [[Task]]

---

A completed row whose title ends in .md. Expected bucket: done, keyed with ONE .md removed.
'

TODAY="$(date +%Y-%m-%d)"
NOW="$(date +%H:%M)"
NOW_EPOCH="$(date +%s)"

# Attention feed fixtures the Go classifier reads for the same two rows the
# reader's prompt verdicts describe: an open permission gate for the human-wait
# row and a Stop record declaring a machine wait for the external-wait row.
printf '{"session_id":"gate-session-0001","item_id":"gate-1","kind":"permission","state":"open","detail":"Allow?","ts":%s}\n' \
  "$NOW_EPOCH" > "$SWEEP_GATE_FEED_DIR/gate-session-0001.needs.json"
printf '{"type":"open","item_id":"ext-stop-1","session_id":"ext-session-0001","kind":"status","event":"Stop","detail":"⏰ Ends: bot review","ts":%s}\n' \
  "$NOW_EPOCH" > "$SWEEP_GATE_FEED_DIR/ext-session-0001.events.jsonl"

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

# Stage the tracked set the reader's step-4 `--blocked-verdicts` call reads
# (`<slug>.tracked.txt`); without it that call exits usage. The tracked set is
# task FILE PATHS (the reader's input 1): a bare name that itself ends in `.md`
# is normalised to the bare stem by `--write-tracked`, which would key the
# `.md.md` row one `.md` short; a path loses exactly its single `.md` suffix.
TRACKED_PATH="$(printf '%s\n' "$VAULT/25 Tasks/Orphaned Row.md" "$VAULT/25 Tasks/External Wait Row.md" \
  "$VAULT/25 Tasks/Human Wait Row.md" "$VAULT/25 Tasks/Document the Record in docs-record.md.md" \
  | claude-wrapper manager-predispatch --vault "$VAULT" --subject "$SUBJECT" --write-tracked | tail -1)"

cat > "$WORK/prompt.txt" <<EOF
Sweep the tracked set below in mode: snapshot. All inputs are supplied; do not probe anything yourself.

- tracked set path (read the names from this file; do NOT re-derive membership): $TRACKED_PATH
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
- topic member goals: Sweep Reader Fixtures
- declared-optional set: none

Build the table rows from the Go classifier output (no typed task-name or bucket list in any tool call) and persist it per step 7:
  claude-wrapper manager-predispatch --vault "$VAULT" --subject "$SUBJECT" --write-buckets   # first: produces classifier-rows.json
  claude-wrapper manager-predispatch --vault "$VAULT" --subject "$SUBJECT" --write-payload
  claude-wrapper manager-predispatch --vault "$VAULT" --subject "$SUBJECT" --write-buckets   # again after the payload
EOF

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

CLASSIFIER_ROWS="$MANAGER_PREDISPATCH_STATE_DIR/sweep-reader-fixtures.classifier-rows.json"
PAYLOAD="$MANAGER_PREDISPATCH_STATE_DIR/sweep-reader-fixtures.table"
TRANSCRIPT="$(python3 - "$HOME/.claude/projects" <<'PY'
import glob, os, sys
files = []
for directory in glob.glob(os.path.join(sys.argv[1], "*sweep-reader-fixtures*")):
    files.extend(glob.glob(os.path.join(directory, "*.jsonl")))
files = [path for path in files if os.path.isfile(path)]
print(max(files, key=os.path.getmtime) if files else "")
PY
)"
python3 - "$CLASSIFIER_ROWS" "$PAYLOAD" "$TRANSCRIPT" <<'PY'
import json, os, sys
classifier_path, payload_path, transcript_path = sys.argv[1:4]
expected_names = [
    "Orphaned Row",
    "External Wait Row",
    "Human Wait Row",
    "Document the Record in docs-record.md",
]
bad = 0
if not os.path.isfile(classifier_path):
    print(f"FAIL: no classifier rows file at {classifier_path}")
    bad += 1
else:
    rows = json.load(open(classifier_path)).get("rows", [])
    if len(rows) != 4:
        print(f"FAIL: classifier rows has {len(rows)} rows, want 4")
        bad += 1
    else:
        print("ok: classifier-rows.json written with 4 rows")
if not os.path.isfile(payload_path):
    print(f"FAIL: no payload file at {payload_path}")
    bad += 1
else:
    table = open(payload_path, encoding="utf-8").read()
    missing = [name for name in expected_names if name not in table]
    if missing:
        print(f"FAIL: payload table missing names: {missing}")
        bad += 1
    else:
        print("ok: payload table rendered from classifier rows")
if not transcript_path or not os.path.isfile(transcript_path):
    print("FAIL: reader transcript not found — cannot check for typed name lists")
    bad += 1
else:
    typed = 0
    commands = []
    with open(transcript_path, encoding="utf-8") as fh:
        for line in fh:
            try:
                record = json.loads(line)
            except json.JSONDecodeError:
                continue
            message = record.get("message") or {}
            content = message.get("content") if isinstance(message, dict) else None
            if not isinstance(content, list):
                continue
            for block in content:
                if not isinstance(block, dict) or block.get("type") != "tool_use":
                    continue
                text = json.dumps(block.get("input") or {})
                if sum(1 for name in expected_names if name in text) >= 2:
                    typed += 1
                command = (block.get("input") or {}).get("command")
                if isinstance(command, str) and "manager-predispatch" in command:
                    commands.append(command)
    if typed:
        print(f"FAIL: {typed} reader tool call(s) carry a typed task-name list")
        bad += 1
    else:
        print("ok: no reader tool call carries a typed task-name list")
    buckets = [i for i, c in enumerate(commands) if "--write-buckets" in c]
    payload = [i for i, c in enumerate(commands) if "--write-payload" in c]
    if len(buckets) < 2 or not payload or not (buckets[0] < payload[0] < buckets[-1]):
        print(f"FAIL: expected --write-buckets before and after --write-payload, got commands={commands}")
        bad += 1
    else:
        print("ok: --write-buckets ran before and after --write-payload")
sys.exit(1 if bad else 0)
PY
