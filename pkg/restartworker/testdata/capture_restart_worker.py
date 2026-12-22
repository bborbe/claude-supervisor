#!/usr/bin/env python3
"""Capture restart-worker.py's CLI output for the Go parity fixture.

Run from the repo root at the Python commit named in README.md:

    python3 pkg/restartworker/testdata/capture_restart_worker.py

It builds fabricated session registries and a hold store, runs
`scripts/restart-worker.py` against them and writes the observed stdout and exit
code into `golden.json`.

The stub `claude-wrapper` exists because `restart_worker.registry_entries()`
reaches the registry through `claude-wrapper session-identity --json --entries
--dir <d>`; the stub answers exactly that one call from the fabricated directory so
the capture does not depend on the installed binary.
"""
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "restart-worker.py")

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

SID = "aaaa1111-0000-0000-0000-000000000001"
OTHER = "bbbb2222-0000-0000-0000-000000000002"


def dead_pid_record(sid, pid, status):
    return {"sessionId": sid, "pid": pid, "status": status, "kind": "interactive"}


def main():
    root = tempfile.mkdtemp(prefix="restart-worker-capture-")
    stub = os.path.join(root, "claude-wrapper-stub")
    with open(stub, "w", encoding="utf-8") as handle:
        handle.write(STUB)
    os.chmod(stub, 0o755)

    cases = [
        {
            "name": "would-restart",
            "argv": [SID, "--dry-run"],
            "registry": {"readable": True, "records": [dead_pid_record(SID, 999999999, "idle")]},
            "holds": {"holds": {}},
        },
        {
            "name": "would-restart-reason-before-dry-run",
            "argv": [SID, "--reason", "lapse", "--dry-run"],
            "registry": {"readable": True, "records": [dead_pid_record(SID, 999999999, "idle")]},
            "holds": {"holds": {}},
        },
        {
            "name": "unknown-session-id",
            "argv": [SID, "--dry-run"],
            "registry": {"readable": True, "records": [dead_pid_record(OTHER, 999999999, "idle")]},
            "holds": {"holds": {}},
        },
        {
            "name": "ambiguous-pid",
            "argv": [SID, "--dry-run"],
            "registry": {
                "readable": True,
                "records": [
                    dead_pid_record(SID, 999999999, "idle"),
                    dead_pid_record(SID, 999999998, "idle"),
                ],
            },
            "holds": {"holds": {}},
        },
        {
            "name": "busy-target",
            "argv": [SID, "--dry-run"],
            "registry": {"readable": True, "records": [dead_pid_record(SID, 999999999, "busy")]},
            "holds": {"holds": {}},
        },
        {
            "name": "held-session",
            "argv": [SID, "--dry-run"],
            "registry": {"readable": True, "records": [dead_pid_record(SID, 999999999, "idle")]},
            "holds": {"holds": {SID: {"reason": "operator parked"}}},
        },
        {
            "name": "cannot-tell",
            "argv": [SID, "--dry-run"],
            "registry": {"readable": False, "records": []},
            "holds": {"holds": {}},
        },
        {
            "name": "restart-not-here",
            "argv": [SID],
            "registry": {"readable": True, "records": [dead_pid_record(SID, 999999999, "idle")]},
            "holds": {"holds": {}},
        },
        {
            "name": "missing-session-id",
            "argv": ["--dry-run"],
            "registry": {"readable": True, "records": [dead_pid_record(SID, 999999999, "idle")]},
            "holds": {"holds": {}},
        },
    ]

    golden = []
    for case in cases:
        sessions = os.path.join(root, case["name"] + "-sessions")
        if case["registry"]["readable"]:
            os.makedirs(sessions, exist_ok=True)
            for index, record in enumerate(case["registry"]["records"]):
                with open(os.path.join(sessions, "%d.json" % index), "w", encoding="utf-8") as handle:
                    json.dump(record, handle)
        else:
            # A path that exists and is not a directory: unreadable registry.
            with open(sessions, "w", encoding="utf-8") as handle:
                handle.write("not a directory")
        holds_path = os.path.join(root, case["name"] + "-holds.json")
        with open(holds_path, "w", encoding="utf-8") as handle:
            json.dump(case["holds"], handle)

        env = dict(os.environ)
        env.update({
            "CLAUDE_WRAPPER_BIN": stub,
            "SUPERVISOR_SESSIONS_DIR": sessions,
            "SUPERVISOR_SESSION_HOLDS": holds_path,
        })
        proc = subprocess.run(
            [sys.executable, SCRIPT, *case["argv"]],
            capture_output=True, text=True, env=env, cwd=REPO, timeout=60,
        )
        golden.append({
            "name": case["name"],
            "argv": case["argv"],
            "registry": case["registry"],
            "holds": case["holds"],
            "expect": {
                "stdout": proc.stdout,
                "exit_code": proc.returncode,
            },
        })
        print("%-40s exit=%d stdout=%r" % (case["name"], proc.returncode, proc.stdout))

    out_path = os.path.join(HERE, "golden.json")
    with open(out_path, "w", encoding="utf-8") as handle:
        json.dump(golden, handle, indent=2)
        handle.write("\n")
    print("wrote %s (%d cases)" % (out_path, len(golden)))


if __name__ == "__main__":
    main()
