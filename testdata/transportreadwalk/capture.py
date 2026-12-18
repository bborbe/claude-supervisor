#!/usr/bin/env python3
"""Capture `transport-read-walk.py`'s behaviour into `fixtures.json`.

The corpus is synthetic and committed, not the live `scripts/` directory: the walk
enumerates every `.py` beside itself, so capturing against `scripts/` would pin a
fixture that changes whenever any unrelated script is added or removed. The corpus
carries a copy of `transport-read-walk.py` itself (`corpus/transport-read-walk.py`),
which is the script this fixture was captured from — the walk parses itself too, so
its own functions and edges are part of the captured output.

The Go port's parity test replays every case in `fixtures.json` against a staged
copy of the corpus and asserts identical stderr and exit code, byte-identical stdout
for the text and refusal cases, and stdout equality with the JSON `edges`/`reached`
arrays compared sorted.

Usage:
    python3 -I testdata/transportreadwalk/capture.py
"""

import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
CORPUS = os.path.join(HERE, "corpus")

#: (name, argv) — one success per output shape, plus a refusal that argparse owns.
CASES = [
    ("text", []),
    ("json", ["--json"]),
    ("refusal-unknown-flag", ["--no-such-flag"]),
]


def stage(root):
    """Copy the corpus into `root`, so the walk sees only the corpus."""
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
