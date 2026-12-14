#!/usr/bin/env python3
"""Capture parity fixtures for `fleet-register.py` (the eleventh helper batch).

    python3 -I testdata/cmdhelpers/capture_batch11.py <repo-root> <out-dir>

Every case runs the Python in a temp cwd with its registration directory pointed at a
temp dir, and records `args`, `stdout`, `stderr`, `exit`, and the registration file it
wrote (or did not). `<DIR>` stands for that temp directory in every recorded string.

`resolved_at` is a wall-clock stamp no fixture can pin, so it is recorded as `<TS>`; the
Go test asserts every other field byte-for-byte and only that the stamp is a valid
RFC3339 instant.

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
    {"name": "writes the registration", "args": ["--session-id", SID, "--vault", "private-personal"]},
    {"name": "vault defaults to the cwd basename", "args": ["--session-id", SID], "cwd_name": "some-vault"},
    {"name": "re-running is idempotent", "args": ["--session-id", SID, "--vault", "v"], "twice": True},
    {"name": "refuses a traversal id", "args": ["--session-id", "../evil", "--vault", "v"]},
    {"name": "refuses a dot id", "args": ["--session-id", ".", "--vault", "v"]},
    {"name": "refuses a backslash id", "args": ["--session-id", "a\\b", "--vault", "v"]},
    {"name": "refuses an empty id", "args": ["--session-id", "", "--vault", "v"]},
    {"name": "honours SUPERVISOR_WORKER_MANAGER_DIR", "args": ["--session-id", SID, "--vault", "v"],
     "env": "SUPERVISOR_WORKER_MANAGER_DIR"},
    {"name": "falls back to WORKER_MANAGER_STATE_DIR", "args": ["--session-id", SID, "--vault", "v"],
     "env": "WORKER_MANAGER_STATE_DIR"},
]


def run_case(script, case, root):
    work = os.path.join(root, "cwd")
    os.makedirs(work, exist_ok=True)
    if case.get("cwd_name"):
        work = os.path.join(root, case["cwd_name"])
        os.makedirs(work, exist_ok=True)
    regdir = os.path.join(root, "reg-%s" % re.sub(r"\W+", "-", case["name"]))
    os.makedirs(regdir, exist_ok=True)
    env = dict(os.environ)
    env.pop("SUPERVISOR_WORKER_MANAGER_DIR", None)
    env.pop("WORKER_MANAGER_STATE_DIR", None)
    if case.get("env"):
        env[case["env"]] = regdir
    else:
        env["SUPERVISOR_WORKER_MANAGER_DIR"] = regdir

    runs = 2 if case.get("twice") else 1
    proc = None
    for _ in range(runs):
        proc = subprocess.run([sys.executable, "-I", script] + case["args"],
                              capture_output=True, text=True, cwd=work, env=env)

    def scrub(text):
        return text.replace(regdir, "<DIR>").replace(root, "<ROOT>")

    files = {}
    for name in sorted(os.listdir(regdir)):
        path = os.path.join(regdir, name)
        with open(path, encoding="utf-8") as fh:
            payload = json.load(fh)
        payload["resolved_at"] = "<TS>"
        files[name] = payload

    return {
        "name": case["name"],
        "args": case["args"],
        "stdout": scrub(proc.stdout),
        "stderr": scrub(proc.stderr),
        "exit": proc.returncode,
        "files": files,
    }


def main():
    if len(sys.argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    repo, out_dir = sys.argv[1], sys.argv[2]
    script = os.path.join(os.path.abspath(repo), "scripts", "fleet-register.py")
    # The oracle must still exist: once it is deleted a re-capture would write a fixture
    # full of "can't open file" cases over a good one, silently.
    if not os.path.exists(script):
        print("capture refused: oracle missing at %s" % script, file=sys.stderr)
        return 1
    cases = []
    with tempfile.TemporaryDirectory() as root:
        for case in CASES:
            cases.append(run_case(script, case, root))
    os.makedirs(out_dir, exist_ok=True)
    target = os.path.join(out_dir, "fleet_register.json")
    with open(target, "w", encoding="utf-8") as fh:
        json.dump(cases, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print("captured %d cases -> %s" % (len(cases), target))
    return 0


if __name__ == "__main__":
    sys.exit(main())
