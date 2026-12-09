#!/usr/bin/env python3
"""Tests for the fleet-board render cost fixes — each fast path pinned to its old answer.

The board's role classification is a contract (`sessions[].role`), and every change here
only removed work. So each test asserts one of two things: the classification is the same
as before, or the fast path agrees with the reference it replaced.

  * `vault_index()` reads task frontmatter lazily. A name resolving to a `23 Topics` /
    `24 Goals` page still classifies as `manager`, the Fleet Manager root still does, and
    the manager count still leaves it out.
  * `manager_sessions()` skips the task walk. Rule 1 alone decides the manager role, so the
    same manager set must come out with and without task titles.
  * `exit-record-coverage.last_seen()` compares stamp strings, not parsed datetimes.
  * `fleet-colours.last_colour()` scans backwards.
  * `who-needs-me` answers transcript ages from one directory listing.
  * `topic-spawn.fleet_manager_count()` is bounded: a timeout is `None`, never a hang.

Fixtures are `constructed`. Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import pathlib
import subprocess
import tempfile
import time
import unittest
from datetime import datetime, timezone

_SCRIPTS = pathlib.Path(__file__).resolve().parent.parent


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, str(_SCRIPTS / filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


fb = _load("fleet_board_walk", "fleet-board.py")
erc = _load("exit_record_coverage_walk", "exit-record-coverage.py")
fc = _load("fleet_colours_walk", "fleet-colours.py")
wnm = _load("who_needs_me_walk", "who-needs-me.py")
ts = _load("topic_spawn_walk", "topic-spawn.py")


def _sid(n):
    return f"{n:08d}-0000-0000-0000-000000000000"


def _write(path, text):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_text(text, encoding="utf-8")


class TestRoleClassificationUnchanged(unittest.TestCase):
    """SC3 — the lazy index classifies exactly as the eager one did."""

    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = pathlib.Path(tmp.name)
        self.vault = root / "vault-a"
        _write(self.vault / "23 Topics" / "Manager Layer.md", "## Goals\n- [[Sample Goal]]\n")
        _write(self.vault / "24 Goals" / "Sample Goal.md", "---\nstatus: in_progress\n---\n")
        _write(self.vault / "25 Tasks" / "Some Task.md",
               "---\ngoals:\n    - '[[Sample Goal]]'\nstatus: in_progress\n---\n")
        _write(self.vault / "25 Tasks" / "Owned Task.md",
               "---\nmanaged_by: '[[Manager Layer]]'\n---\n")
        # The same title in a second vault, with links — the eager read let the LATER
        # file with links win, and the lazy read must replay that order.
        self.vault_b = root / "vault-b"
        _write(self.vault_b / "25 Tasks" / "Some Task.md",
               "---\ngoals:\n    - '[[Other Goal]]'\n---\n")

    def _index(self):
        return fb.vault_index([str(self.vault), str(self.vault_b)])

    def test_a_topic_or_goal_name_is_a_manager_and_the_root_is_too(self):
        registry = {
            _sid(1): {"status": "idle", "name": "Fleet Manager", "cwd": ""},
            _sid(2): {"status": "idle", "name": "Manager Layer", "cwd": ""},
            _sid(3): {"status": "idle", "name": "Sample Goal", "cwd": ""},
            _sid(4): {"status": "busy", "name": "Some Task", "cwd": ""},
        }
        g = fb.build_grouping(registry, self._index(), {}, set(), {_sid(4): ["Some Task"]})
        self.assertEqual(g.role_of(_sid(1)), "manager")
        self.assertEqual(g.role_of(_sid(2)), "manager")
        self.assertEqual(g.role_of(_sid(3)), "manager")
        self.assertEqual(g.role_of(_sid(4)), "worker")
        managers = fb.managers_of(registry, g)
        self.assertEqual(fb.manager_count(managers), 2, "the Fleet Manager root is excluded")

    def test_the_glyph_stripped_root_is_excluded_too(self):
        managers = {_sid(1): "⚙ Fleet Manager", _sid(2): "Manager Layer"}
        self.assertEqual(fb.manager_count(managers), 1)

    def test_task_frontmatter_is_read_only_when_asked(self):
        reads = []
        real = fb._read_task_head

        def counting(path):
            reads.append(path)
            return real(path)

        fb._read_task_head = counting
        try:
            index = self._index()
            task_reads = [p for p in reads if "25 Tasks" in p]
            self.assertEqual(task_reads, [], "building the index opens no task file")
            self.assertEqual(index.managed_by_of("Owned Task"), "Manager Layer")
            self.assertEqual(index.goals_of("some task"), ["Other Goal"],
                             "the later same-titled file with links wins, as before")
            self.assertEqual(index.goals_of("Unknown"), [])
        finally:
            fb._read_task_head = real

    def test_manager_role_does_not_depend_on_task_titles(self):
        registry = {
            _sid(1): {"status": "idle", "name": "Fleet Manager", "cwd": ""},
            _sid(2): {"status": "idle", "name": "Manager Layer", "cwd": ""},
            _sid(5): {"status": "idle", "name": "Orange One", "cwd": ""},
            _sid(4): {"status": "busy", "name": "Some Task", "cwd": ""},
        }
        colours = {_sid(5): "orange"}
        with_titles = fb.build_grouping(registry, self._index(), colours, set(),
                                        {_sid(4): ["Some Task"]})
        without = fb.build_grouping(registry, self._index(), colours, set(), {})
        self.assertEqual(fb.managers_of(registry, with_titles),
                         fb.managers_of(registry, without))


def _line(stamp, **fields):
    return "\t".join([stamp] + [f"{k}={v}" for k, v in fields.items()])


class TestLastSeenFastPath(unittest.TestCase):
    """`last_seen()` must agree with the strptime reference on every shape."""

    def _both(self, lines, alive=lambda pid: pid == 100):
        return erc.last_seen(lines, alive), erc._last_seen_slow(lines, alive)

    def test_agrees_on_heartbeats_after_a_live_spawn(self):
        lines = [
            _line("2026-12-07T10:00:00Z", kind="heartbeat", pid="1"),
            _line("2026-12-07T10:05:00Z", kind="spawn", writer="trap", pid="100"),
            _line("2026-12-07T10:06:00Z", kind="heartbeat", pid="100"),
            _line("2026-12-07T10:07:00Z", kind="heartbeat", pid="100"),
        ]
        fast, slow = self._both(lines)
        self.assertEqual(fast, slow)
        self.assertEqual(fast, datetime(2026, 12, 7, 10, 7, tzinfo=timezone.utc))

    def test_agrees_when_only_a_spawn_exists_and_when_nothing_does(self):
        spawn_only = [_line("2026-12-07T10:05:00Z", kind="spawn", writer="trap", pid="100")]
        self.assertEqual(*self._both(spawn_only))
        dead = [_line("2026-12-07T10:05:00Z", kind="spawn", writer="trap", pid="7")]
        self.assertEqual(self._both(dead), (None, None))
        self.assertEqual(self._both([]), (None, None))

    def test_an_impossible_winning_stamp_falls_back_to_the_reference(self):
        lines = [
            _line("2026-12-07T10:00:00Z", kind="heartbeat", pid="1"),
            _line("2026-13-40T99:00:00Z", kind="heartbeat", pid="1"),  # shape-valid, unparseable
            _line("garbage", kind="heartbeat", pid="1"),
        ]
        fast, slow = self._both(lines)
        self.assertEqual(fast, slow)
        self.assertEqual(fast, datetime(2026, 12, 7, 10, 0, tzinfo=timezone.utc))


def _forward_last_colour(path):
    """The pre-2026-12-07 forward scan — the reference the backward scan must match."""
    colour = None
    with open(path, "r", errors="ignore") as fh:
        for line in fh:
            if '"agent-color"' not in line:
                continue
            try:
                colour = json.loads(line).get("agentColor") or colour
            except ValueError:
                continue
    return colour


class TestLastColourBackwardScan(unittest.TestCase):
    def _check(self, lines):
        with tempfile.NamedTemporaryFile("w", suffix=".jsonl", delete=False) as fh:
            fh.write("".join(lines))
        self.addCleanup(os.unlink, fh.name)
        self.assertEqual(fc.last_colour(pathlib.Path(fh.name)), _forward_last_colour(fh.name))
        return fc.last_colour(pathlib.Path(fh.name))

    def test_newest_colour_wins(self):
        got = self._check([
            json.dumps({"type": "agent-color", "agentColor": "pink"}) + "\n",
            json.dumps({"type": "user", "message": "hi"}) + "\n",
            json.dumps({"type": "agent-color", "agentColor": "orange"}) + "\n",
        ])
        self.assertEqual(got, "orange")

    def test_an_empty_or_malformed_newest_record_keeps_the_older_colour(self):
        got = self._check([
            json.dumps({"type": "agent-color", "agentColor": "cyan"}) + "\n",
            json.dumps({"type": "agent-color", "agentColor": ""}) + "\n",
            '{"type": "agent-color", broken\n',
        ])
        self.assertEqual(got, "cyan")

    def test_no_record_and_an_empty_file_are_none(self):
        self.assertIsNone(self._check([json.dumps({"type": "user"}) + "\n"]))
        self.assertIsNone(self._check([]))

    def test_a_last_line_without_a_newline_still_counts(self):
        self.assertEqual(
            self._check([json.dumps({"type": "agent-color", "agentColor": "red"})]), "red")


class TestTranscriptIndex(unittest.TestCase):
    def setUp(self):
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        self.root = pathlib.Path(tmp.name)
        self._old = wnm.PROJECTS_DIR
        wnm.PROJECTS_DIR = str(self.root)
        wnm._AGE_CACHE.clear()
        self.addCleanup(self._restore)

    def _restore(self):
        wnm.PROJECTS_DIR = self._old
        wnm._AGE_CACHE.clear()

    def test_index_matches_the_glob_reader(self):
        _write(self.root / "proj-a" / f"{_sid(1)}.jsonl", "{}\n")
        _write(self.root / "proj-b" / f"{_sid(1)}.jsonl", "{}\n")
        _write(self.root / ".hidden" / f"{_sid(2)}.jsonl", "{}\n")  # glob `*` skips it
        old = time.time() - 3600
        os.utime(self.root / "proj-a" / f"{_sid(1)}.jsonl", (old, old))
        for sid in (_sid(1), _sid(2), _sid(3)):
            fast, fast_failed = wnm._indexed_age_read(sid)
            slow, slow_failed = wnm._transcript_age_read(sid)
            self.assertEqual(fast_failed, slow_failed)
            if slow == float("inf"):
                self.assertEqual(fast, slow, sid)
            else:
                self.assertAlmostEqual(fast, slow, delta=2, msg=sid)
        self.assertEqual(wnm._indexed_age_read(_sid(2))[0], float("inf"))

    def test_clearing_the_age_cache_clears_the_index(self):
        self.assertEqual(wnm.session_transcript_age(_sid(4)), float("inf"))
        _write(self.root / "proj-a" / f"{_sid(4)}.jsonl", "{}\n")
        wnm._AGE_CACHE.clear()
        self.assertLess(wnm.session_transcript_age(_sid(4)), 60)


class TestTopicSpawnCountIsBounded(unittest.TestCase):
    def setUp(self):
        self._run = ts.subprocess.run
        self.addCleanup(setattr, ts.subprocess, "run", self._run)

    def _stub(self, fn):
        ts.subprocess.run = fn

    def test_a_timeout_is_none_never_a_hang(self):
        seen = {}

        def timing_out(cmd, **kw):
            seen["timeout"] = kw.get("timeout")
            raise subprocess.TimeoutExpired(cmd, kw.get("timeout"))

        self._stub(timing_out)
        self.assertIsNone(ts.fleet_manager_count())
        self.assertIsNotNone(seen["timeout"])
        self.assertLess(seen["timeout"], 30, "under the wrapper's 30 s ceiling-check budget")

    def test_the_count_is_read_as_an_integer(self):
        self._stub(lambda cmd, **kw: subprocess.CompletedProcess(cmd, 0, "7\n", ""))
        self.assertEqual(ts.fleet_manager_count(), 7)

    def test_a_failed_or_garbled_count_is_none(self):
        self._stub(lambda cmd, **kw: subprocess.CompletedProcess(cmd, 1, "", "boom"))
        self.assertIsNone(ts.fleet_manager_count())
        self._stub(lambda cmd, **kw: subprocess.CompletedProcess(cmd, 0, "lots", ""))
        self.assertIsNone(ts.fleet_manager_count())


if __name__ == "__main__":
    unittest.main()
