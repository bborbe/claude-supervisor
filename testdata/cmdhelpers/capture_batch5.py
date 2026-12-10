#!/usr/bin/env python3
"""Capture parity fixtures for `parked-lever.py` (the fifth helper batch).

    python3 -I testdata/cmdhelpers/capture_batch5.py <repo-root> <out-dir>

Every case pins one CLI run's stdout, stderr and exit code. The jump-link subprocess
is exercised only through the two deterministic pane states (`-` headless, `?`
unresolved); a real pane id would make the fixture depend on the machine's wezterm
tabs, so the Go tests cover that path with a fake resolver instead.

The oracle is the Python, captured BEFORE any deletion; the Go tests are asserted
against this file and never regenerate it.
"""
import json
import os
import subprocess
import sys

BASE = ["--waits", "an approve: card", "--lever", "nudge the worker", "--owner", "manager"]


def run(script, args):
    proc = subprocess.run(
        [sys.executable, "-I", script] + args,
        capture_output=True,
        text=True,
    )
    return {"args": args, "stdout": proc.stdout, "stderr": proc.stderr, "exit": proc.returncode}


def capture(script):
    scenarios = [
        ("headless_row", ["--pane", "-"] + BASE),
        ("unresolved_tab_row", ["--pane", "?"] + BASE),
        ("operator_owner", ["--pane", "-", "--waits", "an approve: card",
                            "--lever", "approve it", "--owner", "Operator"]),
        ("machine_owner", ["--pane", "-", "--waits", "a CI run",
                           "--lever", "re-arm the watcher",
                           "--owner", "machine: attention-watcher"]),
        ("machine_owner_normalised", ["--pane", "-", "--waits", "a cron",
                                      "--lever", "re-arm it",
                                      "--owner", " Machine:  CronJob "]),
        ("waits_collapsed", ["--pane", "-", "--waits", "  a   gate  ",
                             "--lever", "approve it", "--owner", "manager"]),
        ("reject_fleet_lever", ["--pane", "-", "--waits", "x",
                                "--lever", "the fleet", "--owner", "manager"]),
        ("reject_ci_lever", ["--pane", "-", "--waits", "x",
                             "--lever", "CI", "--owner", "manager"]),
        ("reject_wait_lever", ["--pane", "-", "--waits", "x",
                               "--lever", "wait", "--owner", "manager"]),
        ("empty_lever", ["--pane", "-", "--waits", "x", "--lever", "   ",
                         "--owner", "manager"]),
        ("empty_waits", ["--pane", "-", "--waits", "  ", "--lever", "nudge it",
                         "--owner", "manager"]),
        ("empty_owner", ["--pane", "-", "--waits", "x", "--lever", "nudge it",
                         "--owner", ""]),
        ("machine_no_watcher", ["--pane", "-", "--waits", "x", "--lever", "nudge it",
                                "--owner", "machine:   "]),
        ("machine_non_watcher", ["--pane", "-", "--waits", "x", "--lever", "nudge it",
                                 "--owner", "machine: the fleet"]),
        ("unknown_owner", ["--pane", "-", "--waits", "x", "--lever", "nudge it",
                           "--owner", "ops"]),
        ("empty_pane", ["--pane", "", "--waits", "x", "--lever", "nudge it",
                        "--owner", "manager"]),
    ]
    return [dict(name=name, **run(script, args)) for name, args in scenarios]


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    root, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    cases = capture(os.path.join(root, "scripts", "parked-lever.py"))
    with open(os.path.join(outdir, "parked_lever.json"), "w", encoding="utf-8") as handle:
        # Compact on purpose: the fixture is data, and the repo's PR cut counts lines.
        json.dump(cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
