#!/usr/bin/env python3
"""Capture parity fixtures for `phase-precondition.py` (the seventh helper batch).

    python3 -I testdata/cmdhelpers/capture_batch7.py <repo-root> <out-dir>

Every case writes its own page file (raw content recorded line by line) and pins the
one-line verdict, its exit code and stderr. The Go test materialises the same file and
substitutes `<PAGE>` in the args.

The oracle is the Python, captured BEFORE any deletion; the Go tests are asserted
against this file and never regenerate it.
"""
import json
import os
import subprocess
import sys
import tempfile

OPERATOR = "flag: true\nflag_set_by: operator\n"
AGENT = "flag: true\nflag_set_by: agent\n"


def page(frontmatter):
    return "---\n" + frontmatter + "---\n\n# Subject\n\nbody\n"


def run(script, path, args):
    proc = subprocess.run(
        [sys.executable, "-I", script] + [a.replace("<PAGE>", path) for a in args],
        capture_output=True,
        text=True,
    )
    return {"args": args, "stdout": proc.stdout, "stderr": proc.stderr,
            "exit": proc.returncode}


def capture(script, tmpdir):
    scenarios = [
        ("execution_arms", page("phase: execution\n"), ["--branch", "goal"]),
        ("quoted_phase_arms", page('phase: "execution"\n'), ["--branch", "goal"]),
        ("inline_comment_arms", page("phase: execution  # shipped\n"), ["--branch", "topic"]),
        ("todo_operator_flag_runs_gate", page("phase: todo\n" + OPERATOR), ["--branch", "goal"]),
        ("planning_operator_flag_runs_gate", page("phase: planning\n" + OPERATOR),
         ["--branch", "topic"]),
        ("todo_agent_flag_refuses", page("phase: todo\n" + AGENT), ["--branch", "goal"]),
        ("todo_unflagged_refuses", page("phase: todo\n"), ["--branch", "goal"]),
        ("planning_unflagged_refuses", page("phase: planning\n"), ["--branch", "topic"]),
        ("absent_phase_refuses", page("status: in_progress\n" + OPERATOR), ["--branch", "goal"]),
        ("terminal_phase_refuses", page("phase: done\n"), ["--branch", "topic"]),
        ("no_frontmatter_refuses", "# Subject\n\nbody\n", ["--branch", "goal"]),
        ("topic_gate_differs", page("phase: execution\n"), ["--branch", "topic"]),
    ]
    cases = []
    for name, content, args in scenarios:
        path = os.path.join(tmpdir, name + ".md")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write(content)
        result = run(script, path, ["--page", "<PAGE>"] + args)
        cases.append({"name": name, "page": content.splitlines(), "missing": False, **result})
    # an unreadable page
    missing = os.path.join(tmpdir, "does-not-exist.md")
    cases.append({"name": "unreadable_page_refuses", "page": [], "missing": True,
                  **run(script, missing, ["--page", "<PAGE>", "--branch", "goal"])})
    return cases


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    root, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    with tempfile.TemporaryDirectory() as tmpdir:
        cases = capture(os.path.join(root, "scripts", "phase-precondition.py"), tmpdir)
    with open(os.path.join(outdir, "phase_precondition.json"), "w", encoding="utf-8") as handle:
        json.dump(cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
