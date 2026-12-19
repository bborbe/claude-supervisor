#!/usr/bin/env python3
"""Capture the `flagged-rows.py` `eligible()` parity fixture from the Python.

Run from the repo root, with `scripts/flagged-rows.py` still present:

    python3 pkg/testdata/capture_flagged_eligible.py \
        > pkg/testdata/flagged_eligible_golden.jsonl

One JSON object per line: the frontmatter block (`null` for Python's `None`), the
kind, the fixed reference instant, the reason `eligible()` returned (`null` → `""`
in the Go port, which spells Python's None as the empty string) and any stderr line
it printed.

`leaf_port.flag_set` / `leaf_port.defer_state` shell out to
`claude-wrapper flag-provenance --batch` and `claude-wrapper defer-date --batch`,
so the binary must be on PATH (or `CLAUDE_WRAPPER_BIN` set). The values captured
are the Python's own answers — the Go test replays every row against them.
"""
import contextlib
import datetime
import importlib.util
import io
import json
import os

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "flagged-rows.py")

spec = importlib.util.spec_from_file_location("flagged_rows", SCRIPT)
flagged_rows = importlib.util.module_from_spec(spec)
spec.loader.exec_module(flagged_rows)

#: The fixed reference instant every row is judged against (a Saturday afternoon).
NOW = datetime.datetime.fromisoformat("2026-12-19T16:00:00+01:00")

CASES = [
    # --- the block is None: the page could not be read ----------------------
    ("unreadable-page", None, "task"),

    # --- the flag is not SET ------------------------------------------------
    ("not-flagged", "status: in_progress", "task"),
    # The task branch is strict: a quoted `"true"` is a string, not a YAML bool.
    ("task-quoted-flag-not-set", 'flag: "true"\nstatus: in_progress', "task"),
    # The goal/topic branch is tolerant and accepts the quoted spelling.
    ("goal-quoted-flag-set", 'flag: "true"\nstatus: in_progress', "goal"),
    ("goal-flag-yes", "flag: yes\nstatus: in_progress", "goal"),
    ("topic-flag-on", "flag: on\nstatus: in_progress", "topic"),
    ("goal-flag-1", "flag: 1\nstatus: in_progress", "goal"),
    ("task-flag-true", "flag: true\nstatus: in_progress", "task"),
    # A YAML inline comment does not unset the flag.
    ("task-flag-inline-comment", "flag: true  # note\nstatus: in_progress", "task"),
    # An agent-set flag is still SET: provenance is refusals()'s token, not this gate's.
    ("agent-set-flag-still-eligible", "flag: true\nflag_set_by: agent\nstatus: in_progress",
     "task"),

    # --- the status gate ----------------------------------------------------
    ("status-next", "flag: true\nstatus: next", "task"),
    ("status-completed", "flag: true\nstatus: completed", "task"),
    ("status-missing", "flag: true", "task"),
    ("status-empty", "flag: true\nstatus:", "task"),

    # --- the defer_date gate ------------------------------------------------
    ("defer-absent-eligible", "flag: true\nstatus: in_progress", "task"),
    ("defer-past-eligible",
     "flag: true\nstatus: in_progress\ndefer_date: 2026-12-01", "task"),
    ("defer-today-midnight-due",
     "flag: true\nstatus: in_progress\ndefer_date: 2026-12-19", "task"),
    ("defer-future-deferred",
     "flag: true\nstatus: in_progress\ndefer_date: 2026-12-31", "task"),
    ("defer-invalid-withheld",
     "flag: true\nstatus: in_progress\ndefer_date: soon", "task"),
    ("goal-defer-future-deferred",
     'flag: "true"\nstatus: in_progress\ndefer_date: "2026-12-20T09:00:00+01:00"',
     "goal"),
]


def main():
    for name, block, kind in CASES:
        err = io.StringIO()
        with contextlib.redirect_stderr(err):
            reason = flagged_rows.eligible(block, kind, NOW)
        print(json.dumps({
            "name": name,
            "block": block,
            "kind": kind,
            "now": NOW.isoformat(),
            "want": "" if reason is None else reason,
            "stderr": err.getvalue(),
        }, ensure_ascii=False))


if __name__ == "__main__":
    main()
