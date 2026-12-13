#!/usr/bin/env python3
"""Capture `manager-quiet.py`'s verdicts into `fixtures.json`.

Run before the Python is ported. The Go parity test rebuilds the same synthetic
vaults, replays each case, and asserts identical stdout, stderr and exit code.

The vaults are built here rather than committed as markdown: each is six lines of
frontmatter plus a goal page, and a dozen committed `.md` files would be harder to
review than the definition that produces them. Nothing is written outside a temp
directory — every case passes `--read-only` and a throwaway `--state-dir`, so the
capture cannot touch a real vault's quiet counters.

Usage:
    python3 testdata/managerquiet/capture.py
"""

import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "manager-quiet.py")

GOAL = "Fixture Goal"
TODAY = "2026-12-15"

#: One task per row kind. `defer_date` is in the future so the row is quiet; the
#: blocker task is named but absent, which is what makes `blocked_by` resolve.
TASKS = {
    "Fixture Runnable": """---
page_type: task
status: in_progress
phase: execution
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A runnable row.
""",
    "Fixture Deferred": """---
page_type: task
status: in_progress
phase: execution
defer_date: "2026-12-20"
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A row parked on a future date.
""",
    "Fixture Terminal": """---
page_type: task
status: completed
phase: done
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A closed row.
""",
    "Fixture Blocked": """---
page_type: task
status: in_progress
phase: execution
blocked_by:
    - '[[Fixture Absent Blocker]]'
goals:
    - '[[Fixture Goal]]'
---
Tags: [[Task]]

A row waiting on something that does not exist.
""",
}

GOAL_PAGE = """---
page_type: goal
status: in_progress
---
Tags: [[Goal]]

## Tasks
- [ ] [[Fixture Runnable]]
- [ ] [[Fixture Deferred]]
- [ ] [[Fixture Terminal]]
- [ ] [[Fixture Blocked]]
"""

#: (name, task names to materialise, extra argv, warm ticks)
#:
#: ⚠️ `warm` is not padding. `verdict_for()` returns `armed` until
#: `QUIET_TICKS_TO_STAND_DOWN` (`manager-quiet.py:130`, value 2) consecutive quiet
#: ticks have been RECORDED, so a single `--read-only` run can only ever show
#: `armed`. Each quiet verdict is therefore driven by warm ticks that are allowed to
#: write the counter into the throwaway state dir, and only the final tick is captured.
CASES = [
    ("armed", ["Fixture Runnable"], [], 0),
    ("sleep-until", ["Fixture Deferred"], [], 2),
    ("self-close-terminal", ["Fixture Terminal"], [], 2),
    ("blocked-stands-down", ["Fixture Blocked"], [], 2),
    ("refusal-bad-today", ["Fixture Runnable"], ["--today", "not-a-date"], 0),
]


def build(root, task_names):
    """Materialise a vault holding exactly `task_names`, plus the goal page."""
    os.makedirs(os.path.join(root, "24 Goals"))
    os.makedirs(os.path.join(root, "25 Tasks"))
    with open(os.path.join(root, "24 Goals", GOAL + ".md"), "w", encoding="utf-8") as fh:
        fh.write(GOAL_PAGE)
    for name in task_names:
        with open(os.path.join(root, "25 Tasks", name + ".md"), "w", encoding="utf-8") as fh:
            fh.write(TASKS[name])


def capture(name, task_names, extra, warm):
    with tempfile.TemporaryDirectory() as root:
        vault = os.path.join(root, "vault")
        state = os.path.join(root, "state")
        os.makedirs(vault)
        os.makedirs(state)
        build(vault, task_names)
        base = ["--subject", GOAL, "--vault", vault, "--state-dir", state]
        tail = extra or ["--today", TODAY]
        for _ in range(warm):
            # Warm ticks RECORD the quiet counter; their output is not captured.
            subprocess.run(
                [sys.executable, SCRIPT, *base, *tail],
                capture_output=True,
                text=True,
                env=dict(os.environ, PYTHONHASHSEED="0"),
            )
        proc = subprocess.run(
            [sys.executable, SCRIPT, *base, "--read-only", *tail],
            capture_output=True,
            text=True,
            env=dict(os.environ, PYTHONHASHSEED="0"),
        )
    # The temp path varies per run; normalise it out so the fixture is stable.
    return {
        "name": name,
        "tasks": task_names,
        "extra": extra,
        "warm": warm,
        "stdout": proc.stdout,
        "stderr": proc.stderr.replace(root, "<tmp>"),
        "exit": proc.returncode,
    }


def main():
    fixtures = [capture(*case) for case in CASES]
    out = os.path.join(HERE, "fixtures.json")
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for case in fixtures:
        print(
            "%-24s exit=%d stdout=%r"
            % (case["name"], case["exit"], case["stdout"].splitlines()[:1])
        )
    return 0


if __name__ == "__main__":
    sys.exit(main())
