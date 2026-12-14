#!/usr/bin/env python3
"""Capture `attention-ask.py post`'s INPUTS + VALIDATION slice into `fixtures.json`.

Run before the Python is ported.

## This is slice 1 of six

`cmd_post` reaches **58 of the script's 68 functions**. Sliced by posting flow rather
than by the guard chain, the six sets are an exact partition of that closure:

| # | slice | functions |
|---|---|---|
| 1 | inputs + validation + payload | 11 |
| 2 | guard chain | 23 |
| 3 | transport | 13 |
| 4 | ledger | 3 |
| 5 | orchestration | 3 |
| 6 | sibling bridge | 5 |

This file pins **slice 1 only**. Slices 2-6 get their own directories beside this one.

## Every case here is refused before transport

Each case exits during argument parsing or validation, so `items` is always `{}` and
the capture cannot mint a real card. `ATTENTION_STORE_URL` still points at a dead
address as a second guard: if a case ever reached transport it would fail loudly
rather than write to the live store.

The store-unreachable case (`FAILED: attention store unreachable …`) is deliberately
**not** here — it is slice 3's transport behaviour, not slice 1's.

## Two facts these fixtures exist to pin

1. **The exit code is not uniform.** `subject-page-malformed` exits **1**; every other
   case exits **2**. A port that returns 2 for every refusal diverges.
2. **The refusal stream is not uniform.** `subject-page-malformed` writes `REFUSED` to
   **stderr**; `expires-at-*`, `ttl-env-unparseable`, `recommend-not-an-option` and
   `no-producer-no-session` write it to **stdout**.

Ordering note: `manager_guard()` loads `manager-menu-guard.py` before `--subject-page`
is validated, so a missing guard module prepends its fail-open warning to that case's
stderr. Run this from a full `scripts/` tree and the warning is absent.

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
