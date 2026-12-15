#!/usr/bin/env python3
"""Capture the parity fixture for `drive-share` from the PYTHON, before deletion.

Each case builds a temp tree — digest, optional entries JSON, optional sent list, a
transcript file under a private `SUPERVISOR_PROJECTS_DIR` and an optional task file — and
runs `drive-share.py share --round ... --digest ...`, recording stdout, stderr and exit.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch24.py

Writes testdata/cmdhelpers/drive_share.json. The fixture is the oracle and is never
regenerated from the Go.
"""

import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import time

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "drive-share.py"
OUT = REPO / "testdata" / "cmdhelpers" / "drive_share.json"

ROUND = "2026-12-15T10:00:00Z"
ROUND_EPOCH = 1797328800  # 2026-12-15T10:00:00Z


def digest(rows):
    body = "".join("  " + row + "\n" for row in rows)
    return (
        "DIGEST x · %d sessions\n"
        "CLASSIFICATION  %d classified\n"
        "%s"
        "BLOCKED (feed, raised — not verified open)\n" % (len(rows), len(rows), body)
    )


def run(root, argv):
    env = dict(os.environ)
    env["SUPERVISOR_PROJECTS_DIR"] = str(root / "projects")
    env["HOME"] = str(root)
    proc = subprocess.run(
        [sys.executable, str(SCRIPT)] + argv,
        capture_output=True,
        text=True,
        check=False,
        cwd=str(REPO),
        env=env,
    )
    return {
        "stdout": proc.stdout.replace(str(root), "<ROOT>"),
        "stderr": proc.stderr.replace(str(root), "<ROOT>"),
        "exit": proc.returncode,
    }


def case(name, digest_text, entries=None, sent=None, round_tag=ROUND, argv_override=None,
         transcript_after=False, task_after=False):
    root = pathlib.Path(tempfile.mkdtemp(prefix="drive-share-"))
    try:
        (root / "projects").mkdir()
        d = root / "round.digest"
        if digest_text is not None:
            d.write_text(digest_text, encoding="utf-8")
        args = ["share", "--round", round_tag, "--digest", str(d)]
        if entries is not None:
            e = root / "entries.json"
            if isinstance(entries, str):
                e.write_text(entries, encoding="utf-8")
            else:
                payload = json.loads(json.dumps(entries))
                for entry in payload.get("entries", []):
                    tf = entry.get("task_file")
                    if tf:
                        entry["task_file"] = str(root / tf)
                e.write_text(json.dumps(payload), encoding="utf-8")
            args += ["--entries", str(e)]
        if sent is not None:
            s = root / "sent.txt"
            s.write_text("\n".join(sent) + "\n", encoding="utf-8")
            args += ["--sent", str(s)]

        # Transcript files: `<projects>/<proj>/<sid>*.jsonl`
        if transcript_after is True:
            proj = root / "projects" / "proj"
            proj.mkdir()
            t = proj / "aaaaaaaa-1111.jsonl"
            t.write_text("{}\n", encoding="utf-8")
            os.utime(t, (ROUND_EPOCH + 60, ROUND_EPOCH + 60))

        # Task files named in entries' task_file
        if entries and isinstance(entries, dict):
            for entry in entries.get("entries", []):
                tf = entry.get("task_file")
                if tf:
                    path = root / tf
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_text("task\n", encoding="utf-8")
                    if task_after:
                        os.utime(path, (ROUND_EPOCH + 60, ROUND_EPOCH + 60))
                    else:
                        os.utime(path, (ROUND_EPOCH - 60, ROUND_EPOCH - 60))

        if argv_override is not None:
            args = [a.replace("<DIGEST>", str(d)).replace("<ROOT>", str(root))
                    for a in argv_override]
        files = {}
        mtimes = {}
        for path in sorted(root.rglob("*")):
            if path.is_file():
                rel = str(path.relative_to(root))
                try:
                    files[rel] = path.read_text(encoding="utf-8").replace(str(root), "<ROOT>")
                except (UnicodeDecodeError, OSError):
                    continue
                if rel.startswith("projects/") or rel.startswith("tasks/"):
                    mtimes[rel] = int(path.stat().st_mtime)
        record = {"name": name, "argv": [a.replace(str(root), "<ROOT>") for a in args],
                  "files": files, "mtimes": mtimes}
        record.update(run(root, args))
        return record
    finally:
        shutil.rmtree(root, True)


def main():
    cases = []

    def one(name, **kwargs):
        cases.append(case(name, **kwargs))

    entry_drafted = {"session_id": "aaaaaaaa-1111-2222-3333-444444444444", "name": "alpha",
                     "verdict": "parked", "nudge": "drafted", "task_file": "tasks/alpha.md"}
    entry_none = {"session_id": "bbbbbbbb-1111-2222-3333-444444444444", "name": "beta",
                  "verdict": "parked", "nudge": "none", "task_file": ""}
    row_a = "Agents Spawn [aaaaaaaa] · idle · parked · tasks/alpha.md"
    row_b = "Beta Name [bbbbbbbb] · idle · parked · tasks/beta.md"

    one("a drafted action with a moved transcript verifies",
        digest_text=digest([row_a]), entries={"entries": [entry_drafted]},
        sent=["aaaaaaaa-1111"], transcript_after=True)
    one("without a sent list the header says send state unknown",
        digest_text=digest([row_a]), entries={"entries": [entry_drafted]},
        transcript_after=True)
    one("a drafted action not in the sent list reads drafted, not sent",
        digest_text=digest([row_a]), entries={"entries": [entry_drafted]},
        sent=["cccccccc"], transcript_after=True)
    one("an action with no movement reads not verified",
        digest_text=digest([row_a]), entries={"entries": [entry_drafted]},
        sent=["aaaaaaaa"], transcript_after=False)
    one("a task file change verifies an action",
        digest_text=digest([row_a]), entries={"entries": [entry_drafted]},
        sent=["aaaaaaaa"], task_after=True)
    one("no action reads no action taken",
        digest_text=digest([row_b]), entries={"entries": [entry_none]},
        sent=["cccccccc"])
    one("an unverifiable ledger entry is detected",
        digest_text=digest(["Other [dddddddd] · idle · progressing · x.md"]),
        entries={"entries": [{"session_id": "dddddddd-1111", "name": "delta",
                              "verdict": "unverifiable", "nudge": "none",
                              "task_file": ""}]},
        sent=[])
    one("a retained row with a reprobe_verdict is excluded",
        digest_text=digest(["Other [dddddddd] · idle · progressing · x.md"]),
        entries={"entries": [{"session_id": "dddddddd-1111", "name": "delta",
                              "verdict": "unverifiable", "reprobe_verdict": "needs-step-4",
                              "nudge": "none", "task_file": ""}]},
        sent=[])
    one("an error class row is detected",
        digest_text=digest(["Boom [eeeeeeee] · error-marked · tasks/e.md"]),
        entries=None, sent=[])
    one("a compact render row without separators is parsed",
        digest_text=digest(["Agents Spawn and Finish Withou [ffffffff] waiting 6h parked — x.md"]),
        entries=None, sent=[])
    one("a digest row and an entry deduplicate on the session",
        digest_text=digest([row_a]),
        entries={"entries": [entry_drafted, {"session_id": "aaaaaaaa-9999", "name": "alpha2",
                                             "verdict": "unverifiable", "nudge": "none",
                                             "task_file": ""}]},
        sent=["aaaaaaaa"], transcript_after=True)
    one("an empty classification is 0/0 n/a",
        digest_text="DIGEST x · 0 sessions\nCLASSIFICATION  UNKNOWN (pass not run)\n", entries=None, sent=[])
    one("an unparsed class token is counted and warned",
        digest_text=digest(["Mystery [11111111] · idle · brandnewclass · x.md"]),
        entries=None, sent=[])
    one("a missing CLASSIFICATION section is refused",
        digest_text="header\n\nNOTES\n  nothing\n", entries=None, sent=[])
    one("an unreadable digest is refused", digest_text=None, entries=None, sent=[])
    one("an entries payload without an entries list is refused",
        digest_text=digest([row_a]), entries={"rows": []}, sent=[])
    one("an entries payload that is not json is refused",
        digest_text=digest([row_a]), entries="{not json", sent=[])
    one("an invalid round tag is refused",
        digest_text=digest([row_a]), entries=None, sent=[], round_tag="not-a-round")
    one("a round tag with dashes parses",
        digest_text=digest([row_a]), entries=None, sent=[], round_tag="2026-12-15T10-00-00Z")
    one("a missing --digest is a usage error",
        digest_text=None, entries=None, sent=None, argv_override=["share", "--round", ROUND])
    one("a missing subcommand prints help and refuses",
        digest_text=None, entries=None, sent=None, argv_override=[])
    one("a sent list with comments and blanks ignores them",
        digest_text=digest([row_a]), entries={"entries": [entry_drafted]},
        sent=["# a comment", "", "aaaaaaaa-1111"], transcript_after=True)

    OUT.write_text(json.dumps(cases, indent=2) + "\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
