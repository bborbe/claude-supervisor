#!/usr/bin/env python3
"""Capture the parity fixture for `goal-condition` from the Python before the Go port.

    TZ=UTC python3 -I testdata/cmdhelpers/capture_goal_condition.py

The oracle is `scripts/goal-condition.py` at the revision that still carries it.
The clock is pinned to 2026-12-19T12:00:00+00:00 so the emitted stamp is a
constant; the Go test injects the same instant through `Emitter.Now`.
"""
import contextlib
import datetime as dt
import importlib.util
import io
import json
import os
import pathlib
import sys
import tempfile
import time

HERE = pathlib.Path(__file__).resolve().parent
SCRIPT = HERE.parent.parent / "scripts" / "goal-condition.py"

os.environ["TZ"] = "UTC"
time.tzset()


class FixedDatetime(dt.datetime):
    @classmethod
    def now(cls, tz=None):
        return cls(2026, 12, 19, 12, 0, 0, tzinfo=dt.timezone.utc)


class FakeDatetimeModule:
    datetime = FixedDatetime


spec = importlib.util.spec_from_file_location("goal_condition", str(SCRIPT))
gc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gc)

SHORT = """---
goal_loop: true
status: in_progress
---
Tags: [[Task]]

# Success Criteria

- [ ] SC1: The first thing works.
- [ ] SC2: The second thing works.

# Tasks

- [ ] do it
"""

LONG = """# Success Criteria

- [ ] SC1: """ + ("The first criterion states a long condition that runs on and on. " * 6) + """
- [ ] SC2: """ + ("The second criterion also states a long condition that runs on. " * 6) + """
"""

UNNUMBERED = """# Success Criteria

- [ ] The spawn path sets the goal.
- [ ] The worker finishes on a disk fact.
"""

SC2_FIRST = """# Success Criteria

- [ ] SC2: A thing.
- [ ] B thing.
"""

ABBREV = """# Success Criteria

- [ ] SC1: Use e.g. the CLI to do the first thing. Then keep going for a long while so that the form has to compact.
"""

QUESTION = """# Success Criteria

- [ ] SC1: Does the first thing work? Then keep going for a long while so that the form has to compact.
"""

NO_CRITERIA = """# Tasks

- [ ] do it
"""

HEADLESS = "---\nmode: headless\n---\n" + SHORT

CASES = [
    {"name": "goal_loop full form inlines every criterion", "task": SHORT, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "compact form drops the tail but keeps the head", "task": LONG, "args": ["--file", "Task.md", "--vault", "test-vault", "--compact-at", "400", "--max-chars", "4000"]},
    {"name": "probe form drops the text and keeps the count", "task": LONG, "args": ["--file", "Task.md", "--vault", "test-vault", "--compact-at", "1", "--max-chars", "900"]},
    {"name": "unnumbered bullets get sequential ids", "task": UNNUMBERED, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "unnumbered bullet numbers above an explicit id", "task": SC2_FIRST, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "compact form does not cut inside an abbreviation", "task": ABBREV, "args": ["--file", "Task.md", "--vault", "test-vault", "--compact-at", "1", "--max-chars", "4000"]},
    {"name": "a question mark ends a sentence too", "task": QUESTION, "args": ["--file", "Task.md", "--vault", "test-vault", "--compact-at", "1", "--max-chars", "4000"]},
    {"name": "even the probe form over the cap fails", "task": LONG, "args": ["--file", "Task.md", "--vault", "test-vault", "--compact-at", "1", "--max-chars", "10"]},
    {"name": "no Success Criteria is refused", "task": NO_CRITERIA, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "a headless row is refused", "task": HEADLESS, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "a docker target is refused", "task": "---\ntarget: docker\n---\n" + SHORT, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "a k8s target is refused", "task": "---\ntarget: k8s\n---\n" + SHORT, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "a namespaced k8s target is refused", "task": "---\ntarget: k8s:nukedev\n---\n" + SHORT, "args": ["--file", "Task.md", "--vault", "test-vault"]},
    {"name": "a shell-hostile task name and vault are quoted", "task": SHORT, "args": ["--file", "Task.md", "--task", "na me$(touch pwned)", "--vault", "v'ault"]},
]


def run_case(case):
    workdir = pathlib.Path(tempfile.mkdtemp())
    task_path = workdir / "Task.md"
    task_path.write_text(case["task"], encoding="utf-8")
    args = list(case["args"])
    saved_argv = list(sys.argv)
    saved_datetime = gc.datetime
    saved_cwd = os.getcwd()
    os.chdir(workdir)
    sys.argv = ["goal-condition.py"] + args
    gc.datetime = FakeDatetimeModule
    stdout, stderr = io.StringIO(), io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            try:
                code = gc.main()
            except SystemExit as exc:
                code = exc.code if isinstance(exc.code, int) else 2
    finally:
        os.chdir(saved_cwd)
        sys.argv = saved_argv
        gc.datetime = saved_datetime
    return {
        "name": case["name"],
        "task": case["task"],
        "args": case["args"],
        "stdout": stdout.getvalue(),
        "stderr": stderr.getvalue(),
        "exit": code,
    }


def main():
    records = [run_case(case) for case in CASES]
    out = HERE / "goal_condition.json"
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for index, record in enumerate(records):
            handle.write(json.dumps(record) + (",\n" if index < len(records) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(records)} cases -> {out}")


if __name__ == "__main__":
    main()
