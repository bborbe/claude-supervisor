#!/usr/bin/env python3
"""Capture `attention-ask.py post`'s GUARD-CHAIN slice into `fixtures.json`.

Slice 2 of six; slices 3-6 get their own directories. Every case is refused before
transport, so `items` is `{}` and no card can be minted.

⚠️ `scripts/attention-ask.py` was deleted from master in 8b54316a5 (the port completed).
The fixtures are frozen captures from that revision; re-running this script requires a
checkout at `8b54316a5^`. Usage:
    python3 testdata/attentionaskpost/guards/capture.py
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

# `CLAUDE_CODE_SESSION_ID` is deliberately absent from BASE_ENV: the producer
# refusal case depends on it being unset.
CASES = [
    ("no-producer-no-session", ["post", "--dedup-key", "fx-k", "--payload", "p"], {}),
    ("reload-route-no-subject",
     ["post", "--dedup-key", "fx-k", "--payload", "p", "--producer-id", "fx-producer",
      "--option", "/reload-plugins", "--recommend", "/reload-plugins"], {}),
    ("pane-ask-refusal",
     ["post", "--dedup-key", "fx-k", "--producer-id", "fx-producer",
      "--payload", "please type something into pane 42"], {}),
    ("manager-declined-invalid-id",
     ["post", "--dedup-key", "fx-k", "--payload", "p", "--producer-id", "fx-producer",
      "--manager-declined", "not-a-valid-id"], {}),
]


def main():
    if not os.path.isfile(SCRIPT):
        print(
            f"missing {SCRIPT}: scripts/attention-ask.py was deleted in 8b54316a5; "
            "re-run this capture from a checkout at 8b54316a5^",
            file=sys.stderr,
        )
        return 2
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
    return 0


if __name__ == "__main__":
    sys.exit(main())
