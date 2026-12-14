#!/usr/bin/env python3
"""Capture parity fixtures for `fleet-snapshot.py` (the twelfth helper batch).

    python3 -I testdata/cmdhelpers/capture_batch12.py <repo-root> <out-dir>

Each case feeds a JSON payload on stdin with `--digest-path` pointed at a temp file, and
records `stdout`, `stderr`, `exit` and the digest marker written (or not).

`swept_at` is a wall-clock stamp no fixture can pin, so every occurrence is recorded as
`<TS>`; `<DIGEST>` stands for the temp path. The marker's first line is compared whole
apart from that stamp.

The oracle is the Python, captured BEFORE its deletion; the Go test asserts against this
file and never regenerates it.
"""
import json
import os
import re
import subprocess
import sys
import tempfile

SID1 = "11111111-1111-4111-8111-111111111111"
SID2 = "22222222-2222-4222-8222-222222222222"

STAMP = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z")

CASES = [
    {"name": "writes the digest marker", "payload": {SID1: {"status": "running"}, SID2: {"status": "idle"}}},
    {"name": "accepts the sessions wrapper", "payload": {"sessions": {SID1: {"status": "running"}}}},
    {"name": "accepts a list of objects", "payload": [{"status": "running"}, {"status": "idle"}]},
    {"name": "refuses an empty payload", "payload": {}},
    {"name": "refuses an empty sessions wrapper", "payload": {"sessions": {}}},
    {"name": "refuses an error envelope", "payload": {"error": "roster read failed"}},
    {"name": "refuses a scalar entry", "payload": {SID1: "running"}},
    {"name": "refuses a list of scalars", "payload": ["running", "idle"]},
    {"name": "refuses without a digest path", "payload": {SID1: {"status": "running"}}, "no_digest": True},
    {"name": "honours FLEET_SNAPSHOT_DIGEST_PATH", "payload": {SID1: {"status": "running"}}, "env_digest": True},
]


def run_case(script, case, root):
    digest = os.path.join(root, "round.digest")
    if os.path.exists(digest):
        os.remove(digest)
    env = dict(os.environ)
    env.pop("FLEET_SNAPSHOT_DIGEST_PATH", None)
    args = []
    if case.get("env_digest"):
        env["FLEET_SNAPSHOT_DIGEST_PATH"] = digest
    elif not case.get("no_digest"):
        args = ["--digest-path", digest]

    proc = subprocess.run([sys.executable, "-I", script] + args,
                          input=json.dumps(case["payload"]),
                          capture_output=True, text=True, cwd=root, env=env)

    marker = None
    if os.path.exists(digest):
        with open(digest, encoding="utf-8") as fh:
            marker = fh.read()

    def scrub(text):
        if text is None:
            return None
        text = text.replace(digest, "<DIGEST>").replace(root, "<ROOT>")
        return STAMP.sub("<TS>", text)

    return {
        "name": case["name"],
        "stdout": scrub(proc.stdout),
        "stderr": scrub(proc.stderr),
        "exit": proc.returncode,
        "marker": scrub(marker),
    }


def main():
    if len(sys.argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    repo, out_dir = sys.argv[1], sys.argv[2]
    script = os.path.join(os.path.abspath(repo), "scripts", "fleet-snapshot.py")
    if not os.path.exists(script):
        print("capture refused: oracle missing at %s" % script, file=sys.stderr)
        return 1
    cases = []
    with tempfile.TemporaryDirectory() as root:
        for case in CASES:
            cases.append(run_case(script, case, root))
    os.makedirs(out_dir, exist_ok=True)
    target = os.path.join(out_dir, "fleet_snapshot.json")
    with open(target, "w", encoding="utf-8") as fh:
        json.dump(cases, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print("captured %d cases -> %s" % (len(cases), target))
    return 0


if __name__ == "__main__":
    sys.exit(main())
