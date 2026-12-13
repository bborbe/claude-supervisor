#!/usr/bin/env python3
"""Capture `transport-read-walk.py`'s behaviour into `fixtures.json`.

Run before the Python is deleted. The Go port's parity test replays every case in
`fixtures.json` against the same corpus and asserts byte-identical stdout and an
identical exit code.

The corpus is synthetic and committed, not the live `scripts/` directory: the walk
enumerates every `.py` beside itself, so capturing against `scripts/` would pin a
fixture that changes whenever any unrelated script is added or removed.

Usage:
    python3 testdata/transportreadwalk/capture.py
"""

import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "transport-read-walk.py")
CORPUS = os.path.join(HERE, "corpus")

#: (name, argv) — one success per output shape, plus a refusal that argparse owns.
CASES = [
    ("text", []),
    ("json", ["--json"]),
    ("refusal-unknown-flag", ["--no-such-flag"]),
]


def stage(root):
    """Copy the script and the corpus into `root`, so the walk sees only the corpus."""
    shutil.copy2(SCRIPT, os.path.join(root, "transport-read-walk.py"))
    for name in sorted(os.listdir(CORPUS)):
        shutil.copy2(os.path.join(CORPUS, name), os.path.join(root, name))


def capture(name, argv):
    with tempfile.TemporaryDirectory() as root:
        stage(root)
        proc = subprocess.run(
            [sys.executable, "transport-read-walk.py", *argv],
            cwd=root,
            capture_output=True,
            text=True,
            env=dict(os.environ, PYTHONHASHSEED="0"),
        )
    return {
        "name": name,
        "args": argv,
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
    }


def main():
    fixtures = [capture(name, argv) for name, argv in CASES]
    out = os.path.join(HERE, "fixtures.json")
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for case in fixtures:
        print("%-24s exit=%d stdout=%d bytes" % (case["name"], case["exit"], len(case["stdout"])))
    return 0


if __name__ == "__main__":
    sys.exit(main())
