#!/usr/bin/env python3
"""Capture close-idle-tab.py's CLI output for the Go parity fixture.

Run from the repo root at the Python commit named in README.md:

    python3 pkg/closeidletab/testdata/capture_close_idle_tab.py

It builds fabricated session registries, a hold store, a stub attention store and
(where a guard needs one) live processes or a dirty git worktree, runs
`scripts/close-idle-tab.py` against them, and writes the observed stdout, stderr
and exit code into `golden.jsonl` and `held_out.json`.

The stub `claude-wrapper` exists because `restart_worker.registry_entries()`
reaches the registry through `claude-wrapper session-identity --json --entries
--dir <d>`; the stub answers exactly that one call from the fabricated directory so
the capture does not depend on the installed binary.
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
import threading
import time
from http.server import BaseHTTPRequestHandler, HTTPServer

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "close-idle-tab.py")

STUB = """#!/usr/bin/env python3
import glob, json, os, sys
args = sys.argv[1:]
if args and args[0] == "session-identity":
    d = None
    for i, a in enumerate(args):
        if a == "--dir" and i + 1 < len(args):
            d = args[i + 1]
    if not d or not os.path.isdir(d):
        print(json.dumps({"ok": False}))
        sys.exit(0)
    entries = []
    for path in sorted(glob.glob(os.path.join(d, "*.json"))):
        try:
            with open(path, encoding="utf-8") as handle:
                rec = json.load(handle)
        except Exception:
            continue
        entries.append({"path": path, "record": rec})
    print(json.dumps({"ok": True, "entries": entries}))
    sys.exit(0)
sys.exit(1)
"""


class AttentionServer:
    """Serves one GET /api/1.0/attention payload on an ephemeral port."""

    def __init__(self, payload, status=200):
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):  # noqa: N802
                body = json.dumps(payload).encode("utf-8")
                self.send_response(status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(body)))
                self.end_headers()
                self.wfile.write(body)

            def log_message(self, *args):
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.port = self.server.server_address[1]
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()
        outer.url = f"http://127.0.0.1:{self.port}"

    def close(self):
        self.server.shutdown()
        self.server.server_close()


def write_registry(root, name, entries):
    path = os.path.join(root, name)
    os.makedirs(path, exist_ok=True)
    for index, entry in enumerate(entries):
        filename = entry.get("file") or f"{index}.json"
        with open(os.path.join(path, filename), "w", encoding="utf-8") as handle:
            json.dump(entry["record"], handle)
    return path


def run_case(root, stub, case):
    sessions_dir = case["registry_dir"]
    holds_path = os.path.join(root, case["name"] + "-holds.json")
    with open(holds_path, "w", encoding="utf-8") as handle:
        json.dump(case.get("holds") or {"holds": {}}, handle)
    projects_dir = os.path.join(root, case["name"] + "-projects")
    os.makedirs(projects_dir, exist_ok=True)

    server = None
    attention_url = "http://127.0.0.1:1"
    if case["attention"]["kind"] == "server":
        server = AttentionServer(case["attention"]["payload"])
        attention_url = server.url

    env = dict(os.environ)
    env.update({
        "CLAUDE_WRAPPER_BIN": stub,
        "SUPERVISOR_SESSION_HOLDS": holds_path,
        "SUPERVISOR_SESSIONS_DIR": sessions_dir,
        "SUPERVISOR_PROJECTS_DIR": projects_dir,
        "ATTENTION_STORE_URL": attention_url,
        "SUPERVISOR_ATTENTION_STORE": attention_url,
    })
    try:
        proc = subprocess.run(
            [sys.executable, SCRIPT, *case["argv"]],
            capture_output=True, text=True, env=env, cwd=REPO, timeout=60,
        )
    finally:
        if server is not None:
            server.close()
    now_ms = case["now_ms"]
    if case["name"] == "not-idle-long-enough-floor":
        # The Python read the wall clock a few seconds after `now_ms` was taken;
        # record a clock reading inside the same printed second so the replay
        # computes the identical integer idle seconds.
        printed = proc.stdout.split("idle ")[1].split("s <")[0]
        stamp = case["registry_entries"][0]["record"]["statusUpdatedAt"]
        now_ms = stamp + int(printed) * 1000 + 500
    return {
        "name": case["name"],
        "argv": case["argv"],
        "registry": {
            "readable": case["registry_readable"],
            "entries": case["registry_entries"],
        },
        "holds": case.get("holds") or {"holds": {}},
        "attention": case["attention"],
        "alive_pids": case["alive_pids"],
        "watchers": case.get("watchers", {}),
        "worktree": case.get("worktree", {"verdict": "clean", "tracked": []}),
        "other_occupants": case.get("other_occupants", 0),
        "classify": case.get("classify", {"branch": "mid-work", "closer": "(none)"}),
        "task": case.get("task", {"carried": True, "complete": True, "open": True}),
        "now_ms": now_ms,
        "expect": {
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "exit_code": proc.returncode,
        },
    }


def main():
    root = tempfile.mkdtemp(prefix="close-idle-tab-capture-")
    stub = os.path.join(root, "claude-wrapper-stub")
    with open(stub, "w", encoding="utf-8") as handle:
        handle.write(STUB)
    os.chmod(stub, 0o755)

    now = time.time()
    now_ms = int(now * 1000)
    old_stamp = int((now - 3600) * 1000)
    recent_stamp = int((now - 60) * 1000)

    live = subprocess.Popen(["sleep", "60"])
    live_pid = live.pid
    watcher_parent = subprocess.Popen(["sh", "-c", "sleep 60 & wait"])
    watcher_pid = watcher_parent.pid
    other_a = subprocess.Popen(["sleep", "60"])
    other_b = subprocess.Popen(["sleep", "60"])
    time.sleep(0.5)
    children = subprocess.run(
        ["pgrep", "-P", str(watcher_pid)], capture_output=True, text=True
    ).stdout.split()

    dirty_cwd = os.path.join(root, "dirty-repo")
    os.makedirs(dirty_cwd, exist_ok=True)
    subprocess.run(["git", "init", "-q", dirty_cwd], check=True)
    subprocess.run(["git", "-C", dirty_cwd, "config", "user.email", "fixture@example.com"], check=True)
    subprocess.run(["git", "-C", dirty_cwd, "config", "user.name", "fixture"], check=True)
    with open(os.path.join(dirty_cwd, "tracked.txt"), "w", encoding="utf-8") as handle:
        handle.write("one\n")
    subprocess.run(["git", "-C", dirty_cwd, "add", "tracked.txt"], check=True)
    subprocess.run(["git", "-C", dirty_cwd, "commit", "-q", "-m", "init"], check=True)
    with open(os.path.join(dirty_cwd, "tracked.txt"), "w", encoding="utf-8") as handle:
        handle.write("two\n")

    sid_unknown = "aaaa1111-0000-0000-0000-000000000001"
    sid_held = "aaaa1111-0000-0000-0000-000000000002"
    sid_gone = "aaaa1111-0000-0000-0000-000000000003"
    sid_not_tab = "aaaa1111-0000-0000-0000-000000000004"
    sid_busy = "aaaa1111-0000-0000-0000-000000000005"
    sid_recent = "aaaa1111-0000-0000-0000-000000000006"
    sid_nostamp = "aaaa1111-0000-0000-0000-000000000007"
    sid_unreadable = "aaaa1111-0000-0000-0000-000000000008"
    sid_card = "aaaa1111-0000-0000-0000-000000000009"
    sid_watcher = "aaaa1111-0000-0000-0000-000000000010"
    sid_dirty = "aaaa1111-0000-0000-0000-000000000011"
    sid_ambig = "aaaa1111-0000-0000-0000-000000000012"
    sid_resolved = "aaaa1111-0000-0000-0000-000000000013"
    sid_no_pid = "aaaa1111-0000-0000-0000-000000000014"
    sid_held_card = "aaaa1111-0000-0000-0000-000000000015"

    def entry(sid, pid, **overrides):
        rec = {
            "sessionId": sid,
            "pid": pid,
            "status": "idle",
            "entrypoint": "cli",
            "cwd": "",
            "statusUpdatedAt": old_stamp,
            "updatedAt": old_stamp,
        }
        rec.update(overrides)
        return rec

    empty = write_registry(root, "sessions-empty", [])
    missing = os.path.join(root, "sessions-missing")
    held = write_registry(root, "sessions-held", [
        {"file": f"{live_pid}.json", "record": entry(sid_held, live_pid)},
    ])
    gone = write_registry(root, "sessions-gone", [
        {"file": "999999.json", "record": entry(sid_gone, 999999)},
    ])
    not_tab = write_registry(root, "sessions-not-tab", [
        {"file": f"{live_pid}.json", "record": entry(sid_not_tab, live_pid, entrypoint="sdk-cli")},
    ])
    busy = write_registry(root, "sessions-busy", [
        {"file": f"{live_pid}.json", "record": entry(sid_busy, live_pid, status="busy")},
    ])
    recent = write_registry(root, "sessions-recent", [
        {"file": f"{live_pid}.json", "record": entry(sid_recent, live_pid, statusUpdatedAt=recent_stamp, updatedAt=recent_stamp)},
    ])
    nostamp = write_registry(root, "sessions-nostamp", [
        {"file": f"{live_pid}.json", "record": {
            "sessionId": sid_nostamp, "pid": live_pid, "status": "idle", "entrypoint": "cli",
        }},
    ])
    unreadable = write_registry(root, "sessions-unreadable", [
        {"file": f"{live_pid}.json", "record": entry(sid_unreadable, live_pid)},
    ])
    card = write_registry(root, "sessions-card", [
        {"file": f"{live_pid}.json", "record": entry(sid_card, live_pid)},
    ])
    watcher = write_registry(root, "sessions-watcher", [
        {"file": f"{watcher_pid}.json", "record": entry(sid_watcher, watcher_pid)},
    ])
    dirty = write_registry(root, "sessions-dirty", [
        {"file": f"{live_pid}.json", "record": entry(sid_dirty, live_pid, cwd=dirty_cwd)},
    ])
    ambig = write_registry(root, "sessions-ambig", [
        {"file": f"{other_a.pid}.json", "record": entry(sid_ambig, other_a.pid)},
        {"file": f"{other_b.pid}.json", "record": entry(sid_ambig, other_b.pid)},
    ])
    resolved = write_registry(root, "sessions-resolved", [
        {"file": f"{live_pid}.json", "record": entry(sid_resolved, live_pid, cwd=dirty_cwd)},
        {"file": "999998.json", "record": entry(sid_resolved, 999998, cwd=dirty_cwd)},
    ])
    no_pid = write_registry(root, "sessions-no-pid", [
        {"file": "x.json", "record": {"sessionId": sid_no_pid, "status": "idle", "entrypoint": "cli"}},
    ])
    held_card = write_registry(root, "sessions-held-card", [
        {"file": f"{live_pid}.json", "record": entry(sid_held_card, live_pid)},
    ])

    cases = [
        {
            "name": "unknown-session-id-empty-registry",
            "argv": [sid_unknown, "--sessions-dir", empty],
            "registry_dir": empty, "registry_readable": True, "registry_entries": [],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "unknown-session-id-unreadable-registry",
            "argv": [sid_unreadable, "--sessions-dir", missing],
            "registry_dir": missing, "registry_readable": False, "registry_entries": [],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            # argparse's `--opt=value` form: the flag must set the registry dir, not
            # be read as a session id (the Go parser once ignored it).
            "name": "arg-sessions-dir-equals",
            "argv": [f"--sessions-dir={missing}", sid_unreadable],
            "registry_dir": missing, "registry_readable": False, "registry_entries": [],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "held-session",
            "argv": [sid_held, "--sessions-dir", held],
            "registry_dir": held, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_held, live_pid)}],
            "holds": {"holds": {sid_held: {"reason": "operator parked"}}},
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "already-gone",
            "argv": [sid_gone, "--sessions-dir", gone],
            "registry_dir": gone, "registry_readable": True,
            "registry_entries": [{"file": "999999.json", "record": entry(sid_gone, 999999)}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "not-tab",
            "argv": [sid_not_tab, "--sessions-dir", not_tab],
            "registry_dir": not_tab, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_not_tab, live_pid, entrypoint="sdk-cli")}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "busy-target",
            "argv": [sid_busy, "--sessions-dir", busy],
            "registry_dir": busy, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_busy, live_pid, status="busy")}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "not-idle-long-enough-floor",
            "argv": [sid_recent, "--sessions-dir", recent],
            "registry_dir": recent, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_recent, live_pid, statusUpdatedAt=recent_stamp, updatedAt=recent_stamp)}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "not-idle-long-enough-no-stamp",
            "argv": [sid_nostamp, "--sessions-dir", nostamp],
            "registry_dir": nostamp, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": {
                "sessionId": sid_nostamp, "pid": live_pid, "status": "idle", "entrypoint": "cli",
            }}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "gate-held-unreadable-store",
            "argv": [sid_unreadable, "--sessions-dir", unreadable],
            "registry_dir": unreadable, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_unreadable, live_pid)}],
            "attention": {"kind": "unreadable", "payload": None},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "gate-held-open-card",
            "argv": [sid_card, "--sessions-dir", card],
            "registry_dir": card, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_card, live_pid)}],
            "attention": {"kind": "server", "payload": [
                {"item_id": "0123456789abcdef0123456789abcdef", "producer_id": sid_card, "state": "open"},
            ]},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "watcher-alive",
            "argv": [sid_watcher, "--sessions-dir", watcher],
            "registry_dir": watcher, "registry_readable": True,
            "registry_entries": [{"file": f"{watcher_pid}.json", "record": entry(sid_watcher, watcher_pid)}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [watcher_pid],
            "watchers": {str(watcher_pid): {"readable": True, "children": children}},
            "now_ms": now_ms,
        },
        {
            "name": "dirty-worktree",
            "argv": [sid_dirty, "--sessions-dir", dirty],
            "registry_dir": dirty, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_dirty, live_pid, cwd=dirty_cwd)}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid],
            "worktree": {"verdict": "dirty", "tracked": [" M tracked.txt"]},
            "other_occupants": 0,
            "now_ms": now_ms,
        },
        {
            "name": "ambiguous-pid",
            "argv": [sid_ambig, "--sessions-dir", ambig],
            "registry_dir": ambig, "registry_readable": True,
            "registry_entries": [
                {"file": f"{other_a.pid}.json", "record": entry(sid_ambig, other_a.pid)},
                {"file": f"{other_b.pid}.json", "record": entry(sid_ambig, other_b.pid)},
            ],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [other_a.pid, other_b.pid], "now_ms": now_ms,
        },
        {
            "name": "resolved-live-pid-note",
            "argv": [sid_resolved, "--sessions-dir", resolved],
            "registry_dir": resolved, "registry_readable": True,
            "registry_entries": [
                {"file": f"{live_pid}.json", "record": entry(sid_resolved, live_pid, cwd=dirty_cwd)},
                {"file": "999998.json", "record": entry(sid_resolved, 999998, cwd=dirty_cwd)},
            ],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid],
            "worktree": {"verdict": "dirty", "tracked": [" M tracked.txt"]},
            "other_occupants": 0,
            "now_ms": now_ms,
        },
        {
            "name": "ambiguous-pid-no-integer-pid",
            "argv": [sid_no_pid, "--sessions-dir", no_pid],
            "registry_dir": no_pid, "registry_readable": True,
            "registry_entries": [{"file": "x.json", "record": {
                "sessionId": sid_no_pid, "status": "idle", "entrypoint": "cli",
            }}],
            "attention": {"kind": "server", "payload": []},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
        {
            "name": "held-outranks-open-card",
            "argv": [sid_held_card, "--sessions-dir", held_card],
            "registry_dir": held_card, "registry_readable": True,
            "registry_entries": [{"file": f"{live_pid}.json", "record": entry(sid_held_card, live_pid)}],
            "holds": {"holds": {sid_held_card: {"reason": "operator parked"}}},
            "attention": {"kind": "server", "payload": [
                {"item_id": "fedcba9876543210fedcba9876543210", "producer_id": sid_held_card, "state": "open"},
            ]},
            "alive_pids": [live_pid], "now_ms": now_ms,
        },
    ]

    golden_names = {
        "unknown-session-id-empty-registry", "unknown-session-id-unreadable-registry",
        "held-session", "already-gone", "not-tab", "busy-target",
        "not-idle-long-enough-floor", "not-idle-long-enough-no-stamp",
        "gate-held-unreadable-store", "gate-held-open-card", "watcher-alive",
        "dirty-worktree", "ambiguous-pid",
    }
    golden, held_out = [], []
    for case in cases:
        captured = run_case(root, stub, case)
        if case["name"] in golden_names:
            golden.append(captured)
        else:
            held_out.append(captured)
        print(f"{case['name']}: exit={captured['expect']['exit_code']} "
              f"stdout={captured['expect']['stdout'].splitlines()[:2]}")

    with open(os.path.join(HERE, "golden.jsonl"), "w", encoding="utf-8") as handle:
        for row in golden:
            handle.write(json.dumps(row, sort_keys=True) + "\n")
    with open(os.path.join(HERE, "held_out.json"), "w", encoding="utf-8") as handle:
        json.dump(held_out, handle, indent=2, sort_keys=True)
        handle.write("\n")
    print(f"wrote {len(golden)} golden, {len(held_out)} held-out")

    for proc in (live, watcher_parent, other_a, other_b):
        proc.terminate()
    shutil.rmtree(root, ignore_errors=True)


if __name__ == "__main__":
    main()
