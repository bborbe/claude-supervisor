#!/usr/bin/env python3
"""Capture parity fixtures for `live-workers.py` (the fourteenth helper batch).

    python3 -I testdata/cmdhelpers/capture_batch14.py <repo-root> <out-dir>

Each case builds a heartbeat store in a temp dir — stamp files with controlled mtimes, an
optional cluster-reachability marker, an optional malformed record — and runs the Python
against it with `--dir` and a fixed `--ttl`.

`age` is measured from the file's mtime, so the fixture pins the mtime OFFSET rather than a
wall clock: each stamp is written `age` seconds before "now", and the run's `--ttl` decides
the verdict. `<DIR>` stands for the store path.

The oracle is the Python, captured BEFORE its deletion; the Go test asserts against this
file and never regenerates it.
"""
import json
import os
import re
import subprocess
import sys
import tempfile
import time

TTL = 60
SID1 = "11111111-1111-4111-8111-111111111111"
SID2 = "22222222-2222-4222-8222-222222222222"
CLUSTER = "33333333-3333-4333-8333-333333333333"

CASES = [
    # name, stamps {filename: (age_seconds, record|None|"BAD")}, reachability age or None, args
    {"name": "lists one live worker", "stamps": {SID1 + ".json": (5, {"pid": 42, "mode": "headless"})},
     "args": ["--list"]},
    {"name": "lists sorted by session id",
     "stamps": {SID2 + ".json": (5, {"pid": 2}), SID1 + ".json": (6, {"pid": 1})}, "args": ["--list"]},
    {"name": "an empty store is not an error", "stamps": {}, "args": ["--list"]},
    {"name": "count prints the integer", "stamps": {SID1 + ".json": (5, {"pid": 42})}, "args": ["--count"]},
    {"name": "count of an empty store is zero", "stamps": {}, "args": ["--count"]},
    {"name": "check LIVE", "stamps": {SID1 + ".json": (5, {"pid": 42})}, "args": ["--check", SID1]},
    {"name": "check STALE", "stamps": {SID1 + ".json": (90, {"pid": 42})}, "args": ["--check", SID1]},
    {"name": "check an absent id is STALE", "stamps": {}, "args": ["--check", SID1]},
    {"name": "a stale stamp is dropped from the list", "stamps": {SID1 + ".json": (90, {"pid": 42})},
     "args": ["--list"]},
    {"name": "a fresh stamp with bad json is still live",
     "stamps": {SID1 + ".json": (5, "BAD")}, "args": ["--list"]},
    {"name": "a stale cluster stamp with no mirror is unknown",
     "stamps": {CLUSTER + ".json": (90, {"pid": 7, "source": "cluster"})}, "args": ["--list"]},
    {"name": "a stale cluster stamp with a fresh mirror is dropped",
     "stamps": {CLUSTER + ".json": (90, {"pid": 7, "source": "cluster"})}, "reachability": 5,
     "args": ["--list"]},
    {"name": "check on an unknown cluster worker", "stamps": {CLUSTER + ".json": (90, {"pid": 7, "source": "cluster"})},
     "args": ["--check", CLUSTER]},
    {"name": "count includes an unknown cluster worker",
     "stamps": {CLUSTER + ".json": (90, {"pid": 7, "source": "cluster"})}, "args": ["--count"]},
    {"name": "an unreadable store is UNKNOWN", "stamps": None, "args": ["--list"]},
]


def build_store(root, case, now):
    # A FRESH store per case: a shared one leaks the previous case's stamps into this
    # one, and the fixture then records the leak instead of the case.
    store = os.path.join(root, "store-" + re.sub(r"\W+", "-", case["name"]))
    os.makedirs(store, exist_ok=True)
    stamps = case.get("stamps")
    if stamps is None:
        # Simulate an unreadable store by pointing --dir at a regular FILE.
        store = os.path.join(root, "not-a-dir")
        with open(store, "w", encoding="utf-8") as fh:
            fh.write("x")
        return store
    for name, (age, record) in stamps.items():
        path = os.path.join(store, name)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(record if record == "BAD" else json.dumps(record))
        stamp_at = now - age
        os.utime(path, (stamp_at, stamp_at))
    if case.get("reachability") is not None:
        path = os.path.join(store, "_cluster-reachability.json")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write("{}")
        stamp_at = now - case["reachability"]
        os.utime(path, (stamp_at, stamp_at))
    return store


def run_case(script, case, root):
    now = time.time()
    store = build_store(root, case, now)
    args = ["--dir", store, "--ttl", str(TTL)] + case["args"]
    proc = subprocess.run([sys.executable, "-I", script] + args,
                          capture_output=True, text=True, cwd=root)

    def scrub(text):
        if text is None:
            return None
        text = text.replace(store, "<DIR>").replace(root, "<ROOT>")
        # ages are measured against a live clock; pin them so the fixture is stable
        import re
        text = re.sub(r"age \d+(\.\d+)?s", "age <N>s", text)
        # `--check` phrases the same reading as `stamped N.Ns ago`.
        return re.sub(r"stamped \d+(\.\d+)?s ago", "stamped <N>s ago", text)

    return {
        "name": case["name"],
        "args": case["args"],
        "stdout": scrub(proc.stdout),
        "stderr": scrub(proc.stderr),
        "exit": proc.returncode,
    }


def main():
    if len(sys.argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    repo, out_dir = sys.argv[1], sys.argv[2]
    script = os.path.join(os.path.abspath(repo), "scripts", "live-workers.py")
    if not os.path.exists(script):
        print("capture refused: oracle missing at %s" % script, file=sys.stderr)
        return 1
    cases = []
    with tempfile.TemporaryDirectory() as root:
        for case in CASES:
            cases.append(run_case(script, case, root))
    os.makedirs(out_dir, exist_ok=True)
    target = os.path.join(out_dir, "live_workers.json")
    with open(target, "w", encoding="utf-8") as fh:
        json.dump(cases, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print("captured %d cases -> %s" % (len(cases), target))
    return 0


if __name__ == "__main__":
    sys.exit(main())
