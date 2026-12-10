#!/usr/bin/env python3
"""Capture parity fixtures for `manager-coverage-gate.py` (the fourth helper batch).

    python3 -I testdata/cmdhelpers/capture_batch4.py <repo-root> <out-dir>

Every case writes its own `--tracked` file and records the run's stdout lines, exit
code and a stderr substring. The `tracked` field is the file's raw content, line by
line, so the Go test materialises exactly the same file and substitutes `<TRACKED>`
in the args.

The oracle is the Python, captured BEFORE any deletion; the Go tests are asserted
against this file and never regenerate it.
"""
import json
import os
import subprocess
import sys
import tempfile

TASKS = [
    "/vault/25 Tasks/Alpha Row.md",
    "/vault/25 Tasks/Beta Row.md",
    "/vault/25 Tasks/Gamma Row.md",
]
SUBJECT = "/vault/24 Goals/Subject Page.md"
LONG_NAME = "The Manager Loop's Coverage Step Dispatches One Subagent per Tracked File Every Tick"
COMMA_NAME = (
    "Digest Watcher Judges File Arrival, So a Late-Landing Digest Trips a "
    "False Report on a Timely Round"
)
HEADER = ["# the round's closure-box owners", ""]


def write_tracked(path, lines):
    with open(path, "w", encoding="utf-8") as handle:
        handle.write("\n".join(lines) + "\n")


def run(script, path, args):
    proc = subprocess.run(
        [sys.executable, "-I", script] + [a.replace("<TRACKED>", path) for a in args],
        capture_output=True,
        text=True,
    )
    return {
        "stdout": [ln for ln in proc.stdout.splitlines() if ln.strip()],
        "exit": proc.returncode,
        "stderr_contains": stderr_marker(proc.stderr),
    }


def stderr_marker(stderr):
    """A stable substring of stderr — the full text names interpreter-specific causes."""
    for marker in ("0 coverage dispatches", "cannot read", "lists no owners",
                   "unrecognised delta"):
        if marker in stderr:
            return marker
    return ""


def capture(script, tmpdir):
    def tracked_file(name, owners):
        path = os.path.join(tmpdir, name)
        write_tracked(path, HEADER + owners)
        return path

    base = TASKS + [SUBJECT]
    standard = tracked_file("tracked.txt", base)
    long_set = tracked_file("long.txt", [f"/vault/25 Tasks/{LONG_NAME}.md", SUBJECT])
    comma_set = tracked_file("comma.txt", [f"/vault/25 Tasks/{COMMA_NAME}.md"] + base)
    empty = os.path.join(tmpdir, "empty.txt")
    write_tracked(empty, HEADER)
    missing = os.path.join(tmpdir, "nope.txt")

    scenarios = [
        ("no_change_token", standard, ["--delta", "no change"]),
        ("no_change_rendered", standard, ["--delta",
            "Delta: no change — all 14 rows' status/phase/met/progress_hash match the "
            "frozen snapshot (recorded_at 2026-10-16T10:47:25+02:00)"]),
        ("change_rendered_with_names", standard, ["--delta", "Delta: change — 3 rows moved",
                                                  "--changed", "Alpha Row"]),
        ("prose_change_fails_open", standard, ["--delta", "Delta: 3 rows moved",
                                               "--changed", "Alpha Row"]),
        ("change_prose_mentioning_no_change", standard,
         ["--delta", "Delta: 3 rows moved — no change to the remaining 11",
          "--changed", "Alpha Row"]),
        ("uncomputable", standard, ["--delta", "uncomputable"]),
        ("changed_two", standard, ["--delta", "change", "--changed", "Alpha Row, Gamma Row"]),
        ("basename_match", standard, ["--delta", "change", "--changed", "Beta Row"]),
        ("long_multi_word", long_set, ["--delta", "change", "--changed", LONG_NAME]),
        ("comma_bearing", comma_set, ["--delta", "change", "--changed", COMMA_NAME]),
        ("space_separated_fails_open", standard,
         ["--delta", "change", "--changed", "Alpha Row Beta Row"]),
        ("full_path_match", standard, ["--delta", "change", "--changed", TASKS[0]]),
        ("subject_on_change", standard, ["--delta", "change", "--changed", "Alpha Row",
                                         "--subject", SUBJECT]),
        ("subject_not_on_no_change", standard, ["--delta", "no-change", "--subject", SUBJECT]),
        ("absent_delta", standard, []),
        ("change_no_names", standard, ["--delta", "change"]),
        ("unresolvable_name", standard, ["--delta", "change",
                                         "--changed", "Alpha Row, No Such Row"]),
        ("missing_tracked", missing, ["--delta", "change"]),
        ("empty_tracked", empty, ["--delta", "change"]),
    ]

    cases = []
    for name, path, args in scenarios:
        full_args = ["--tracked", "<TRACKED>"] + args
        result = run(script, path, full_args)
        content = [] if name == "missing_tracked" else read_lines(path)
        cases.append({"name": name, "tracked": content,
                      "missing": name == "missing_tracked",
                      "args": full_args, **result})
    return cases


def read_lines(path):
    with open(path, encoding="utf-8") as handle:
        return handle.read().splitlines()


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    root, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    with tempfile.TemporaryDirectory() as tmpdir:
        cases = capture(os.path.join(root, "scripts", "manager-coverage-gate.py"), tmpdir)
    with open(os.path.join(outdir, "manager_coverage_gate.json"), "w", encoding="utf-8") as handle:
        # Compact on purpose: the fixture is data, and the repo's PR cut counts lines.
        json.dump(cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
