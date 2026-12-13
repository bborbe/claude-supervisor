#!/usr/bin/env python3
"""Replay a recorded manager transcript's wake lines through one tree's admission.

    wake-loop-replay.py --transcript <file> --tree <checkout> [--items <fixture>] [--registry <dir>]

For every `attention gate: <token>` line in the transcript this runs
`<tree>/scripts/gate-admit.py <token>` and counts a dispatch only when that exits 0.

⚠️ **A tree with no `scripts/gate-admit.py` admits every line.** That is not a fallback in
this driver — it is the pre-guard build's actual behaviour, and it is the half of DoD2's
differential that proves the observable belongs to the guard: the same transcript, the same
driver, two trees. A driver that refused on a missing script would make both runs identical
and the comparison worthless.

The dispatch is a **count**, not a print: an implementation that echoed a verdict and
dispatched anyway would score the same as a correct one if this read stdout alone.

Usage notes
-----------
* The transcript is any file containing wake lines; only lines matching
  `attention gate: <token>` are replayed (`attention cleared:` lines are not gates).
* `--items` / `--registry` are passed through to the admission, so a replay runs against a
  captured store snapshot rather than the live store.
* Exit status is always 0 — the verdict is the printed counts, and a non-zero exit would be
  indistinguishable from a broken run.
"""

import argparse
import os
import re
import subprocess
import sys

#: `attention gate: <token> (<session>): <label>` — the token is the first word after the prefix.
WAKE_LINE = re.compile(r"attention gate:\s*([^\s()]+)")


def tokens_from(path):
    """Every wake-line token in the transcript, in order."""
    out = []
    with open(path, encoding="utf-8") as handle:
        for line in handle:
            match = WAKE_LINE.search(line)
            if match:
                out.append(match.group(1))
    return out


def admit(tree, token, items=None, registry=None):
    """True when this tree admits the token. A tree without the admission admits everything."""
    script = os.path.join(tree, "scripts", "gate-admit.py")
    if not os.path.isfile(script):
        return True
    argv = [sys.executable, script, token]
    if items:
        argv += ["--items", items]
    if registry:
        argv += ["--registry", registry]
    return subprocess.run(argv, capture_output=True, text=True).returncode == 0


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--transcript", required=True, help="file holding the wake lines")
    parser.add_argument("--tree", required=True, help="checkout whose scripts/gate-admit.py to run")
    parser.add_argument("--items", default="", help="store-snapshot fixture passed to the admission")
    parser.add_argument("--registry", default="", help="session registry dir passed to the admission")
    args = parser.parse_args(argv)

    tokens = tokens_from(args.transcript)
    admitted = [t for t in tokens if admit(args.tree, t, args.items or None, args.registry or None)]

    for token in tokens:
        print("%s %s" % ("dispatch" if token in admitted else "skip    ", token))
    print("tokens=%d dispatches=%d skipped=%d tree=%s"
          % (len(tokens), len(admitted), len(tokens) - len(admitted), args.tree))
    return 0


if __name__ == "__main__":
    sys.exit(main())
