#!/usr/bin/env python3
"""Capture the drive-ledger parity fixture from the Python before it is deleted.

Run from the repo root, with `scripts/drive-ledger.py` still present:

    python3 pkg/driveledger/testdata/capture_fixture.py > pkg/driveledger/testdata/parity.jsonl

One JSON object per line. Each case writes its `files` into a fresh temp dir,
points SUPERVISOR_DRIVE_LEDGER at `<tmp>/ledger.json`, runs the script, and records
the exit code, stdout bytes, stderr bytes and (for `merge`) the ledger's bytes
afterwards. The Go test replays every case and requires byte-identical output.
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "drive-ledger.py")


def case(name, argv, files=None, stdin=""):
    return {"name": name, "argv": argv, "files": files or {}, "stdin": stdin}


CANONICAL = json.dumps({
    "round": "2026-12-11T07:00:00Z",
    "entries": [
        {"session_id": "aaaaaaaa", "name": "Alpha", "verdict": "revive",
         "open_boxes": 3, "probe": "p1", "nudge": "drafted", "suppression": "none",
         "task_file": "25 Tasks/A.md", "reprobe_verdict": "", "reprobe_probe": "",
         "unverifiable_streak": 0, "unverifiable_round": "",
         "unverifiable_action": "", "unverifiable_observation": "",
         "transcript_mtime": 1765000000},
        {"session_id": "bbbbbbbb", "name": "Beta", "verdict": "blocked",
         "open_boxes": None, "probe": "", "nudge": "none", "suppression": "none",
         "task_file": "", "reprobe_verdict": "", "reprobe_probe": "",
         "unverifiable_streak": 2, "unverifiable_round": "2026-12-10T07:00:00Z",
         "unverifiable_action": "nudge", "unverifiable_observation": "",
         "transcript_mtime": ""},
    ],
}, indent=2, sort_keys=True) + "\n"

LEGACY = json.dumps({
    "cccccccc": {"sid": "cccccccc", "name": "Gamma", "verdict": "finished",
                 "open_boxes": 0, "probe": "", "nudge": "none", "suppression": "none"},
    "dddddddd": {"sid": "dddddddd", "verdict": "closed", "open_boxes": 1},
}, indent=2, sort_keys=True) + "\n"

BOTH = json.dumps({
    "round": "2026-12-11T07:00:00Z",
    "aaaaaaaa": {"sid": "aaaaaaaa", "name": "LegacyAlpha", "verdict": "blocked"},
    "entries": [
        {"session_id": "aaaaaaaa", "name": "CanonicalAlpha", "verdict": "revive",
         "open_boxes": 1, "nudge": "none", "suppression": "none"},
    ],
}, indent=2, sort_keys=True) + "\n"

UNICODE = json.dumps({
    "round": "2026-12-11T07:00:00Z",
    "entries": [
        {"session_id": "eeeeeeee", "name": "Row → re-drive · Ünïcode ⏰",
         "verdict": "asleep-until:2026-12-12T00:00:00Z", "open_boxes": 0,
         "probe": "a < b & c > d", "nudge": "none", "suppression": "none",
         "task_file": "25 Tasks/Em—dash.md"},
    ],
}, indent=2, sort_keys=True) + "\n"

STREAKS = json.dumps({
    "entries": [
        {"session_id": "f0000001", "verdict": "revive", "unverifiable_streak": True},
        {"session_id": "f0000002", "verdict": "revive", "unverifiable_streak": -4},
        {"session_id": "f0000003", "verdict": "revive", "unverifiable_streak": "7"},
        {"session_id": "f0000004", "verdict": "revive", "unverifiable_streak": 5},
        {"session_id": "f0000005", "verdict": "revive"},
    ],
}, indent=2, sort_keys=True) + "\n"

CASES = [
    # --- read ---------------------------------------------------------------
    case("read-absent", ["read"]),
    case("read-canonical", ["read"], {"ledger.json": CANONICAL}),
    case("read-legacy", ["read"], {"ledger.json": LEGACY}),
    case("read-both-shapes", ["read"], {"ledger.json": BOTH}),
    case("read-corrupt", ["read"], {"ledger.json": "{not json"}),
    case("read-top-level-array", ["read"], {"ledger.json": "[1,2,3]\n"}),
    case("read-empty-file", ["read"], {"ledger.json": ""}),
    case("read-unicode", ["read"], {"ledger.json": UNICODE}),
    case("read-streaks", ["read"], {"ledger.json": STREAKS}),
    case("read-no-round", ["read"], {"ledger.json": '{"entries": []}\n'}),
    case("read-extra-fields", ["read"],
         {"ledger.json": '{"entries": [{"session_id": "a1", "verdict": "revive",'
                        ' "unknown_field": 9}]}\n'}),

    # --- merge: refusals ----------------------------------------------------
    case("merge-payload-not-json", ["merge"], stdin="nope"),
    case("merge-payload-array", ["merge"], stdin="[]"),
    case("merge-no-entries", ["merge"], stdin='{"round": "r1"}'),
    case("merge-entry-not-object", ["merge"], stdin='{"entries": ["x"]}'),
    case("merge-entry-no-sid", ["merge"], stdin='{"entries": [{"verdict": "revive"}]}'),
    case("merge-duplicate-sid", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "revive"},'
               ' {"session_id": "a1", "verdict": "blocked"}]}'),
    case("merge-bad-verdict", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "nonsense"}]}'),
    case("merge-qualified-verdict-wrong-class", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "revive:junk"}]}'),
    case("merge-bad-nudge", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "revive", "nudge": "loud"}]}'),
    case("merge-bool-streak", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "revive",'
               ' "unverifiable_streak": true}]}'),
    case("merge-bad-action", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "revive",'
               ' "unverifiable_action": "shout"}]}'),
    case("merge-bad-observation", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "revive",'
               ' "unverifiable_observation": "shout"}]}'),
    case("merge-corrupt-ledger", ["merge"], {"ledger.json": "{broken"},
         stdin='{"round": "r1", "entries": [{"session_id": "a1", "verdict": "revive"}]}'),

    # --- merge: writes ------------------------------------------------------
    case("merge-into-absent", ["merge"],
         stdin='{"round": "2026-12-11T07:00:00Z", "entries": '
               '[{"session_id": "a1", "name": "Alpha", "verdict": "revive",'
               ' "open_boxes": 2, "nudge": "drafted", "suppression": "none",'
               ' "transcript_mtime": 1765000000}]}'),
    case("merge-into-canonical", ["merge"], {"ledger.json": CANONICAL},
         stdin='{"round": "2026-12-11T08:00:00Z", "entries": '
               '[{"session_id": "cccccccc", "name": "New", "verdict": "blocked",'
               ' "open_boxes": 1}]}'),
    case("merge-into-legacy", ["merge"], {"ledger.json": LEGACY},
         stdin='{"round": "2026-12-11T08:00:00Z", "entries": '
               '[{"sid": "eeeeeeee", "name": "FromSidKey", "verdict": "finished",'
               ' "open_boxes": 0}]}'),
    case("merge-qualified-verdict", ["merge"],
         stdin='{"round": "r1", "entries": '
               '[{"session_id": "a1", "verdict": "asleep-until:2026-12-12T00:00:00Z"}]}'),
    case("merge-null-round", ["merge"],
         stdin='{"entries": [{"session_id": "a1", "verdict": "revive"}]}'),
]


def run_case(c):
    tmp = tempfile.mkdtemp(prefix="drive-ledger-fixture-")
    try:
        for name, content in c["files"].items():
            with open(os.path.join(tmp, name), "w", encoding="utf-8") as handle:
                handle.write(content)
        env = dict(os.environ)
        env["SUPERVISOR_DRIVE_LEDGER"] = os.path.join(tmp, "ledger.json")
        proc = subprocess.run(
            [sys.executable, SCRIPT] + c["argv"],
            input=c["stdin"], capture_output=True, text=True, env=env,
            cwd=tmp, timeout=60,
        )
        after = {}
        ledger = os.path.join(tmp, "ledger.json")
        if os.path.exists(ledger):
            with open(ledger, encoding="utf-8") as handle:
                after["ledger.json"] = handle.read()
        return {
            "name": c["name"],
            "argv": c["argv"],
            "files": c["files"],
            "stdin": c["stdin"],
            "exit": proc.returncode,
            "stdout": proc.stdout.replace(tmp, "<TMP>"),
            "stderr": proc.stderr.replace(tmp, "<TMP>"),
            "after": after,
        }
    finally:
        shutil.rmtree(tmp, ignore_errors=True)


def main():
    for c in CASES:
        print(json.dumps(run_case(c), sort_keys=True))
    return 0


if __name__ == "__main__":
    sys.exit(main())
