"""Executable checks for the jq programs that render the who-needs-me endpoint.

The endpoint migration moved the gate predicate and section renderer out of
`scripts/who-needs-me.py` into inline `jq` programs in
`commands/who-needs-me.md`, `commands/steps/drive.md` and
`agents/fleet-sweep-reader.md`. A syntax error or a dropped exclusion there is
invisible to the Python suite (which still tests the script the commands no
longer call), so these tests extract each program from the markdown and run it
against a fixture payload.
"""
import json
import re
import subprocess
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]

SOURCES = [
    ("commands/who-needs-me.md", 1),
    ("commands/steps/drive.md", 2),
    ("agents/fleet-sweep-reader.md", 1),
]

JQ_RE = re.compile(r'jq -r --arg me "\$me" \'(.*?)\'\s*(?:;|\nelse)', re.S)


def payload(source="store", store="ok"):
    return {
        "source": source,
        "sources": {"store": store, "registry": "ok", "panes": "ok"},
        "items": [
            {"item_id": "a1", "dedup_key": "a1", "session_id": "s1", "kind": "question",
             "state": "open", "text": "answer me", "target": "operator",
             "age_seconds": 10, "pane": "10", "headless": False,
             "session_name": "n1", "replayed": False},
            {"item_id": "a2", "dedup_key": "a2", "session_id": "s2", "kind": "permission",
             "state": "answered", "text": "answered", "target": "operator",
             "age_seconds": 20, "pane": "11"},
            {"item_id": "a3", "dedup_key": "a3", "session_id": "me", "kind": "question",
             "state": "open", "text": "self", "target": "operator",
             "age_seconds": 30, "pane": "12"},
            {"item_id": "a4", "dedup_key": "a4", "session_id": "s4", "kind": "question",
             "state": "open", "text": "manager", "target": "goal:x",
             "age_seconds": 40, "pane": "13"},
            {"item_id": "a5", "dedup_key": "a5", "session_id": "s5", "kind": "question",
             "state": "open", "text": "later (on 2026-12-18): wait", "target": "operator",
             "age_seconds": 50, "pane": "14"},
            {"item_id": "a6", "dedup_key": "a6", "session_id": "s6", "kind": "question",
             "state": "open", "text": "rendered panel", "target": "operator",
             "age_seconds": 60, "pane": "15"},
            {"item_id": "a7", "dedup_key": "a7", "session_id": "s7", "kind": "question",
             "state": "open", "text": "reapable", "target": "operator",
             "age_seconds": 70, "pane": "16"},
            {"item_id": "a8", "dedup_key": "a8", "session_id": "s8", "kind": "question",
             "state": "open", "text": "see pane 10 for the decision", "target": "operator",
             "age_seconds": 80, "pane": "17"},
        ],
        "rendered_panels": [
            {"item_id": "a6", "session_id": "s6", "kind": "question", "detail": "x",
             "age_seconds": 1},
        ],
        "reapable": [
            {"item_id": "a7", "session_id": "s7", "kind": "question", "detail": "x",
             "age_seconds": 1},
        ],
        "board_missing": [],
        "stuck": [],
        "idle_turn_ended": [],
        "last_closers": [],
        "sessions": [
            {"session_id": "s1", "name": "n1", "age_state": "active",
             "classification": "active", "age_seconds": 10, "pane": "10"},
        ],
    }


def run_jq(program, data, me="me"):
    proc = subprocess.run(
        ["jq", "-r", "--arg", "me", me, program],
        input=json.dumps(data),
        capture_output=True,
        text=True,
        timeout=15,
    )
    if proc.returncode != 0:
        raise AssertionError(f"jq failed: {proc.stderr.strip()}")
    return proc.stdout


class WhoNeedsMeEndpointJqTest(unittest.TestCase):
    def programs(self):
        for rel, expected in SOURCES:
            text = (ROOT / rel).read_text(encoding="utf-8")
            programs = JQ_RE.findall(text)
            self.assertEqual(
                len(programs), expected,
                f"{rel}: expected {expected} jq program(s), found {len(programs)}",
            )
            for program in programs:
                yield rel, program

    def test_open_gate_excludes_non_gates(self):
        for rel, program in self.programs():
            with self.subTest(file=rel):
                out = run_jq(program, payload())
                self.assertIn("Needs you (1)", out)
                self.assertIn("answer me", out)
                for excluded in ("answered", "self", "manager", "later (on",
                                 "rendered panel", "reapable", "see pane 10"):
                    self.assertNotIn(excluded, out)

    def test_partial_read_marker(self):
        for rel, program in self.programs():
            with self.subTest(file=rel):
                out = run_jq(program, payload(source="event-log", store="unreadable"))
                self.assertIn("PARTIAL READ", out)


if __name__ == "__main__":
    unittest.main()
