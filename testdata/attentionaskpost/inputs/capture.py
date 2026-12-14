#!/usr/bin/env python3
"""Capture `attention-ask.py post`'s INPUTS + VALIDATION slice into `fixtures.json`.

Slice 1 of six; slices 2-6 get their own directories. Every case is refused before
transport, so `items` is `{}` and no card can be minted; ATTENTION_STORE_URL points at
a dead address as a second guard. The two facts these fixtures pin (non-uniform exit
code, non-uniform refusal stream) and the guard-load ordering note are in README.md.

Usage:
    python3 testdata/attentionaskpost/inputs/capture.py
"""

import json
import os
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(os.path.dirname(HERE)))
SCRIPT = os.path.join(REPO, "scripts", "attention-ask.py")

BASE_ENV = {
    "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
    "ATTENTION_STORE_URL": "http://127.0.0.1:9",  # dead: nothing may reach the real store
    "LANG": "C.UTF-8",
}

CASES = [
    ("no-args", ["post"], {}),
    ("missing-payload", ["post", "--dedup-key", "fx-k"], {}),
    ("expires-at-unparseable", ["post", "--dedup-key", "fx-k", "--payload", "p",
                                "--producer-id", "fx-producer",
                                "--expires-at", "not-a-date"], {}),
    ("expires-at-in-past", ["post", "--dedup-key", "fx-k", "--payload", "p",
                            "--producer-id", "fx-producer",
                            "--expires-at", "2020-01-01T00:00:00Z"], {}),
    ("subject-page-malformed", ["post", "--dedup-key", "fx-k", "--payload", "p",
                                "--producer-id", "fx-producer",
                                "--subject-page", "badformat"], {}),
    ("mechanism-permission", ["post", "--dedup-key", "fx-k", "--payload", "p",
                              "--mechanism", "permission"], {}),
    ("ttl-env-unparseable", ["post", "--dedup-key", "fx-k", "--payload", "p",
                             "--producer-id", "fx-producer"],
     {"ATTENTION_ASK_TTL_HOURS": "abc"}),
    ("recommend-not-an-option", ["post", "--dedup-key", "fx-k", "--payload", "p",
                                 "--producer-id", "fx-producer", "--option", "a",
                                 "--option", "b", "--recommend", "z"], {}),
    ("no-producer-no-session", ["post", "--dedup-key", "fx-k", "--payload", "p"], {}),
]


def main():
    out = []
    for name, argv, extra_env in CASES:
        env = dict(BASE_ENV)
        env.update(extra_env)
        proc = subprocess.run(
            [sys.executable, SCRIPT] + argv,
            capture_output=True, text=True, env=env, timeout=60, cwd=REPO,
        )
        out.append({
            "argv": argv,
            "env": extra_env,
            "exit": proc.returncode,
            "items": {},
            "name": name,
            "stderr": proc.stderr,
            "stdout": proc.stdout,
        })
    print(json.dumps(out, indent=2))


if __name__ == "__main__":
    main()
