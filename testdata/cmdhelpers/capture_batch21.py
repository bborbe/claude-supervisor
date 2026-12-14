#!/usr/bin/env python3
"""Capture the parity fixture for `drive-ledger` from the PYTHON, before deletion.

`drive-ledger` reads its ledger path from `SUPERVISOR_DRIVE_LEDGER`, so every case runs
against a fresh temp root: the ledger file, its `.bak` and the sidecar `.lock` all live
there and are recorded after the run.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch21.py

Writes testdata/cmdhelpers/drive_ledger.json. The fixture is the oracle and is never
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
SCRIPT = REPO / "scripts" / "drive-ledger.py"
OUT = REPO / "testdata" / "cmdhelpers" / "drive_ledger.json"

CANONICAL = {
    "round": "2026-12-14T10:00Z",
    "entries": [
        {
            "session_id": "aaaaaaaa",
            "name": "alpha",
            "verdict": "revive",
            "open_boxes": 3,
            "probe": "p1",
            "nudge": "drafted",
            "suppression": "none",
            "task_file": "25 Tasks/Alpha.md",
            "reprobe_verdict": "",
            "reprobe_probe": "",
            "unverifiable_streak": 0,
            "unverifiable_round": "",
            "unverifiable_action": "",
            "unverifiable_observation": "",
            "transcript_mtime": 1765000000,
        }
    ],
}

LEGACY = {
    "round": "2026-10-12T14:13Z",
    "bbbbbbbb": {"sid": "bbbbbbbb", "name": "beta", "verdict": "blocked", "open_boxes": 2},
    "cccccccc": {"sid": "cccccccc", "name": "gamma", "verdict": "unverifiable"},
}

MIXED = {
    "round": "2026-10-12T14:13Z",
    "bbbbbbbb": {"sid": "bbbbbbbb", "name": "legacy-beta", "verdict": "blocked"},
    "entries": [
        {"session_id": "bbbbbbbb", "name": "canonical-beta", "verdict": "revive"},
        {"session_id": "dddddddd", "name": "delta", "verdict": "finished"},
    ],
}


def run(root, argv, stdin, ledger_content, ledger_kind):
    ledger = root / "ledger.json"
    if ledger_kind == "text":
        ledger.write_text(ledger_content, encoding="utf-8")
    elif ledger_kind == "dir":
        ledger.mkdir(parents=True, exist_ok=True)
    env = dict(os.environ)
    env["SUPERVISOR_DRIVE_LEDGER"] = str(ledger)
    proc = subprocess.run(
        [sys.executable, str(SCRIPT)] + argv,
        input=stdin,
        capture_output=True,
        text=True,
        check=False,
        cwd=str(REPO),
        env=env,
    )
    files = {}
    for name in ("ledger.json", "ledger.json.bak"):
        path = root / name
        if path.is_file():
            files[name] = path.read_text(encoding="utf-8")
    return {
        "stdout": proc.stdout.replace(str(root), "<ROOT>"),
        "stderr": proc.stderr.replace(str(root), "<ROOT>"),
        "exit": proc.returncode,
        "files": files,
    }


def case(name, argv, stdin="", ledger=None, ledger_kind="absent"):
    root = pathlib.Path(tempfile.mkdtemp(prefix="drive-ledger-"))
    try:
        record = {"name": name, "argv": argv, "stdin": stdin}
        if ledger is not None:
            if not isinstance(ledger, str):
                ledger = json.dumps(ledger, indent=2, sort_keys=True) + "\n"
            if ledger_kind == "absent":
                ledger_kind = "text"
        record["ledger_before"] = ledger
        record["ledger_kind"] = ledger_kind
        record.update(run(root, argv, stdin, ledger or "", ledger_kind))
        return record
    finally:
        shutil.rmtree(root, True)


def main():
    cases = []

    def one(name, argv, **kwargs):
        cases.append(case(name, argv, **kwargs))

    # read
    one("read an absent ledger", ["read"])
    one("read a canonical ledger", ["read"], ledger=CANONICAL)
    one("read a legacy flat ledger", ["read"], ledger=LEGACY)
    one("read a mixed ledger, canonical wins", ["read"], ledger=MIXED)
    one("read a corrupt ledger is refused", ["read"], ledger="{not json", ledger_kind="text")
    one("read a top-level array is refused", ["read"], ledger="[1, 2]", ledger_kind="text")
    one("read an empty file is refused", ["read"], ledger="", ledger_kind="text")
    one("read a directory is refused", ["read"], ledger_kind="dir")
    one("read a ledger with a bool streak", ["read"], ledger=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "revive", "unverifiable_streak": True}]
    }))

    # merge
    payload = json.dumps({"round": "2026-12-14T10:00Z", "entries": [
        {"session_id": "aaaaaaaa", "name": "alpha", "verdict": "revive", "open_boxes": 3}
    ]})
    one("merge into an absent ledger", ["merge"], stdin=payload)
    one("merge into an existing ledger keeps prior rows", ["merge"], stdin=payload, ledger=CANONICAL)
    one("merge replaces the named row", ["merge"], stdin=json.dumps({
        "round": "r2", "entries": [{"session_id": "aaaaaaaa", "verdict": "finished"}]
    }), ledger=CANONICAL)
    one("merge a qualified verdict", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "asleep-until:2026-12-15T08:00Z"}]
    }))
    one("merge refuses an unknown verdict", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "nope"}]
    }))
    one("merge refuses a qualified non-qualified verdict", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "revive:junk"}]
    }))
    one("merge refuses a bad nudge", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "revive", "nudge": "sent"}]
    }))
    one("merge refuses a negative streak", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "revive", "unverifiable_streak": -1}]
    }))
    one("merge refuses a bad action", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "revive", "unverifiable_action": "x"}]
    }))
    one("merge refuses a bad observation", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"session_id": "aaaaaaaa", "verdict": "revive", "unverifiable_observation": "x"}]
    }))
    one("merge refuses a duplicate session", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [
            {"session_id": "aaaaaaaa", "verdict": "revive"},
            {"session_id": "aaaaaaaa", "verdict": "blocked"},
        ]
    }))
    one("merge refuses a missing session_id", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"verdict": "revive"}]
    }))
    one("merge refuses a non-object entry", ["merge"], stdin=json.dumps({
        "round": "r", "entries": ["nope"]
    }))
    one("merge refuses a missing entries list", ["merge"], stdin=json.dumps({"round": "r"}))
    one("merge refuses a non-object payload", ["merge"], stdin=json.dumps([1]))
    one("merge refuses a non-JSON payload", ["merge"], stdin="not json")
    one("merge refuses an empty stdin", ["merge"], stdin="")
    one("merge refuses a corrupt ledger and leaves it", ["merge"], stdin=payload,
        ledger="{not json", ledger_kind="text")
    one("merge accepts a legacy row via sid", ["merge"], stdin=json.dumps({
        "round": "r", "entries": [{"sid": "eeeeeeee", "verdict": "blocked"}]
    }))
    one("merge writes a bak on an existing ledger", ["merge"], stdin=payload, ledger=LEGACY)

    # argparse surface
    one("no subcommand is a usage error", [])
    one("an unknown subcommand is a usage error", ["nope"])
    one("an unknown flag is a usage error", ["read", "--wat"])

    OUT.write_text(json.dumps(cases, indent=2) + "\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
