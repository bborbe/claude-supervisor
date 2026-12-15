#!/usr/bin/env python3
"""Tests for scripts/orphan-candidates.py.

Covers the logic that decides what counts as an orphan candidate. Each case here
guards a defect the check has actually shipped:

  * frontmatter-only reading -- a whole-file scan matches keys quoted in task-body
    prose and read the task documenting the bug as a routine.
  * the park union -- a parked routine and an orphan are both genuinely dead, so
    the park signal is the only discriminator. Neither signal alone is sufficient.
  * no lower age bound -- the old >=4h cut excluded the recently-died orphans the
    check exists to find.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import tempfile
import time
import unittest
from datetime import date, timedelta

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "orphan-candidates.py")

_spec = importlib.util.spec_from_file_location("orphan_candidates", _SCRIPT)
oc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(oc)


def task_file(directory, name, frontmatter, body="", age_hours=1.0):
    """Write a task file and backdate its mtime by `age_hours`."""
    path = os.path.join(directory, name)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(f"---\n{frontmatter}\n---\n{body}\n")
    stamp = time.time() - age_hours * 3600
    os.utime(path, (stamp, stamp))
    return path


class Frontmatter(unittest.TestCase):
    def test_extracts_only_the_frontmatter_block(self):
        text = "---\nstatus: in_progress\n---\n\nstatus: completed\n"
        self.assertEqual(oc.frontmatter(text), "status: in_progress")

    def test_body_prose_does_not_leak_in(self):
        """The bug this guards: a body line quoting a key read as a real claim."""
        text = (
            "---\nstatus: in_progress\n---\n\n"
            "Note: `created_by: recurring-task-creator` would miss a routine task.\n"
        )
        self.assertIsNone(oc.field(oc.frontmatter(text), "created_by"))

    def test_missing_frontmatter_is_empty(self):
        self.assertEqual(oc.frontmatter("# No frontmatter here\n"), "")

    def test_field_reads_and_unquotes(self):
        block = 'defer_date: "2026-09-19"\nstatus: in_progress'
        self.assertEqual(oc.field(block, "defer_date"), "2026-09-19")
        self.assertEqual(oc.field(block, "status"), "in_progress")

    def test_field_absent_is_none(self):
        self.assertIsNone(oc.field("status: in_progress", "defer_date"))


class ParkFilter(unittest.TestCase):
    """The union of two signals -- neither alone is sufficient."""

    TODAY = date(2026, 9, 18).isoformat()

    def test_future_defer_date_is_parked(self):
        block = 'defer_date: "2026-09-19"\nstatus: in_progress'
        self.assertEqual(oc.is_parked(block, self.TODAY), "defer_date")

    def test_same_day_defer_date_is_not_parked(self):
        """A defer_date naming TODAY is due, not parked -- it surfaces on that date.

        The vault's rule is that a `defer_date` keeps a task `in_progress` and
        makes it available ON that date, so only a date still in the future
        parks it. Reading today as parked cost a deferred row a further full
        day, every time.
        """
        block = 'defer_date: "2026-09-18"'
        self.assertIsNone(oc.is_parked(block, self.TODAY))

    def test_same_day_rfc3339_defer_date_is_not_parked(self):
        """The unquoted shape vault-cli writes must not read as future by length.

        `2026-09-18T00:00:00Z` compares GREATER than `2026-09-18` as a raw string,
        so a comparison that skips the date normalization still parks a same-day
        row of this shape -- the fix would hold for one stored shape and not the
        other, which is the failure the two-shape clause exists to prevent.
        """
        block = "defer_date: 2026-09-18T00:00:00Z"
        self.assertIsNone(oc.is_parked(block, self.TODAY))

    def test_future_rfc3339_defer_date_is_parked(self):
        block = "defer_date: 2026-09-19T00:00:00Z"
        self.assertEqual(oc.is_parked(block, self.TODAY), "defer_date")

    def test_past_defer_date_is_not_parked(self):
        block = 'defer_date: "2026-09-01"'
        self.assertIsNone(oc.is_parked(block, self.TODAY))

    def test_recurring_creator_is_parked_without_defer_date(self):
        """The Start Day family: recurring, but carries no defer_date."""
        block = "created_by: recurring-task-creator"
        self.assertEqual(oc.is_parked(block, self.TODAY), "created_by")

    def test_neither_signal_is_not_parked(self):
        """The real orphans: no defer_date, no created_by."""
        self.assertIsNone(oc.is_parked("status: in_progress", self.TODAY))

    def test_past_defer_date_with_recurring_creator_still_parked(self):
        block = 'defer_date: "2026-09-01"\ncreated_by: recurring-task-creator'
        self.assertEqual(oc.is_parked(block, self.TODAY), "created_by")


class Candidates(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.dir = self._tmp.name
        self.addCleanup(self._tmp.cleanup)
        self.today = date.today().isoformat()

    def names(self, live=(), max_age_days=7):
        found = oc.candidates(self.dir, self.today, max_age_days, set(live))
        return [name for name, _, _ in found]

    def test_open_task_with_dead_session_is_a_candidate(self):
        task_file(self.dir, "Orphan.md", "status: in_progress\nclaude_session_id: 32d5e57c-aaaa", age_hours=3)
        self.assertEqual(self.names(live=[]), ["Orphan"])

    def test_no_lower_bound(self):
        """A 3h-old file is still a candidate -- the old >=4h cut dropped these."""
        task_file(self.dir, "Recent.md", "status: in_progress\nclaude_session_id: aaaa1111", age_hours=3)
        self.assertEqual(self.names(), ["Recent"])

    def test_upper_bound_excludes_backlog(self):
        task_file(self.dir, "Ancient.md", "status: in_progress\nclaude_session_id: bbbb2222", age_hours=24 * 10)
        self.assertEqual(self.names(), [])

    def test_live_session_is_not_a_candidate(self):
        task_file(self.dir, "Owned.md", "status: in_progress\nclaude_session_id: cccc3333-aaaa")
        self.assertEqual(self.names(live=["cccc3333"]), [])

    def test_non_open_status_is_skipped(self):
        task_file(self.dir, "Done.md", "status: completed\nclaude_session_id: dddd4444")
        self.assertEqual(self.names(), [])

    def test_parked_routines_are_skipped(self):
        task_file(self.dir, "Routine.md", "status: in_progress\nclaude_session_id: eeee5555\ncreated_by: recurring-task-creator")
        tomorrow = (date.today() + timedelta(days=1)).isoformat()
        task_file(self.dir, "Scheduled.md", f'status: in_progress\nclaude_session_id: ffff6666\ndefer_date: "{tomorrow}"')
        self.assertEqual(self.names(), [])

    def test_due_today_is_a_candidate(self):
        """A defer_date naming TODAY is due, not parked -- the row must be listed.

        Paired with test_parked_routines_are_skipped: the same fixture one day
        apart must flip the verdict. Without both halves a comparison that is
        never read passes either one alone.
        """
        task_file(self.dir, "Due.md", f'status: in_progress\nclaude_session_id: 7777aaaa\ndefer_date: "{self.today}"')
        self.assertEqual(self.names(), ["Due"])

    def test_missing_session_id_is_skipped(self):
        task_file(self.dir, "Unstamped.md", "status: in_progress")
        self.assertEqual(self.names(), [])

    def test_non_markdown_files_are_ignored(self):
        with open(os.path.join(self.dir, "notes.txt"), "w", encoding="utf-8") as handle:
            handle.write("status: in_progress\nclaude_session_id: 9999aaaa\n")
        self.assertEqual(self.names(), [])


class ResolveFleetSessions(unittest.TestCase):
    def test_explicit_path_wins(self):
        self.assertEqual(oc.resolve_fleet_sessions("/explicit/fleet-sessions.py"), "/explicit/fleet-sessions.py")

    def test_sibling_is_preferred(self):
        """The sibling ships in the same directory, so the two move together."""
        found = oc.resolve_fleet_sessions()
        self.assertIsNotNone(found, "fleet-sessions.py not resolvable from the sibling path")
        self.assertEqual(os.path.dirname(found), os.path.dirname(_SCRIPT))


HELD = "aaaaaaaa-1111-2222-3333-444444444444"
FREE = "bbbbbbbb-1111-2222-3333-444444444444"


class HoldTest(unittest.TestCase):
    """A held session is never an orphan candidate.

    The hold suppresses the ACT only -- the row still renders in the sweep, which
    is what keeps a hold distinguishable from a session that got fixed.

    Both directions are asserted by name: the too-tight case (a held session is
    excluded) and the too-loose case (an UNHELD session in the same run is still a
    candidate). They fail in opposite directions and only one of them looks like a
    bug. The third case is the control -- with the hold removed both are
    candidates, which is what proves the fixture is able to fire at all and the
    exclusion is real rather than an artifact of emitting nothing.
    """

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.holds = os.path.join(self.dir, "session-holds.json")
        self._saved = oc.HOLDS_PATH
        oc.HOLDS_PATH = self.holds
        # No role map: the Hold-window source is off for these store tests, so they
        # never shell out to a real WezTerm and stay host-independent.
        self._saved_map = oc.ROLE_MAP
        oc.ROLE_MAP = os.path.join(self.dir, "no-role-map.json")

    def tearDown(self):
        oc.HOLDS_PATH = self._saved
        oc.ROLE_MAP = self._saved_map

    def write_holds(self, *session_ids):
        entries = ", ".join(
            '"%s": {"reason": "operator: leave it"}' % sid for sid in session_ids
        )
        with open(self.holds, "w", encoding="utf-8") as handle:
            handle.write('{"version": 1, "holds": {%s}}' % entries)

    def names(self):
        return [n for n, _, _ in oc.candidates(self.dir, date.today(), 30, set())]

    def seed(self):
        task_file(self.dir, "held.md", "status: in_progress\nclaude_session_id: " + HELD)
        task_file(self.dir, "free.md", "status: in_progress\nclaude_session_id: " + FREE)

    def test_fires_on_a_held_session(self):
        """Too-tight: a held session is excluded."""
        self.seed()
        self.write_holds(HELD)
        self.assertNotIn("held", self.names())

    def test_does_not_fire_on_a_clean_session(self):
        """Too-loose: an unheld session in the SAME run is still a candidate."""
        self.seed()
        self.write_holds(HELD)
        got = self.names()
        self.assertIn("free", got)
        self.assertNotIn("held", got)

    def test_the_control_fires_when_no_hold_is_set(self):
        """The fixture can fire: with no hold, both are candidates."""
        self.seed()
        self.write_holds()
        self.assertEqual(["free", "held"], sorted(self.names()))

    def test_a_corrupt_store_reads_as_nothing_held(self):
        """Fail-open: an unreadable store must not invent a hold."""
        self.seed()
        with open(self.holds, "w", encoding="utf-8") as handle:
            handle.write("{not json")
        self.assertEqual(["free", "held"], sorted(self.names()))


class HoldWindowTest(unittest.TestCase):
    """The Hold WINDOW -- a pane parked in the role map's Hold window is held.

    The second source of heldness. A failed pane read answers *not held* here, the
    same direction the store read above documents: this predicate DROPS a candidate,
    so inventing a hold would silently drop a real orphan -- the false clean this
    script exists to prevent -- while reading a broken transport as "nothing held"
    merely leaves the row in the candidate list for a later sweep.

    Both directions are asserted by name, and the pane read is stubbed so the suite
    never depends on the host having WezTerm.
    """

    NAME = "⚙ held"
    PANE = 874
    HOLD_WINDOW = 11
    AGENT_WINDOW = 9

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self._holds, self._map = oc.HOLDS_PATH, oc.ROLE_MAP
        self._panes, self._names = oc.panes, oc.registry_names
        # An absent store: the window must hold on its own, with no entry.
        oc.HOLDS_PATH = os.path.join(self.dir, "session-holds.json")
        oc.ROLE_MAP = os.path.join(self.dir, "role-map.json")
        with open(oc.ROLE_MAP, "w", encoding="utf-8") as handle:
            json.dump({"Hold": {"window_id": self.HOLD_WINDOW}}, handle)
        oc.registry_names = lambda: {self.NAME: HELD}

    def tearDown(self):
        oc.HOLDS_PATH, oc.ROLE_MAP = self._holds, self._map
        oc.panes, oc.registry_names = self._panes, self._names

    def pane_in(self, window):
        oc.panes = lambda: [
            {"pane_id": self.PANE, "window_id": window, "title": "✳ " + self.NAME}
        ]

    def seed(self):
        task_file(self.dir, "held.md", "status: in_progress\nclaude_session_id: " + HELD)
        task_file(self.dir, "free.md", "status: in_progress\nclaude_session_id: " + FREE)

    def names(self):
        return [n for n, _, _ in oc.candidates(self.dir, date.today(), 30, set())]

    def test_a_pane_in_the_hold_window_drops_the_candidate(self):
        """Too-tight: a Hold-window pane excludes the row with no store entry."""
        self.pane_in(self.HOLD_WINDOW)
        self.seed()
        self.assertNotIn("held", self.names())
        self.assertIn("free", self.names())

    def test_a_pane_outside_the_hold_window_keeps_the_candidate(self):
        """Too-loose: a pane in another window is an ordinary session."""
        self.pane_in(self.AGENT_WINDOW)
        self.seed()
        self.assertIn("held", self.names())

    def test_a_failed_pane_read_keeps_the_candidate(self):
        """The chosen response for THIS caller: a broken read must not drop a row."""
        oc.panes = lambda: None
        self.seed()
        self.assertIn("held", self.names())


class LegacyHoldFallback(unittest.TestCase):
    def test_read_holds_falls_back_to_legacy_store(self):
        with tempfile.TemporaryDirectory() as d:
            legacy = os.path.join(d, "legacy.json")
            with open(legacy, "w", encoding="utf-8") as handle:
                json.dump({"version": 1, "holds": {"sid-1": {"reason": "operator"}}}, handle)
            missing = os.path.join(d, "missing.json")
            saved = (oc.HOLDS_PATH, oc._DEFAULT_HOLDS_PATH, oc.LEGACY_HOLDS_PATH)
            try:
                oc.HOLDS_PATH = missing
                oc._DEFAULT_HOLDS_PATH = missing
                oc.LEGACY_HOLDS_PATH = legacy
                self.assertIn("sid-1", oc.read_holds())
            finally:
                oc.HOLDS_PATH, oc._DEFAULT_HOLDS_PATH, oc.LEGACY_HOLDS_PATH = saved


if __name__ == "__main__":
    unittest.main()
