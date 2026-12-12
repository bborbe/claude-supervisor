#!/usr/bin/env python3
"""Capture parity fixtures for `heartbeat-state.py` (the thirteenth helper batch).

    python3 -I testdata/cmdhelpers/capture_batch13.py <repo-root> <out-dir>

Each case runs the Python with its state directory pointed at a temp dir, feeds a hook
payload on stdin, and records `args`, `stdout`, `stderr`, `exit`, and the state records
left behind.

`at` is a wall-clock stamp no fixture can pin, so it is recorded as `<TS>`; `<DIR>` stands
for the temp state directory. The contract is fail-open: every case is expected to exit 0
with empty stdout and stderr, and the assertions are about what was (not) written.

The oracle is the Python, captured BEFORE its deletion; the Go test asserts against this
file and never regenerates it.
"""
import json
import os
import re
import subprocess
import sys
import tempfile

SID = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"

CASES = [
    {"name": "records busy", "args": ["busy"], "stdin": {"session_id": SID}},
    {"name": "records idle", "args": ["idle"], "stdin": {"session_id": SID}},
    {"name": "records waiting-on-operator", "args": ["waiting-on-operator"], "stdin": {"session_id": SID}},
    {"name": "clear removes the record", "args": ["clear"], "stdin": {"session_id": SID}, "seed": True},
    {"name": "clear with no record is silent", "args": ["clear"], "stdin": {"session_id": SID}},
    {"name": "an unknown state writes nothing", "args": ["nonsense"], "stdin": {"session_id": SID}},
    {"name": "no argument writes nothing", "args": [], "stdin": {"session_id": SID}},
    {"name": "a traversal id writes nothing", "args": ["busy"], "stdin": {"session_id": "../evil"}},
    {"name": "a dot id writes nothing", "args": ["busy"], "stdin": {"session_id": "."}},
    {"name": "an id with a slash writes nothing", "args": ["busy"], "stdin": {"session_id": "a/b"}},
    {"name": "no session id writes nothing", "args": ["busy"], "stdin": {}},
    {"name": "the kill switch writes nothing", "args": ["busy"], "stdin": {"session_id": SID}, "off": True},
    {"name": "unparseable stdin writes nothing", "args": ["busy"], "raw": "not json"},
    {"name": "an empty payload writes nothing", "args": ["busy"], "raw": ""},
]


def run_case(script, case, root):
    state_dir = os.path.join(root, "state")
    os.makedirs(state_dir, exist_ok=True)
    # Start every case from an empty directory so "what was written" is unambiguous.
    for name in os.listdir(state_dir):
        os.remove(os.path.join(state_dir, name))

    if case.get("seed"):
        with open(os.path.join(state_dir, SID + ".json"), "w", encoding="utf-8") as fh:
            fh.write('{"session_id": "%s", "state": "idle", "at": "2026-01-01T00:00:00Z"}\n' % SID)

    env = dict(os.environ)
    env["SUPERVISOR_HEARTBEAT_STATE_DIR"] = state_dir
    env.pop("SUPERVISOR_HEARTBEAT_STATE", None)
    if case.get("off"):
        env["SUPERVISOR_HEARTBEAT_STATE"] = "off"

    if "raw" in case:
        stdin_text = case["raw"]
    else:
        stdin_text = json.dumps(case["stdin"])

    proc = subprocess.run([sys.executable, "-I", script] + case["args"],
                          input=stdin_text, capture_output=True, text=True,
                          cwd=root, env=env)

    records = {}
    for name in sorted(os.listdir(state_dir)):
        if ".tmp" in name:
            records[name] = "<TEMP LEFT BEHIND>"
            continue
        with open(os.path.join(state_dir, name), encoding="utf-8") as fh:
            payload = json.load(fh)
        payload["at"] = "<TS>"
        records[name] = payload

    def scrub(text):
        if text is None:
            return None
        return text.replace(state_dir, "<DIR>").replace(root, "<ROOT>")

    return {
        "name": case["name"],
        "args": case["args"],
        "stdout": scrub(proc.stdout),
        "stderr": scrub(proc.stderr),
        "exit": proc.returncode,
        "records": records,
    }


def main():
    if len(sys.argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    repo, out_dir = sys.argv[1], sys.argv[2]
    script = os.path.join(os.path.abspath(repo), "scripts", "heartbeat-state.py")
    if not os.path.exists(script):
        print("capture refused: oracle missing at %s" % script, file=sys.stderr)
        return 1
    cases = []
    with tempfile.TemporaryDirectory() as root:
        for case in CASES:
            cases.append(run_case(script, case, root))
    os.makedirs(out_dir, exist_ok=True)
    target = os.path.join(out_dir, "heartbeat_state.json")
    with open(target, "w", encoding="utf-8") as fh:
        json.dump(cases, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print("captured %d cases -> %s" % (len(cases), target))
    return 0


if __name__ == "__main__":
    sys.exit(main())
