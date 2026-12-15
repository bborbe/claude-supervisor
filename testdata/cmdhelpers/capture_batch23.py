#!/usr/bin/env python3
"""Capture the parity fixture for `goal-closure-read` from the PYTHON, before deletion.

Each case writes one page to a temp file and runs the script against it, recording
stdout, stderr and exit code. The page content is the whole input, so every case is
deterministic.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch23.py

Writes testdata/cmdhelpers/goal_closure_read.json. The fixture is the oracle and is never
regenerated from the Go.
"""

import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "goal-closure-read.py"
OUT = REPO / "testdata" / "cmdhelpers" / "goal_closure_read.json"


def page(frontmatter="status: in_progress\ncreated: \"2026-12-01\"", body=""):
    return "---\n" + frontmatter + "\n---\n\n" + body


def run(root, argv, content):
    path = root / "page.md"
    if content is not None:
        path.write_text(content, encoding="utf-8")
    args = [a.replace("<PAGE>", str(path)) for a in argv]
    proc = subprocess.run(
        [sys.executable, str(SCRIPT)] + args,
        capture_output=True,
        text=True,
        check=False,
        cwd=str(REPO),
    )
    return {
        "stdout": proc.stdout.replace(str(root), "<ROOT>"),
        "stderr": proc.stderr.replace(str(root), "<ROOT>"),
        "exit": proc.returncode,
    }


def case(name, argv, content):
    root = pathlib.Path(tempfile.mkdtemp(prefix="goal-closure-"))
    try:
        record = {"name": name, "argv": argv, "page": content}
        record.update(run(root, argv, content))
        return record
    finally:
        shutil.rmtree(root, True)


def main():
    cases = []

    def one(name, content, argv=None):
        argv = ["--kind", "goal", "<PAGE>"] if argv is None else argv
        cases.append(case(name, argv, content))

    done = "# Success Criteria\n\n- [x] **SC1** one\n- [x] **SC2** two\n\n"
    dod = "# Definition of Done\n\n- [x] **DoD1** done\n"
    open_sc = "# Success Criteria\n\n- [x] **SC1** one\n- [ ] **SC2** two\n\n"

    one("a complete goal closes on boxes", page(body=done + dod))
    one("an open SC box is OPEN", page(body=open_sc + dod))
    one("a missing DoD on a pre-cutoff goal is grandfathered",
        page(frontmatter='status: in_progress\ncreated: "2026-01-01"', body=done))
    one("a missing DoD on a post-cutoff goal is UNMEASURABLE",
        page(frontmatter='status: in_progress\ncreated: "2026-12-01"', body=done))
    one("a missing DoD with no created is grandfathered",
        page(frontmatter="status: in_progress", body=done))
    one("an empty DoD section is UNMEASURABLE",
        page(body=done + "# Definition of Done\n\nnothing here\n"))
    one("a completed goal is TERMINAL",
        page(frontmatter="status: completed\ncreated: \"2026-12-01\"", body=done + dod))
    one("an aborted goal is TERMINAL",
        page(frontmatter="status: aborted\ncreated: \"2026-12-01\"", body=done + dod))
    one("a quoted status is TERMINAL",
        page(frontmatter='status: "completed"\ncreated: "2026-12-01"', body=done + dod))
    one("an SC section with no boxes is UNMEASURABLE",
        page(body="# Success Criteria\n\n- a plain bullet\n\n" + dod))
    one("a measurement block all MET closes on measurement",
        page(body=done + dod + "\n## Final measurement\n\n- SC1 bar = 10 min measured = 6.7 min verdict = MET\n- SC2 bar = 5.0 min measured = 5.15 min verdict = MET\n"))
    one("a measurement NOT MET is OPEN on measurement",
        page(body=done + dod + "\n## Final measurement\n\n- SC1 bar = 10 min measured = 12 min verdict = NOT MET\n- SC2 bar = 5.0 min measured = 5.15 min verdict = MET\n"))
    one("an unparseable measurement block is OPEN on measurement",
        page(body=done + dod + "\n## Final measurement\n\n- SC1 bar = 10 min\n"))
    one("an empty measurement block is OPEN on measurement",
        page(body=done + dod + "\n## Final measurement\n\n"))
    one("a measurement missing an SC id is OPEN on measurement",
        page(body=done + dod + "\n## Final measurement\n\n- SC1 bar = 10 min measured = 6.7 min verdict = MET\n"))
    one("a repeated measurement id is OPEN on measurement",
        page(body=done + dod + "\n## Final measurement\n\n- SC1 bar = 10 min measured = 6.7 min verdict = MET\n- SC1 bar = 5 min measured = 4 min verdict = MET\n- SC2 bar = 5 min measured = 4 min verdict = MET\n"))
    one("an open box outranks a MET measurement",
        page(body=open_sc + dod + "\n## Final measurement\n\n- SC1 bar = 10 min measured = 6.7 min verdict = MET\n- SC2 bar = 5 min measured = 4 min verdict = MET\n"))
    one("a fenced checkbox is not a box",
        page(body="# Success Criteria\n\n```\n- [x] example\n```\n\n" + dod))
    one("an unterminated fence is unreadable",
        page(body=done + "\n```\n- [x] never closed\n"))
    one("a CRLF page parses",
        page(body=done + dod).replace("\n", "\r\n"))
    one("uppercase X and star and plus bullets count",
        page(body="# Success Criteria\n\n* [X] one\n+ [x] two\n\n# Definition of Done\n\n- [X] done\n"))
    one("a numbered list item is not a checkbox",
        page(body="# Success Criteria\n\n1. [x] numbered\n- [x] real\n\n" + dod))
    one("a topic closes on SC plus Completion Gate",
        page(frontmatter='status: in_progress\ncreated: "2026-12-01"',
             body=done + "# Completion Gate\n\n- [x] **Gate1** closed\n"),
        argv=["--kind", "topic", "<PAGE>"])
    one("a topic gate with a numbered item is UNMEASURABLE",
        page(frontmatter='status: in_progress\ncreated: "2026-12-01"',
             body=done + "# Completion Gate\n\n- [x] **Gate1** closed\n1. an ordered item\n"),
        argv=["--kind", "topic", "<PAGE>"])
    one("a task with an open Tasks box is OPEN on boxes",
        page(frontmatter='status: in_progress\ncreated: "2026-12-01"',
             body=done + dod + "\n# Tasks\n\n- [ ] a subtask\n- [/] in progress\n- [x] done\n"),
        argv=["--kind", "task", "<PAGE>"])
    one("a task with only SC and DoD closes",
        page(frontmatter='status: in_progress\ncreated: "2026-12-01"', body=done + dod),
        argv=["--kind", "task", "<PAGE>"])
    # Pre-cutoff created so the ONLY thing blocking the exemption is the heading shape —
    # a post-cutoff date would refuse the exemption for the date and prove nothing about
    # has_dod_heading.
    one("an H2 Definition of Done heading is still a DoD heading",
        page(frontmatter='status: in_progress\ncreated: "2026-01-01"',
             body=done + "## Definition of Done\n\n- [x] done\n"))
    one("a bold Definition of Done heading is still a DoD heading",
        page(frontmatter='status: in_progress\ncreated: "2026-01-01"',
             body=done + "**Definition of Done**\n\n- [x] done\n"))
    one("a missing page cannot be read", None)
    one("no arguments is a usage error", None, argv=[])
    one("--kind needs a value", None, argv=["--kind"])
    one("an unknown kind is a usage error", None, argv=["--kind=bogus", "<PAGE>"])
    one("the equals form of --kind works", page(body=done + dod), argv=["--kind=goal", "<PAGE>"])
    one("an absent status prints ABSENT",
        page(frontmatter="created: \"2026-12-01\"", body=done + dod))

    OUT.write_text(json.dumps(cases, indent=2) + "\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
