#!/usr/bin/env python3
"""Capture the parity fixture for `takeover-leg` from the Python before the Go port.

Runs the real `scripts/takeover-leg.py` `main()` over a throwaway vault root. Only
the resolver is stubbed (`owner.keeper_detail`), exactly as the Python suite does, so
no case reads this machine's live session state. The two interpreter-only fail-closed
branches (`resolver unavailable` when owner.py cannot load, and `resolver error` when
the resolver raises) have no Go analogue because the resolver is compiled in; they are
recorded as a deviation in testdata/cmdhelpers/README.md and not captured here.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch34.py

Writes testdata/cmdhelpers/takeover_leg.json. Never regenerated from the Go.
"""
import contextlib
import importlib.util
import io
import json
import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(ROOT, "scripts", "takeover-leg.py")

spec = importlib.util.spec_from_file_location("takeover_leg", SCRIPT)
tl = importlib.util.module_from_spec(spec)
spec.loader.exec_module(tl)

OWNER = "owner"
CANNOT_TELL = "cannot-tell"


def own(verdict, reason, session, loop, session_id="", detail=""):
    return tl.owner.Ownership(verdict, reason, session, loop, session_id, detail)


def live(verdict=OWNER, reason="live-armed"):
    return own(verdict, reason, "LIVE", "OK")


def absent(verdict=CANNOT_TELL, reason="session UNKNOWN"):
    return own(verdict, reason, "UNKNOWN", "UNKNOWN")


# (name, argv template, outcome (tier, Ownership|None) or None for no resolver call,
#  held_out)
CASES = [
    ("a live goal manager holds the topic nudge",
     ["--vault", "<ROOT>/vault", "--tier", "topic", "--action", "nudge",
      "--goal", "A Goal"],
     ("goal", live()), False),
    ("a taken-over goal is nudged by the topic",
     ["--vault", "<ROOT>/vault", "--tier", "topic", "--action", "nudge",
      "--goal", "A Goal"],
     ("topic", live()), False),
    ("a taken-over goal is reaped by the topic",
     ["--vault", "<ROOT>/vault", "--tier", "topic", "--action", "reap",
      "--goal", "A Goal"],
     ("topic", live()), False),
    ("a higher goal tier reports when the topic keeps the row",
     ["--vault", "<ROOT>/vault", "--tier", "goal", "--action", "reap",
      "--goal", "A Goal"],
     ("topic", live()), True),
    ("a fleet tier holds when the topic keeps the row",
     ["--vault", "<ROOT>/vault", "--tier", "fleet", "--action", "nudge",
      "--goal", "A Goal"],
     ("topic", live()), False),
    ("the takeover gate never opens a worker",
     ["--vault", "<ROOT>/vault", "--tier", "topic", "--action", "open",
      "--goal", "A Goal"],
     ("topic", live()), False),
    ("an open action from the goal tier is still waiting",
     ["--vault", "<ROOT>/vault", "--tier", "goal", "--action", "open",
      "--goal", "A Goal"],
     ("goal", live()), False),
    ("a goal tier acts on its own row",
     ["--vault", "<ROOT>/vault", "--tier", "goal", "--action", "nudge",
      "--goal", "A Goal"],
     ("goal", live()), False),
    ("a fleet tier acts on a fleet-owned row",
     ["--vault", "<ROOT>/vault", "--tier", "fleet", "--action", "nudge",
      "--goal", "A Goal"],
     ("fleet", None), False),
    ("a fleet-owned row is reported by the topic tier",
     ["--vault", "<ROOT>/vault", "--tier", "topic", "--action", "nudge",
      "--goal", "A Goal"],
     ("fleet", None), False),
    ("a goal-less task under a live topic is the topic's",
     ["--vault", "<ROOT>/vault", "--tier", "topic", "--action", "nudge",
      "--task-topic", "A Topic"],
     ("topic", live()), False),
    ("a cannot-tell owner holds",
     ["--vault", "<ROOT>/vault", "--tier", "topic", "--action", "nudge",
      "--goal", "A Goal"],
     ("topic", absent()), False),
    ("missing --vault holds with exit 2",
     ["--tier", "topic", "--action", "nudge", "--goal", "A Goal"],
     None, False),
    ("a vault path that does not exist holds with exit 2",
     ["--vault", "<ROOT>/missing", "--tier", "topic", "--action", "nudge",
      "--goal", "A Goal"],
     None, False),
    ("missing subject holds with exit 2",
     ["--vault", "<ROOT>/vault", "--tier", "topic"],
     None, False),
    ("an invalid tier is an argparse refusal",
     ["--tier", "nope"],
     None, False),
    ("--help prints the parser help",
     ["--help"],
     None, False),
]


def outcome_record(outcome):
    if outcome is None:
        return None
    tier, ownership = outcome
    if ownership is None:
        return {"tier": tier, "own": None}
    return {
        "tier": tier,
        "own": {
            "verdict": ownership.verdict,
            "reason": ownership.reason,
            "session": ownership.session,
            "loop": ownership.loop,
            "session_id": ownership.session_id,
            "detail": ownership.detail,
        },
    }


def main():
    cases = []
    saved_argv0 = sys.argv[0]
    sys.argv[0] = "takeover-leg.py"
    try:
        for index, (name, argv, outcome, held_out) in enumerate(CASES):
            root = tempfile.mkdtemp()
            os.makedirs(os.path.join(root, "vault"), exist_ok=True)
            if outcome is not None:
                tier, ownership = outcome
                tl.owner.keeper_detail = lambda *_a, _o=ownership, _t=tier, **_k: (
                    _t, _o, [])
            argv_resolved = [a.replace("<ROOT>", root) for a in argv]
            stdout, stderr = io.StringIO(), io.StringIO()
            try:
                with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
                    try:
                        exit_code = tl.main(argv_resolved)
                    except SystemExit as exc:
                        exit_code = exc.code if isinstance(exc.code, int) else 2
            finally:
                pass
            record = {
                "name": name,
                "held_out": held_out,
                "index": index,
                "argv": argv,
                "outcome": outcome_record(outcome),
                "exit": exit_code,
                "stdout": stdout.getvalue().replace(root, "<ROOT>"),
                "stderr": stderr.getvalue().replace(root, "<ROOT>"),
            }
            cases.append(record)
    finally:
        sys.argv[0] = saved_argv0
    out = os.path.join(HERE, "takeover_leg.json")
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for i, record in enumerate(cases):
            line = json.dumps(record)
            handle.write(line + (",\n" if i < len(cases) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(cases)} cases -> {out}")


if __name__ == "__main__":
    main()
