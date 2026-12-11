#!/usr/bin/env python3
"""Capture parity fixtures for `session-ids.py` (the tenth helper batch).

    python3 -I testdata/cmdhelpers/capture_batch10.py <repo-root> <out-dir>

Every case writes its own task file into a temp directory and runs the Python over
it, recording `args`, `stdout`, `stderr` and `exit`. `<TASK>` in an argument is
substituted with that case's file path, so the fixture carries no absolute path.

The oracle is the Python, captured BEFORE its deletion; the Go test asserts against
this file and never regenerates it.

⚠️ The `phantom` case is the one that must keep working: a file whose
`claude_session_id` equals its own `task_identifier` is exactly the shape the
script exists to refuse, and a port that filters instead of refusing would look
green while handing a caller a set it believes was read correctly.
"""
import json
import os
import subprocess
import sys
import tempfile

#: Distinctive ids, so a case can assert which one reached stdout.
A = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
B = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
C = "cccccccc-cccc-4ccc-8ccc-cccccccccccc"
PHANTOM = "dddddddd-dddd-4ddd-8ddd-dddddddddddd"

#: Each case: a name, the task file's text (None = do not write one), the argv
#: tail, and whether `<TASK>` appears in it.
CASES = [
    {
        "name": "primary only",
        "text": "---\nclaude_session_id: %s\n---\n\n# Body\n" % A,
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "metrics sessions only",
        "text": (
            "---\nmetrics_sessions:\n"
            "  - session_id: %s\n    started_at: 2026-12-10T10:00:00Z\n"
            "  - session_id: %s\n    started_at: 2026-12-10T11:00:00Z\n"
            "---\n" % (B, C)
        ),
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "primary plus metrics, in frontmatter order",
        "text": (
            "---\nclaude_session_id: %s\nmetrics_sessions:\n"
            "  - session_id: %s\n    started_at: 2026-12-10T10:00:00Z\n"
            "---\n" % (A, B)
        ),
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "a duplicate id appears once",
        "text": (
            "---\nclaude_session_id: %s\nmetrics_sessions:\n"
            "  - session_id: %s\n  - session_id: %s\n---\n" % (A, A, B)
        ),
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "quoted id is unquoted",
        "text": "---\nclaude_session_id: '%s'\n---\n" % A,
        "args": ["--task", "<TASK>"],
    },
    {
        # Python opens the file in TEXT mode, so universal newlines turn `\r\n` into
        # `\n` before the regex ever sees it. A Go read of the raw bytes would not, and
        # would report "no frontmatter" for a page whose ids are right there.
        "name": "crlf frontmatter",
        "text": "---\r\nclaude_session_id: %s\r\n---\r\n" % A,
        "args": ["--task", "<TASK>"],
        "raw_newlines": True,
    },
    {
        "name": "no ids at all",
        "text": "---\ntitle: nothing here\n---\n",
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "no frontmatter",
        "text": "just prose, no frontmatter\n",
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "missing file",
        "text": None,
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "shape is refused",
        "text": "---\nclaude_session_id: %s\n---\n" % A,
        "args": ["--shape", A],
    },
    {
        "name": "phantom id is refused",
        "text": (
            "---\nclaude_session_id: %s\ntask_identifier: %s\n---\n" % (PHANTOM, PHANTOM)
        ),
        "args": ["--task", "<TASK>"],
    },
    {
        "name": "owns matches",
        "text": "---\nclaude_session_id: %s\n---\n" % A,
        "args": ["--task", "<TASK>", "--owns", A],
    },
    {
        "name": "owns does not match",
        "text": "---\nclaude_session_id: %s\n---\n" % A,
        "args": ["--task", "<TASK>", "--owns", B],
    },
    {
        "name": "owns on a page with no ids",
        "text": "---\ntitle: x\n---\n",
        "args": ["--task", "<TASK>", "--owns", A],
    },
    {
        "name": "owns needs a task, not a frontmatter file",
        "text": "---\nclaude_session_id: %s\n---\n" % A,
        "args": ["--frontmatter", "<TASK>", "--owns", A],
    },
    {
        "name": "frontmatter mode reads the same set",
        "text": "---\nclaude_session_id: %s\n---\n" % A,
        "args": ["--frontmatter", "<TASK>"],
    },
    {
        "name": "empty path is unreadable",
        "text": None,
        "args": ["--task", ""],
    },
]


def run_case(script, case, tmp):
    path = os.path.join(tmp, "task.md")
    if case["text"] is not None:
        # `newline=""` keeps the literal CRLF this case carries; the default would
        # translate it and the case would silently stop testing anything.
        with open(path, "w", encoding="utf-8", newline="") as fh:
            fh.write(case["text"])
    elif os.path.exists(path):
        os.remove(path)
    args = [a.replace("<TASK>", path) for a in case["args"]]
    proc = subprocess.run(
        [sys.executable, "-I", script] + args,
        capture_output=True,
        text=True,
        cwd=tmp,
    )
    return {
        "name": case["name"],
        "args": case["args"],
        "stdout": proc.stdout.replace(path, "<TASK>"),
        "stderr": proc.stderr.replace(path, "<TASK>"),
        "exit": proc.returncode,
    }


def main():
    if len(sys.argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    repo, out_dir = sys.argv[1], sys.argv[2]
    # Absolute: each case runs with `cwd=tmp`, so a relative script path would
    # resolve against the temp directory and the Python would never be found.
    script = os.path.join(os.path.abspath(repo), "scripts", "session-ids.py")
    # The oracle must still exist. Once it is deleted a re-capture would write 16
    # "can't open file" cases over a good fixture, silently.
    if not os.path.exists(script):
        print("capture refused: oracle missing at %s" % script, file=sys.stderr)
        return 1
    cases = []
    with tempfile.TemporaryDirectory() as tmp:
        for case in CASES:
            cases.append(run_case(script, case, tmp))
    os.makedirs(out_dir, exist_ok=True)
    target = os.path.join(out_dir, "session_ids.json")
    with open(target, "w", encoding="utf-8") as fh:
        json.dump(cases, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print("captured %d cases -> %s" % (len(cases), target))
    return 0


if __name__ == "__main__":
    sys.exit(main())
