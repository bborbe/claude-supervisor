#!/usr/bin/env python3
"""Capture `attention-ask.py post`'s ORCHESTRATION slice into `fixtures.json`.

Slice 5 of six; slice 6 gets its own directory. Every case runs the frozen CLI
against a dead store, so nothing can reach the real attention store. Usage:
    python3 testdata/attentionaskpost/orchestration/capture.py \
        --scripts <checkout>/scripts --out testdata/attentionaskpost/orchestration/fixtures.json
"""

import json
import os
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))
SCRIPTS = os.environ.get("ATTENTION_ASK_SCRIPTS") or os.path.join(REPO, "scripts")
OUT = None
if "--scripts" in sys.argv:
    SCRIPTS = sys.argv[sys.argv.index("--scripts") + 1]
if "--out" in sys.argv:
    OUT = sys.argv[sys.argv.index("--out") + 1]
SCRIPT = os.path.join(SCRIPTS, "attention-ask.py")

BASE_ENV = {
    "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
    "ATTENTION_STORE_URL": "http://127.0.0.1:9",
    "ATTENTION_STATE_DIR": "/tmp/attentionaskpost-orchestration-capture",
    "LANG": "C.UTF-8",
}

CASES = [
    ("ack-with-option",
     ["post", "--dedup-key", "fx-k", "--producer-id", "fx-producer",
      "--payload", "p", "--mechanism", "ack", "--option", "yes"]),
    ("empty-option-label",
     ["post", "--dedup-key", "fx-k", "--producer-id", "fx-producer",
      "--payload", "p", "--option", ""]),
    ("recommend-not-in-options",
     ["post", "--dedup-key", "fx-k", "--producer-id", "fx-producer",
      "--payload", "p", "--option", "a", "--recommend", "b"]),
    ("store-unreachable-ack",
     ["post", "--dedup-key", "fx-k", "--producer-id", "fx-producer",
      "--payload", "p", "--mechanism", "ack"]),
]


def main():
    if not os.path.isfile(SCRIPT):
        print(
            f"missing {SCRIPT}: scripts/attention-ask.py was deleted in 8b54316a5; "
            "point --scripts at a checkout of a4561d23e",
            file=sys.stderr,
        )
        return 2
    out = []
    for name, argv in CASES:
        env = dict(BASE_ENV)
        proc = subprocess.run(
            [sys.executable, SCRIPT] + argv,
            capture_output=True, text=True, env=env, timeout=60, cwd=SCRIPTS,
        )
        out.append({
            "argv": argv,
            "name": name,
            "exit": proc.returncode,
            "stderr": proc.stderr,
            "stdout": proc.stdout,
        })
    rendered = json.dumps(out, indent=2, sort_keys=True)
    if OUT:
        with open(OUT, "w", encoding="utf-8") as handle:
            handle.write(rendered + "\n")
    else:
        print(rendered)
    return 0


if __name__ == "__main__":
    sys.exit(main())
