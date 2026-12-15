#!/usr/bin/env python3
"""Tests for scripts/fleet-board.py.

Covers the two things the board must not get wrong, both of which fail silently
in production:

  * **Every bucket consults a signal the registry status cannot supply.** A stub
    that maps `busy`->running, `idle`->idle, else->problem passes a naive reading
    of the design and is wrong: it has no `needs-input` output at all, and it
    reports a stuck `busy` session as `running`. The fixtures below make both
    failures observable — `GATED` is `idle` and must still reach `needs-input`,
    and `STUCK` is `busy` and must reach `problem` rather than `running`.

  * **No row is silently dropped.** The board's whole reason to exist is that the
    previous join was done in prose and could miss a session without saying so.
    `coverage_errors()` is the positive control, and
    `test_coverage_control_fails_on_a_dropped_row` proves it can fail — a control
    that has never failed is indistinguishable from one that cannot. The tree adds
    a second place a row can vanish (`build_tree` returning fewer ids than it was
    given), so `tree_errors()` carries its own positive control.

  * **The grouping rules 1-4 put each session under the right parent.** The four
    rules are the whole point of the tree, and every one of them can be skipped by
    an implementation that still renders a plausible-looking board: drop the goal
    chain and everything lands under the root; drop the colour signal and every
    manager becomes a worker. The fixtures below make each rule observable.

The fixtures are `constructed`: hand-written to exercise the branches, carrying no
claim about the live fleet. The live claims belong to `# Results` on the task page,
which records a real run against the real registry.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import sys
import tempfile
import unittest
from pathlib import Path

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "fleet-board.py")

_spec = importlib.util.spec_from_file_location("fleet_board", _SCRIPT)
fb = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(fb)

# The renderer, imported the same way, so the no-wrap assertion is made against
# the thing that actually draws the box rather than a second width model that
# could disagree with it.
_BSpec = importlib.util.spec_from_file_location(
    "box_table", os.path.join(os.path.dirname(os.path.dirname(_HERE)),
                                     "testdata", "sweepgate", "reference", "box-table.py")
)
bt = importlib.util.module_from_spec(_BSpec)
_BSpec.loader.exec_module(bt)

CWD = "/Users/x/Documents/Obsidian/my-vault"


class ColourCensusContract(unittest.TestCase):
    """`colour_census` must survive every shape a producer can emit.

    ⚠️ The Go producer briefly emitted `"sessions": null` for an empty census. A
    `TypeError` from iterating `None` is not in the function's except tuple, so it
    crashed the whole board render rather than degrading to "not recorded" — the
    opposite of the contract this function's own docstring states.
    """

    def run_with(self, doc):
        class Proc:
            returncode = 0
            stdout = json.dumps(doc)
            stderr = ""

        saved = fb.subprocess.run
        fb.subprocess.run = lambda *a, **k: Proc()
        try:
            return fb.colour_census()
        finally:
            fb.subprocess.run = saved

    def test_a_null_sessions_field_degrades_to_empty(self):
        self.assertEqual(self.run_with({"sessions": None, "panes_read": True}), {})

    def test_an_absent_sessions_field_degrades_to_empty(self):
        self.assertEqual(self.run_with({"panes_read": True}), {})

    def test_rows_map_to_session_id_and_colour(self):
        got = self.run_with({"sessions": [
            {"session_id": "a", "colour": "cyan"},
            {"session_id": "b", "colour": None},
        ], "panes_read": True})
        self.assertEqual(got, {"a": "cyan", "b": ""})



def _sid(n):
    return f"aaaabbbb-0000-0000-0000-00000000000{n}"


# `constructed` — one session of each kind, plus the two collision cases.
REGISTRY = {
    _sid(1): {"status": "busy", "name": "Busy One", "cwd": CWD},
    _sid(2): {"status": "idle", "name": "Idle One", "cwd": CWD},
    _sid(3): {"status": "idle", "name": "Gated One", "cwd": CWD},
    _sid(4): {"status": "busy", "name": "Stuck One", "cwd": CWD},
    _sid(5): {"status": "waiting", "name": "Waiting One", "cwd": CWD},
    _sid(6): {"status": "busy", "name": "Busy And Gated", "cwd": CWD},
}
GATES = {_sid(3), _sid(6)}
STUCK = {_sid(4)}
AGES = {sid: 5.0 for sid in REGISTRY}
TITLES = {_sid(1): ["Some Task"]}


def buckets(registry=None, gates=None, stuck=None):
    rows, _ = fb.build_rows(
        registry if registry is not None else REGISTRY,
        GATES if gates is None else gates,
        STUCK if stuck is None else stuck,
        TITLES,
        AGES,
    )
    return {r["session_id"]: r["bucket"] for r in rows}


class TestBuckets(unittest.TestCase):
    def test_each_bucket_is_reachable(self):
        """One session of each kind lands in its own bucket."""
        b = buckets()
        self.assertEqual(b[_sid(1)], "running")
        self.assertEqual(b[_sid(2)], "idle")
        self.assertEqual(b[_sid(3)], "needs-input")
        self.assertEqual(b[_sid(4)], "problem")
        self.assertEqual(sorted(set(b.values())), ["idle", "needs-input", "problem", "running"])

    def test_problem_outranks_running(self):
        """A `busy` session past --stuck-min is `problem`, never `running`.

        The collision case. Without it the precedence rule is prose, and a stub
        that reads only `status` reports a wedged session as working.
        """
        self.assertEqual(buckets()[_sid(4)], "problem")

    def test_needs_input_outranks_running(self):
        """A `busy` session holding an open gate is `needs-input` — a gate blocks
        whatever the status field says."""
        self.assertEqual(buckets()[_sid(6)], "needs-input")

    def test_a_gate_on_an_idle_session_is_needs_input(self):
        """The second signal is independent of status: `idle` alone would say
        nothing is wanted, and the gate says otherwise."""
        b = buckets(gates=set())
        self.assertEqual(b[_sid(3)], "idle", "without a gate the same session is idle")
        self.assertEqual(buckets()[_sid(3)], "needs-input")

    def test_waiting_falls_through_to_idle(self):
        """`waiting` is transient and explicitly NOT blocked-on-a-human, so it
        must not invent a fifth bucket — the classification has to be total."""
        self.assertEqual(buckets()[_sid(5)], "idle")

    def test_a_status_only_stub_cannot_pass(self):
        """The lazy implementation, run against the same fixtures, gets two rows
        wrong — so the suite fails it rather than blessing it."""

        def stub(status):
            return "running" if status in ("busy", "shell") else "idle"

        real = buckets()
        lazy = {sid: stub(rec["status"]) for sid, rec in REGISTRY.items()}
        self.assertNotEqual(real, lazy)
        self.assertEqual(lazy[_sid(4)], "running", "the stub calls the stuck session running")
        self.assertEqual(lazy[_sid(3)], "idle", "the stub misses the gate entirely")

    def test_every_registry_entry_gets_exactly_one_row(self):
        rows, _ = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES)
        self.assertEqual(len(rows), len(REGISTRY))
        self.assertEqual(len({r["session_id"] for r in rows}), len(REGISTRY))

    def test_an_absent_transcript_renders_as_absent(self):
        """`session_transcript_age()` answers `inf` for no transcript, which is not
        a duration — it must not reach `human_age()` and must not print `inf`."""
        rows, _ = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, {_sid(1): float("inf")})
        cell = next(r for r in rows if r["session_id"] == _sid(1))["cells"][-1]
        self.assertEqual(cell, "—")

    def test_rows_render_through_box_table(self):
        """The document is valid box-table input, and no cell overruns its width."""
        rows, _ = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES)
        for r in rows:
            self.assertEqual(len(r["cells"]), len(fb.HEADER))
            for cell, w in zip(r["cells"], fb.WIDTHS):
                self.assertLessEqual(_dwidth(cell), w, f"cell {cell!r} overruns its column")


def _dwidth(s):
    """Display width, mirroring box-table.py — emoji occupy two cells."""
    import unicodedata

    total = 0
    for i, ch in enumerate(s):
        w = 2 if unicodedata.east_asian_width(ch) in ("W", "F") else 1
        if w == 1 and i + 1 < len(s) and s[i + 1] == "️":
            w = 2
        total += w
    return total


class TestSaturation(unittest.TestCase):
    """The working ratio counts the RAW STATUS, never the `running` bucket.

    The two disagree on this fixture by construction: three sessions carry a
    running status, but only one is bucketed `running` — the other two are
    `problem` and `needs-input` by precedence. A numerator read off
    `counts["running"]` reports 1/6 where the fleet is working 3/6, dropping
    exactly the sessions the reading exists to show.
    """

    def test_numerator_counts_status_not_bucket(self):
        """The collision case, and the one a plausible implementation gets wrong."""
        s = fb.fleet_saturation(REGISTRY)
        self.assertEqual(s["numerator"], 3, "three sessions carry a running status")
        self.assertEqual(s["denominator"], 6)
        rows, _ = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES)
        running_bucket = sum(1 for r in rows if r["bucket"] == "running")
        self.assertEqual(running_bucket, 1, "the bucket disagrees with the status")
        self.assertNotEqual(s["numerator"], running_bucket)

    def test_shell_counts_and_waiting_and_idle_do_not(self):
        """`shell` is the second conclusive status; `waiting` is transient and
        explicitly not blocked-on-a-human, so it must not inflate the numerator."""
        reg = {
            _sid(1): {"status": "shell", "name": "Shell", "cwd": CWD},
            _sid(2): {"status": "waiting", "name": "Waiting", "cwd": CWD},
            _sid(3): {"status": "idle", "name": "Idle", "cwd": CWD},
        }
        s = fb.fleet_saturation(reg)
        self.assertEqual(s["numerator"], 1)
        self.assertEqual(s["denominator"], 3)

    def test_an_empty_fleet_is_none_not_zero(self):
        """An empty fleet answers None, never 0.0 — no live sessions and nothing
        working are different readings and must not render alike."""
        self.assertIsNone(fb.fleet_saturation({})["ratio"])

    def test_a_fully_working_fleet_is_one(self):
        reg = {_sid(1): {"status": "busy", "name": "Busy", "cwd": CWD}}
        self.assertEqual(fb.fleet_saturation(reg)["ratio"], 1.0)

    def test_a_missing_status_is_not_working(self):
        """An unreadable status must not be counted as work."""
        reg = {_sid(1): {"name": "No Status", "cwd": CWD}}
        self.assertEqual(fb.fleet_saturation(reg)["numerator"], 0)


class TestCoverageControl(unittest.TestCase):
    """SC3 — the assertion that makes a silently-dropped row impossible."""

    def setUp(self):
        self.registry_ids = set(REGISTRY)
        self.row_ids = list(self.registry_ids)
        self.fresh = {_sid(1), _sid(2)}

    def test_a_complete_board_passes(self):
        self.assertEqual(fb.coverage_errors(self.row_ids, self.registry_ids, self.fresh), [])

    def test_a_dropped_row_fails(self):
        """The positive control. If this cannot fail, the assertion proves nothing."""
        errors = fb.coverage_errors(self.row_ids[:-1], self.registry_ids, self.fresh)
        self.assertTrue(errors, "a dropped registry entry must be an error")

    def test_a_dropped_transcript_fresh_row_fails(self):
        """(b): the independently-derived half. A fresh session the registry
        carries but the rows omit is exactly the silent-drop failure."""
        errors = fb.coverage_errors(
            [i for i in self.row_ids if i != _sid(1)], self.registry_ids, self.fresh
        )
        self.assertTrue(any("transcript-fresh" in e for e in errors))

    def test_a_duplicated_row_fails(self):
        errors = fb.coverage_errors(self.row_ids + [_sid(1)], self.registry_ids, self.fresh)
        self.assertTrue(any("duplicate" in e for e in errors))

    def test_a_residual_is_not_an_error(self):
        """(c): a transcript-fresh session holding no registry entry is a real
        population — a headless worker holds no entry at all — so it is reported,
        never treated as a coverage failure and never asserted equal."""
        fresh = self.fresh | {"ccccdddd-0000-0000-0000-000000000099"}
        self.assertEqual(fb.coverage_errors(self.row_ids, self.registry_ids, fresh), [])

    def test_a_row_from_neither_source_is_caught(self):
        """The row set now has two sources. Widening it without widening this assertion
        would make the check vacuous — it would pass for a row invented by neither source,
        which is the false-clean it exists to catch."""
        errors = fb.coverage_errors(self.row_ids + ["invented"], self.registry_ids, self.fresh, {"beat1"})
        self.assertTrue(any("neither the registry nor the heartbeat store" in e for e in errors))

    def test_a_heartbeat_session_with_no_row_is_caught(self):
        errors = fb.coverage_errors(self.row_ids, self.registry_ids, self.fresh, {"beat1"})
        self.assertTrue(any("heartbeat sessions with no row" in e for e in errors))

    def test_a_covered_heartbeat_row_is_accepted(self):
        errors = fb.coverage_errors(self.row_ids + ["beat1"], self.registry_ids, self.fresh, {"beat1"})
        self.assertEqual(errors, [])

    def test_the_heartbeat_argument_defaults_to_empty(self):
        """Every pre-existing caller passes three arguments; the fourth must not turn
        their call into an error about heartbeat sessions nobody told it about."""
        self.assertEqual(fb.coverage_errors(self.row_ids, self.registry_ids, self.fresh), [])


def _group_index():
    """A `constructed` vault: two topics, two goals, one goal owned by a topic.

    `constructed` — hand-written to exercise the branches, carrying no claim about
    the live vault. The live claims belong to `# Progress` on the task page, which
    quotes a real run against the real vault.
    """
    return fb.VaultIndex(
        topics=["Manager Layer", "Attention Routing"],
        goals=[
            "Sample Goal A",
            "Sample Goal B",
        ],
        task_titles=["Some Task", "Deep Task", "Goal-Less Task"],
        task_goals={
            "some task": ["Sample Goal A"],
            "deep task": ["Sample Goal B"],
        },
        goal_topics={
            "sample goal a": ["Manager Layer"],
            "sample goal b": ["Manager Layer"],
        },
    )


# `constructed` — one session per rule, plus the two specificity cases.
GROUP_REGISTRY = {
    _sid(9): {"status": "idle", "name": "Fleet Manager", "cwd": CWD},
    _sid(2): {"status": "idle", "name": "Manager Layer", "cwd": CWD},
    _sid(6): {"status": "idle", "name": "Orange One", "cwd": CWD},
    _sid(7): {"status": "idle", "name": "Sample Goal B", "cwd": CWD},
    _sid(3): {"status": "busy", "name": "Some Task", "cwd": CWD},
    _sid(8): {"status": "idle", "name": "Deep Task", "cwd": CWD},
    _sid(4): {"status": "idle", "name": "Goal-Less Task", "cwd": CWD},
    _sid(5): {"status": "idle", "name": "Unstamped Session", "cwd": CWD},
}
GROUP_TITLES = {_sid(3): ["Some Task"], _sid(8): ["Deep Task"], _sid(4): ["Goal-Less Task"]}
GROUP_COLOURS = {_sid(6): "orange"}
GROUP_AGES = {sid: 5.0 for sid in GROUP_REGISTRY}


def _grouping():
    return fb.build_grouping(GROUP_REGISTRY, _group_index(), GROUP_COLOURS, set(), GROUP_TITLES)


def _group_rows():
    g = _grouping()
    rows, _ = fb.build_rows(GROUP_REGISTRY, set(), set(), GROUP_TITLES, GROUP_AGES, grouping=g)
    return g, rows


class TestGroupingRules(unittest.TestCase):
    """Design rules 1-4 — each one observable, so none can be silently skipped."""

    def test_rule_1_the_root_is_the_fleet_manager(self):
        g = _grouping()
        self.assertEqual(g.role_of(_sid(9)), "manager")
        self.assertIsNone(g.parent_of(_sid(9)), "the root answers to nobody")

    def test_rule_1_a_name_resolving_to_a_topic_page_is_a_manager(self):
        self.assertEqual(_grouping().role_of(_sid(2)), "manager")

    def test_rule_1_colour_alone_makes_a_manager(self):
        """The signal that catches a manager whose subject cannot be resolved.

        Without it every subject-less manager reads as a worker — the whole class
        the tree exists to make visible.
        """
        g = _grouping()
        self.assertEqual(g.role_of(_sid(6)), "manager")
        self.assertIsNone(g.subject_of(_sid(6)), "orange proves a manager, not its scope")

    def test_a_worker_whose_goal_has_no_manager_parents_to_the_declaring_topic(self):
        """The goal tier is merged into the topic tier (2026-11-24), so the topic
        manager that declares the goal is its only manager.

        `_sid(2)` is the live topic manager for "Manager Layer", which lists
        "Sample Goal A"; `_sid(3)`'s task names that goal, and no goal manager is
        live. The worker now parents to the declaring topic manager (`_sid(2)`),
        not the fleet manager — the merge's whole point.
        """
        g = _grouping()
        self.assertEqual(g.role_of(_sid(3)), "worker")
        self.assertEqual(g.parent_of(_sid(3)), _sid(2))

    def test_rule_2_a_goal_manager_wins_over_its_topic(self):
        """Both a goal-subject manager and its declaring topic's manager exist; the
        worker is parented to the goal manager — the goal is the first rung, the
        declaring topic the fallback."""
        g = _grouping()
        self.assertEqual(g.parent_of(_sid(8)), _sid(7))

    def test_rule_3_a_goal_less_worker_goes_under_the_root(self):
        g = _grouping()
        self.assertEqual(g.role_of(_sid(4)), "worker")
        self.assertEqual(g.parent_of(_sid(4)), _sid(9))

    def test_rule_3_a_goal_with_no_live_manager_goes_under_the_root(self):
        """The chain resolves but no manager is live to own it, so the fleet layer
        does — a worker is never left parentless."""
        without = {k: v for k, v in GROUP_REGISTRY.items() if k != _sid(2)}
        g = fb.build_grouping(without, _group_index(), GROUP_COLOURS, set(), GROUP_TITLES)
        self.assertEqual(g.role_of(_sid(3)), "worker")
        self.assertEqual(g.parent_of(_sid(3)), _sid(9))

    def test_tier_1_managed_by_beats_the_goals_order(self):
        """The doc's tier 1: a task's own `managed_by` subject is tried before its
        `goals:`, so a two-goal task resolves to the manager it names rather than to
        the first goal that resolves."""
        index = fb.VaultIndex(
            goals=["Sample Goal A", "Sample Goal B"],
            task_titles=["Some Task"],
            task_goals={"some task": ["Sample Goal A", "Sample Goal B"]},
            task_managed_by={"some task": "Sample Goal B"},
        )
        registry = {
            _sid(9): {"status": "idle", "name": "Fleet Manager", "cwd": CWD},
            _sid(10): {"status": "idle", "name": "Sample Goal A", "cwd": CWD},
            _sid(7): {"status": "idle", "name": "Sample Goal B", "cwd": CWD},
            _sid(3): {"status": "busy", "name": "Some Task", "cwd": CWD},
        }
        g = fb.build_grouping(registry, index, {}, set(), {_sid(3): ["Some Task"]})
        self.assertEqual(g.parent_of(_sid(3)), _sid(7))

    def test_tier_1_absent_managed_by_falls_through_to_goals(self):
        """The field is hand-authored, so absent is the common case and never an
        error — the task's `goals:` order still decides."""
        index = fb.VaultIndex(
            goals=["Sample Goal A", "Sample Goal B"],
            task_titles=["Some Task"],
            task_goals={"some task": ["Sample Goal A", "Sample Goal B"]},
        )
        registry = {
            _sid(9): {"status": "idle", "name": "Fleet Manager", "cwd": CWD},
            _sid(10): {"status": "idle", "name": "Sample Goal A", "cwd": CWD},
            _sid(7): {"status": "idle", "name": "Sample Goal B", "cwd": CWD},
            _sid(3): {"status": "busy", "name": "Some Task", "cwd": CWD},
        }
        g = fb.build_grouping(registry, index, {}, set(), {_sid(3): ["Some Task"]})
        self.assertEqual(g.parent_of(_sid(3)), _sid(10))

    def test_tier_1_unresolvable_managed_by_falls_through_to_goals(self):
        """A `managed_by` naming a subject with no live manager is not an error and
        must not strand the worker — the chain continues at tier 2."""
        index = fb.VaultIndex(
            goals=["Sample Goal A"],
            task_titles=["Some Task"],
            task_goals={"some task": ["Sample Goal A"]},
            task_managed_by={"some task": "Nobody Is Live Here"},
        )
        registry = {
            _sid(9): {"status": "idle", "name": "Fleet Manager", "cwd": CWD},
            _sid(10): {"status": "idle", "name": "Sample Goal A", "cwd": CWD},
            _sid(3): {"status": "busy", "name": "Some Task", "cwd": CWD},
        }
        g = fb.build_grouping(registry, index, {}, set(), {_sid(3): ["Some Task"]})
        self.assertEqual(g.parent_of(_sid(3)), _sid(10))

    def test_managed_by_naming_a_topic_still_parents_to_that_topic(self):
        """Tier 1 is the operator's own declaration: a `managed_by` naming a topic
        keeps that topic manager as the worker's parent."""
        index = fb.VaultIndex(
            topics=["Manager Layer"],
            task_titles=["Some Task"],
            task_managed_by={"some task": "Manager Layer"},
        )
        registry = {
            _sid(9): {"status": "idle", "name": "Fleet Manager", "cwd": CWD},
            _sid(2): {"status": "idle", "name": "Manager Layer", "cwd": CWD},
            _sid(3): {"status": "busy", "name": "Some Task", "cwd": CWD},
        }
        g = fb.build_grouping(registry, index, {}, set(), {_sid(3): ["Some Task"]})
        self.assertEqual(g.parent_of(_sid(3)), _sid(2))

    def test_a_task_listed_directly_under_a_topic_resolves_to_that_topic(self):
        """F4 — the design's nearest-ancestor case.

        A task named as an entry in a topic's `## Goals` carries no `goals:` and no
        `managed_by`, so before `task_topics` existed the goal chain was empty and
        the task fell straight to the root — the fleet manager claimed work the
        topic manager owns.
        """
        index = fb.VaultIndex(
            topics=["Manager Layer"],
            goals=[],
            task_titles=["Some Task"],
            task_topics={"some task": ["Manager Layer"]},
        )
        registry = {
            _sid(9): {"status": "idle", "name": "Fleet Manager", "cwd": CWD},
            _sid(10): {"status": "idle", "name": "Manager Layer", "cwd": CWD},
            _sid(3): {"status": "busy", "name": "Some Task", "cwd": CWD},
        }
        g = fb.build_grouping(registry, index, {}, set(), {_sid(3): ["Some Task"]})
        self.assertEqual(g.parent_of(_sid(3)), _sid(10))

    def test_a_task_under_no_topic_still_falls_to_the_root(self):
        """The control that keeps the new rung from claiming every task."""
        index = fb.VaultIndex(
            topics=["Manager Layer"],
            goals=[],
            task_titles=["Some Task"],
        )
        registry = {
            _sid(9): {"status": "idle", "name": "Fleet Manager", "cwd": CWD},
            _sid(10): {"status": "idle", "name": "Manager Layer", "cwd": CWD},
            _sid(3): {"status": "busy", "name": "Some Task", "cwd": CWD},
        }
        g = fb.build_grouping(registry, index, {}, set(), {_sid(3): ["Some Task"]})
        self.assertEqual(g.parent_of(_sid(3)), _sid(9))

    def test_rule_4_no_task_file_is_unmanaged(self):
        g = _grouping()
        self.assertEqual(g.role_of(_sid(5)), "unmanaged")
        self.assertEqual(g.parent_of(_sid(5)), "unmanaged")

    def test_rule_4_does_not_swallow_a_manager(self):
        """A manager carries no task stamp either; detection runs first, so the
        root and every orange manager stay out of `Unmanaged`."""
        g = _grouping()
        for sid in (_sid(9), _sid(2), _sid(6), _sid(7)):
            self.assertEqual(g.role_of(sid), "manager", sid)


class TestManagerNameCandidates(unittest.TestCase):
    """A manager's name may carry its tier; the subject must still be recoverable.

    The legacy bare form is kept because a manager opened before the rename is
    still live under it — a resolver that knew only the new form would report the
    row unowned and open a duplicate.
    """

    def test_legacy_bare_form(self):
        # `Some Goal Manager` is ambiguous by construction: the legacy reading is
        # subject `Some Goal`, the tier reading is subject `Some`. Both are tried.
        self.assertEqual(
            fb.manager_name_candidates("Some Goal Manager"),
            ["Some Goal Manager", "Some Goal", "Some"],
        )

    def test_goal_form(self):
        self.assertEqual(
            fb.manager_name_candidates("Some Goal Goal Manager"),
            ["Some Goal Goal Manager", "Some Goal Goal", "Some Goal"],
        )

    def test_topic_form_keeps_the_intermediate_title(self):
        # A subject whose own title ends in `Topic` must resolve through the
        # intermediate form: the tier rule alone reads `Some Topic Manager` as
        # `Some`, which matches no page.
        candidates = fb.manager_name_candidates("Some Topic Manager")
        self.assertIn("Some Topic", candidates)
        self.assertIn("Some", candidates)

    def test_plain_name_is_unchanged(self):
        self.assertEqual(fb.manager_name_candidates("Some Subject"), ["Some Subject"])


class TestManagerSubject(unittest.TestCase):
    """The two sources, in order — and the one signal that is banned."""

    def test_source_one_resolves_through_the_loop_record(self):
        """A name that matches no page still resolves when the loop's slug does."""
        self.assertEqual(
            fb.manager_subject("Manager-Layer", _group_index(), {"topic--manager-layer"}),
            ("topic", "Manager Layer"),
        )

    def test_source_two_matches_the_name_exactly_and_case_insensitively(self):
        self.assertEqual(
            fb.manager_subject("manager layer", _group_index(), set()),
            ("topic", "Manager Layer"),
        )

    def test_source_two_allows_a_manager_suffix(self):
        self.assertEqual(
            fb.manager_subject("Manager Layer Manager", _group_index(), set()),
            ("topic", "Manager Layer"),
        )

    def test_an_unresolvable_manager_answers_none_rather_than_guessing(self):
        self.assertIsNone(fb.manager_subject("Sample Agent", _group_index(), set()))


class TestTree(unittest.TestCase):
    """The drawn tree: every session row exactly once, under the right glyph."""

    def setUp(self):
        self.grouping, self.rows = _group_rows()
        self.tree, self.ordered, self.sids = fb.build_tree(self.rows, self.grouping)

    def cell(self, sid):
        """The Session cell drawn for one session, whatever its depth."""
        label = next(x["label"] for x in self.rows if x["session_id"] == sid)
        return next(r[0] for r in self.tree if label in r[0])

    def test_the_tree_carries_every_session_row_exactly_once(self):
        self.assertEqual(sorted(self.ordered), sorted(GROUP_REGISTRY))
        self.assertEqual(len(self.ordered), len(set(self.ordered)))

    def test_a_group_header_is_not_a_session_row(self):
        """`Unmanaged` names a group; counting it as a session would make the
        coverage assertion fail on a correct board."""
        self.assertIn(["Unmanaged", "", "", "", ""], self.tree)
        self.assertEqual(len(self.tree), len(GROUP_REGISTRY) + 1)
        self.assertNotIn("Unmanaged", self.ordered)

    def test_the_root_is_flush_and_its_children_branch(self):
        self.assertEqual(self.tree[0][0], "Fleet Manager")
        self.assertTrue(self.tree[1][0].startswith("├ "), self.tree[1][0])

    def test_a_grandchild_carries_its_parents_continuation_bar(self):
        cell = self.cell(_sid(8))
        self.assertTrue(cell.startswith("│   └ "), cell)

    def test_the_last_child_uses_the_closing_glyph(self):
        cell = self.cell(_sid(5))
        self.assertTrue(cell.startswith("└ "), cell)

    def test_a_manager_row_carries_its_subject_kind(self):
        self.assertTrue(self.cell(_sid(2)).endswith(" (topic)"), self.cell(_sid(2)))

    def test_the_tree_control_can_fail(self):
        """The positive control. A row that is built but never drawn is the same
        silent drop `coverage_errors()` guards one step earlier."""
        ids = [r["session_id"] for r in self.rows]
        self.assertTrue(fb.tree_errors(self.ordered[:-1], ids), "a missing row must fail")
        self.assertTrue(fb.tree_errors(self.ordered + [self.ordered[0]], ids), "a duplicate must fail")
        self.assertTrue(fb.tree_errors(self.ordered + [_sid(1)], ids), "an unbacked row must fail")
        self.assertEqual(fb.tree_errors(self.ordered, ids), [])

    def test_every_row_fits_the_box_table_contract(self):
        for row in self.tree:
            self.assertEqual(len(row), len(fb.HEADER))

    def test_the_rendered_box_never_wraps(self):
        """SC1's no-wrap clause. The tree's glyphs and the `(topic)` suffix are
        truncated by the renderer, so the cell — not the row — is where the budget
        is spent, and only a rendered box can prove it."""
        doc = {"header": fb.HEADER, "rows": self.tree, "widths": fb.WIDTHS}
        for line in bt.render(doc, link=False).splitlines():
            self.assertLessEqual(bt.dwidth(line), 119, line)


class TestVaultParsing(unittest.TestCase):
    """The two parsers whose false positives were measured, not imagined."""

    def test_frontmatter_links_reads_a_list(self):
        fm = "goals:\n    - '[[Goal One]]'\n    - '[[Goal Two]]'\nstatus: in_progress\n"
        self.assertEqual(fb.frontmatter_links(fm, "goals"), ["Goal One", "Goal Two"])

    def test_frontmatter_links_treats_an_empty_list_as_no_link(self):
        """`goals: []` is the explicit "serves no goal" stamp, not a missing key."""
        self.assertEqual(fb.frontmatter_links("goals: []\nstatus: in_progress\n", "goals"), [])

    def test_frontmatter_links_stops_at_the_next_key(self):
        fm = "goals:\n    - '[[Goal One]]'\nthemes:\n    - '[[Theme]]'\n"
        self.assertEqual(fb.frontmatter_links(fm, "goals"), ["Goal One"])

    def test_frontmatter_links_unescapes_a_yaml_single_quoted_apostrophe(self):
        """A `goals:` entry under an apostrophe-named goal is stored YAML-escaped.

        `- '[[The controller''s cost fix]]'` is one scalar whose apostrophe YAML
        doubles. Returning it still doubled matches no goal page, and "no page" is
        the resolver's fall-through direction — measured 2026-12-08, every task
        under such a goal was mis-tiered to the fleet manager, which cannot answer
        a headless park. The control line pins the no-op half: a name carrying no
        `''` is returned unchanged.
        """
        fm = (
            "goals:\n"
            "    - '[[The attention-controller''s Cost Fix Stays Fixed]]'\n"
            "    - '[[Goal Without An Apostrophe]]'\n"
            "status: in_progress\n"
        )
        self.assertEqual(
            fb.frontmatter_links(fm, "goals"),
            ["The attention-controller's Cost Fix Stays Fixed", "Goal Without An Apostrophe"],
        )

    def test_goals_section_ignores_a_prose_mention(self):
        """The measured false positive: a note recording that a goal was REMOVED
        from the list names it, and reading whole lines claimed it as a member."""
        text = (
            "## Goals\n\n"
            "- [[Goal One]] — a real member\n\n"
            "⚠️ **Scope narrowed.** [[Goal Two]] was removed from this list.\n\n"
            "## Boundaries\n"
            "- [[Goal Three]]\n"
        )
        self.assertEqual(fb._goals_section_links(text), ["Goal One"])

    def test_goals_section_takes_one_link_per_entry(self):
        """An entry is `- [[Goal]] — annotation linking [[Other]]`; the entry
        admits one member and the rest is provenance."""
        text = "## Goals\n\n- [[Goal One]] — added 2026-09-20, resolving [[Something Else]]\n"
        self.assertEqual(fb._goals_section_links(text), ["Goal One"])

    def test_goals_section_stops_at_the_next_heading(self):
        text = "## Goals\n- [[Goal One]]\n\n## Boundaries\n- [[Goal Two]]\n"
        self.assertEqual(fb._goals_section_links(text), ["Goal One"])

    def test_goals_of_reads_a_frontmatter_past_the_head_cap(self):
        """A task whose frontmatter outgrows `TASK_HEAD` still resolves its `goals:`.

        Measured 2026-12-09: 134 of the private-personal vault's 15,122 task files
        have their closing `---` past `TASK_HEAD` (2048 bytes) because every resume
        appends a `metrics_sessions` entry. `frontmatter()` found no closing
        delimiter in the truncated head and returned `''`, so `goals_of` answered
        `[]` and the tier resolver fell through to the fleet manager — which cannot
        release a headless park. The control half is the short frontmatter: it must
        keep resolving, so the widening reads further only when the block does not
        close inside the head.
        """
        goal = "Every Flagged Row Is Running, Waiting or Named Broken"
        task = "A Task Whose Frontmatter Grew Past The Cap"
        sessions = "".join(
            "    - session_id: %08d-0000-0000-0000-000000000000\n"
            "      started_at: \"2026-12-09T00:%02d:00+01:00\"\n" % (i, i)
            for i in range(40)
        )
        fm = (
            "---\n"
            "page_type: task\n"
            "goals:\n"
            "    - '[[%s]]'\n"
            "metrics_sessions:\n" % goal
            + sessions
            + "status: in_progress\n"
            "---\n\nbody\n"
        )
        self.assertGreater(len(fm), fb.TASK_HEAD, "fixture must exceed the head cap")
        with tempfile.TemporaryDirectory() as root:
            os.makedirs(os.path.join(root, "24 Goals"))
            os.makedirs(os.path.join(root, "25 Tasks"))
            Path(root, "24 Goals", goal + ".md").write_text(
                "---\npage_type: goal\n---\n", encoding="utf-8")
            Path(root, "25 Tasks", task + ".md").write_text(fm, encoding="utf-8")
            index = fb.vault_index([root])
            self.assertEqual(index.goals_of(task), [goal])


class TestGateAttribution(unittest.TestCase):
    """Each `needs-input` row must name ITS OWN pane or its own reason.

    Measured 2026-09-23: every `needs-input` detail read the same literal
    `"waiting on an open gate"`, 4 of 4 rows, so `/supervisor:fleet-verify`
    check 4 could not tie a bucket to a pane and reported UNKNOWN — which is
    exactly the shape that hid a real bucket/pane mismatch. A string identical
    across rows attributes nothing.
    """

    def gate(self, sid, pane, kind="permission"):
        return {"session_id": sid, "pane": pane, "kind": kind}

    def test_each_gated_session_carries_its_own_pane(self):
        panes = fb.gate_attribution(
            [self.gate(_sid(3), 1039), self.gate(_sid(6), 1040, "question")],
            {_sid(3), _sid(6)},
        )
        self.assertEqual(panes[_sid(3)], "pane 1039 — open permission gate")
        self.assertEqual(panes[_sid(6)], "pane 1040 — open question gate")

    def test_only_gated_sessions_are_attributed(self):
        """A record for a session outside `gate_ids` (answered, parked, reapable)
        is not an open gate and must not lend its pane to the detail."""
        panes = fb.gate_attribution([self.gate(_sid(2), 1041)], {_sid(3)})
        self.assertNotIn(_sid(2), panes)

    def test_an_idle_record_lends_nothing_to_a_gated_session(self):
        """Measured live 2026-09-25: a gated session also holds its `idle` record,
        and the first cut rendered `open idle, question gates`. `idle` is not a
        gate kind — it names neither the gate nor, reliably, its pane."""
        panes = fb.gate_attribution(
            [self.gate(_sid(3), 1737, "idle"), self.gate(_sid(3), 1737, "question")],
            {_sid(3)},
        )
        self.assertEqual(panes[_sid(3)], "pane 1737 — open question gate")

    def test_several_gates_on_one_session_list_every_pane(self):
        panes = fb.gate_attribution(
            [self.gate(_sid(3), 1040), self.gate(_sid(3), 1039, "question")],
            {_sid(3)},
        )
        self.assertEqual(panes[_sid(3)], "panes 1039, 1040 — open permission, question gates")

    def test_rows_carry_distinct_attribution(self):
        attribution = {_sid(3): "pane 1039 — open permission gate",
                       _sid(6): "pane 1040 — open question gate"}
        _, details = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES,
                                   gate_attribution=attribution)
        self.assertEqual(details[_sid(3)], attribution[_sid(3)])
        self.assertEqual(details[_sid(6)], attribution[_sid(6)])
        self.assertEqual(len(set(details.values())), len(details),
                         "a detail repeated across rows attributes nothing")

    def test_unattributed_gate_names_its_own_reason_not_a_stub(self):
        """A gate id with no attribution is a real, reportable situation — say
        which one, never fall back to one sentence shared by every row."""
        _, details = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES,
                                   gate_attribution={_sid(6): "pane 1040 — open question gate"})
        self.assertIn(_sid(3), details)
        self.assertIn("no pane", details[_sid(3)])
        self.assertIn(_sid(3)[:8], details[_sid(3)])
        self.assertNotEqual(details[_sid(3)], "waiting on an open gate")

    def test_attribution_parses_with_the_feeds_own_pane_pattern(self):
        """Check 4 joins a detail to a pane; the id must be readable by the same
        pattern `who-needs-me.py` uses for pane references."""
        panes = fb.gate_attribution([self.gate(_sid(3), 1039)], {_sid(3)})
        m = fb.wnm._PANE_REF.search(panes[_sid(3)])
        self.assertIsNotNone(m)
        self.assertEqual(m.group(1), "1039")


class TestUnblocks(unittest.TestCase):
    """The `Unblocks` column: four values, first match wins, total by construction.

    The failure this guards is a classifier that looks right on the common case
    and mislabels the sparse ones. `working` is the default, so a stub returning
    it for every row passes any "does it render" test — these fixtures pin the
    three non-default classes, their precedence, and every qualifier that can
    silently collapse them back into the default.
    """

    def meta(self, status="in_progress", phase="execution", open_boxes=1, defer_date=""):
        return {"title": "T", "path": "/x/T.md", "status": status, "phase": phase,
                "open_boxes": open_boxes, "defer_date": defer_date}

    def test_a_rendered_panel_is_operator_keystroke(self):
        self.assertEqual(fb.unblocks_for(_sid(1), 5.0, self.meta(), {_sid(1)}),
                         fb.UNBLOCKS_OPERATOR)

    def test_a_completed_task_is_reap_close(self):
        self.assertEqual(fb.unblocks_for(_sid(1), 5.0, self.meta(status="completed"), set()),
                         fb.UNBLOCKS_REAP)

    def test_an_idle_execution_task_with_an_open_box_is_nudge(self):
        self.assertEqual(fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS, self.meta(), set()),
                         fb.UNBLOCKS_NUDGE)

    def test_the_threshold_is_inclusive_at_the_boundary(self):
        """The criterion is *at or above*, so the comparison is `>=`. An
        off-by-one here is invisible on a live fleet where nothing sits exactly
        on the line, which is exactly why it needs a constructed case."""
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS - 0.001, self.meta(), set()),
            fb.UNBLOCKS_WORKING)

    def test_a_recent_session_is_working(self):
        self.assertEqual(fb.unblocks_for(_sid(1), 5.0, self.meta(), set()),
                         fb.UNBLOCKS_WORKING)

    def test_no_transcript_counts_as_past_the_threshold(self):
        """`session_transcript_age()` returns `inf` for a session with no
        transcript — "nothing has been written", the maximal inactive reading,
        not an unknown. Coercing it to `working` would hide the stalest rows."""
        self.assertEqual(fb.unblocks_for(_sid(1), float("inf"), self.meta(), set()),
                         fb.UNBLOCKS_NUDGE)

    def test_a_task_outside_execution_is_working(self):
        for phase in ("planning", "ai_review", "human_review", "done", ""):
            with self.subTest(phase=phase):
                self.assertEqual(
                    fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS, self.meta(phase=phase), set()),
                    fb.UNBLOCKS_WORKING)

    def test_no_open_box_is_working(self):
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS, self.meta(open_boxes=0), set()),
            fb.UNBLOCKS_WORKING)

    def test_no_stamped_task_is_working_not_nudge(self):
        """Deliberate default: a session with no task cannot be shown to be idle,
        and a guessed nudge is worse than an honest default."""
        self.assertEqual(fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS, None, set()),
                         fb.UNBLOCKS_WORKING)

    def test_operator_keystroke_outranks_reap_close(self):
        """A session that both finished its task and ended on a closer is the
        operator's to clear first — closing it would discard the closer."""
        self.assertEqual(
            fb.unblocks_for(_sid(1), 5.0, self.meta(status="completed"), {_sid(1)}),
            fb.UNBLOCKS_OPERATOR)

    # --- `defer_date`: the second inactive-by-design shape --------------------

    def test_a_future_defer_date_is_working_not_nudge(self):
        """A row parked on the clock is not idle. `declared_wait` cannot see a
        `defer_date` — it reads the closer's `⏰ Ends:` slot — so before this
        rule a deferred row reached the nudge test and passed it."""
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS,
                            self.meta(defer_date="2999-01-01T00:00:00+01:00"), set()),
            fb.UNBLOCKS_WORKING)

    def test_a_past_defer_date_is_nudge_again(self):
        """The defer parks the row, it does not mute it. Once the date passes the
        ordinary rule applies again — otherwise a stale `defer_date` would
        silence a genuinely stalled row forever."""
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS,
                            self.meta(defer_date="2000-01-01T00:00:00+01:00"), set()),
            fb.UNBLOCKS_NUDGE)

    def test_no_defer_date_is_nudge(self):
        """The control: the fix must not disarm `nudge` for the population it is
        not about."""
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS, self.meta(), set()),
            fb.UNBLOCKS_NUDGE)

    def test_a_bare_date_defer_is_working_until_local_midnight(self):
        """A day-granular defer means start-of-local-day, so the row is parked
        the day BEFORE the date and due ON it — the semantics `defer-date.py`
        exists to pin, and the one the `[:10]` slices it replaced got wrong."""
        now = "2026-11-10T12:00:00+01:00"
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS,
                            self.meta(defer_date="2026-11-11"), set(), now=now),
            fb.UNBLOCKS_WORKING)
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS,
                            self.meta(defer_date="2026-11-10"), set(), now=now),
            fb.UNBLOCKS_NUDGE)

    def test_an_invalid_defer_date_falls_through_to_nudge(self):
        """A typo must not park a row forever: an unreadable value is treated as
        no defer, and `build_rows` reports it in `details` so the vault value
        gets corrected rather than silently ignored."""
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS, self.meta(defer_date="2026-11-2"), set()),
            fb.UNBLOCKS_NUDGE)

    def test_a_deferred_row_still_yields_to_operator_and_reap(self):
        """The defer is a nudge suppressor, not a top-priority class: a keystroke
        is the operator's to press and a finished task wants closing, whatever
        the defer says."""
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS,
                            self.meta(defer_date="2999-01-01"), {_sid(1)}),
            fb.UNBLOCKS_OPERATOR)
        self.assertEqual(
            fb.unblocks_for(_sid(1), fb.NUDGE_SECONDS,
                            self.meta(status="completed", defer_date="2999-01-01"), set()),
            fb.UNBLOCKS_REAP)

    def test_every_row_carries_a_value_from_the_fixed_set(self):
        rows, _ = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES)
        self.assertTrue(rows)
        for r in rows:
            self.assertIn(r["unblocks"], fb.UNBLOCKS_VALUES)


class TestTaskIndexDeferDate(unittest.TestCase):
    """`build_task_index` must carry `defer_date` through to the board.

    The change spans two files and this is the half that fails quietly: the
    classification lives in `fleet-board.py`, the field it reads is built here.
    A rule with no field to read looks exactly like a rule that works, because
    `working` is also the default.
    """

    def _index_for(self, frontmatter_extra=""):
        with tempfile.TemporaryDirectory() as root:
            tasks = Path(root) / "v" / "25 Tasks"
            tasks.mkdir(parents=True)
            (tasks / "T.md").write_text(
                "---\n"
                f"claude_session_id: {_sid(9)}\n"
                "status: in_progress\n"
                "phase: execution\n"
                f"{frontmatter_extra}"
                "---\n\n- [ ] open\n",
                encoding="utf-8",
            )
            saved = os.environ.get("OBSIDIAN_DIR")
            os.environ["OBSIDIAN_DIR"] = root
            try:
                return fb.fs.build_task_index()[1]
            finally:
                if saved is None:
                    os.environ.pop("OBSIDIAN_DIR", None)
                else:
                    os.environ["OBSIDIAN_DIR"] = saved

    def test_a_quoted_defer_date_is_carried_unquoted(self):
        meta = self._index_for('defer_date: "2026-11-11T07:00:00+01:00"\n')
        self.assertEqual(meta[_sid(9)]["defer_date"], "2026-11-11T07:00:00+01:00")

    def test_a_bare_defer_date_is_carried_verbatim(self):
        meta = self._index_for("defer_date: 2026-11-11\n")
        self.assertEqual(meta[_sid(9)]["defer_date"], "2026-11-11")

    def test_a_task_without_a_defer_date_carries_an_empty_string(self):
        """Empty, never absent: every row then has the same shape, and
        `_defer_reading` answers `none` for it rather than raising a KeyError."""
        meta = self._index_for()
        self.assertEqual(meta[_sid(9)]["defer_date"], "")

    def test_a_gated_row_keeps_its_pane_detail(self):
        """The two sets overlap — a session holding an open gate has also ended
        its turn — so a `needs-input` row can be `operator-keystroke` too. The
        gate detail carries the pane the blocked-by-you list jumps to; letting
        the closer text overwrite it trades an actionable link for a
        restatement of the cell."""
        rows, details = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES,
                                      panel_ids={_sid(3)},  # _sid(3) is GATED
                                      gate_attribution={_sid(3): "pane 1039 — open gate"})
        self.assertEqual([r for r in rows if r["session_id"] == _sid(3)][0]["unblocks"],
                         fb.UNBLOCKS_OPERATOR)
        self.assertEqual(details[_sid(3)], "pane 1039 — open gate")

    def test_the_pending_closer_rides_the_detail_line_not_the_cell(self):
        """`operator-keystroke` is 18 characters — the whole column — so the
        pending text cannot sit beside it. A row without the text is still
        classified, and says why it carries none."""
        rows, details = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, AGES,
                                      panel_ids={_sid(1)})
        self.assertEqual([r for r in rows if r["session_id"] == _sid(1)][0]["unblocks"],
                         fb.UNBLOCKS_OPERATOR)
        self.assertIn("keystroke", details[_sid(1)])


class TestColumnBudget(unittest.TestCase):
    """The box is rendered against the operator's terminal width, so the widths
    ARE the budget. A sixth column landed at 132 once already; this asserts the
    sum rather than trusting the comment above `HEADER` to stay true."""

    def test_the_box_fits_the_operator_terminal(self):
        n = len(fb.HEADER)
        self.assertEqual(n, len(fb.WIDTHS))
        self.assertEqual(sum(fb.WIDTHS) + 3 * n + 1, 119)

    def test_the_renamed_inactive_header_fits_its_column(self):
        self.assertIn("Inactive", fb.HEADER)
        self.assertLessEqual(len("Inactive"), fb.WIDTHS[fb.HEADER.index("Inactive")])

    def test_every_unblocks_value_fits_its_column(self):
        w = fb.WIDTHS[fb.HEADER.index("Unblocks")]
        for v in fb.UNBLOCKS_VALUES:
            self.assertLessEqual(len(v), w, f"{v} does not fit width {w}")

    def test_project_is_gone_and_paid_for_the_new_column(self):
        self.assertNotIn("Project", fb.HEADER)


class TestSiblingOrder(unittest.TestCase):
    """Within a sibling group: managers lead, and each role run is
    longest-inactive first — read from raw seconds, never the rendered cell."""

    def row(self, sid, role, age):
        return {"session_id": sid, "bucket": "idle", "label": sid, "role": role,
                "parent": None, "age": age, "unblocks": fb.UNBLOCKS_WORKING,
                "cells": [sid, "", "", "", ""]}

    def ordered(self, rows):
        g = fb.Grouping(None,
                        {r["session_id"]: r["role"] for r in rows},
                        {r["session_id"]: r["parent"] for r in rows}, {})
        _, order, _ = fb.build_tree(rows, g)
        return order

    def test_ages_descend_within_a_role_run(self):
        rows = [self.row("a", fb.ROLE_WORKER, 10.0),
                self.row("b", fb.ROLE_WORKER, 300.0),
                self.row("c", fb.ROLE_WORKER, 60.0)]
        self.assertEqual(self.ordered(rows), ["b", "c", "a"])

    def test_managers_lead_their_group_regardless_of_age(self):
        """The pre-existing hoist, kept deliberately: it is what makes the tree's
        role read at a glance, and it is why the ordering claim is scoped to a
        role run rather than to the whole group."""
        rows = [self.row("w", fb.ROLE_WORKER, 3000.0),
                self.row("m", fb.ROLE_MANAGER, 1.0)]
        self.assertEqual(self.ordered(rows), ["m", "w"])

    def test_a_missing_age_sorts_last_and_an_absent_transcript_first(self):
        """`inf` is the stalest reading there is and leads; a missing age is
        unknown and trails. They must not tie — "nothing was ever written" and
        "we could not read it" are different facts."""
        rows = [self.row("unknown", fb.ROLE_WORKER, None),
                self.row("never", fb.ROLE_WORKER, float("inf")),
                self.row("fresh", fb.ROLE_WORKER, 5.0)]
        self.assertEqual(self.ordered(rows), ["never", "fresh", "unknown"])

    def test_the_sort_reads_seconds_not_the_rendered_cell(self):
        """`20h ago` and `3h59m ago` do not sort the way their durations do, so
        a key built from the formatted string would order these two backwards."""
        rows = [self.row("twenty-hours", fb.ROLE_WORKER, 20 * 3600),
                self.row("three-fifty-nine", fb.ROLE_WORKER, 3 * 3600 + 59 * 60)]
        self.assertEqual(self.ordered(rows), ["twenty-hours", "three-fifty-nine"])


class TestHasTaskFile(unittest.TestCase):
    """Rule 4's predicate — a session's registry name against the task filenames.

    ⚠️ **The measured failure this pins.** A registry name carries a `⚙ ` marker and is
    a *truncated* form of a long task title, so an exact test misses it. Measured live
    2026-10-07: `fleet-sweep-reader Misresolves Sibling-Vault Tasks` rendered under
    `Unmanaged` with no vault task, though it owns
    `fleet-sweep-reader Misresolves Sibling-Vault Tasks and Its Header Counts Do Not Sum`.
    The row was not dropped — it was classified wrong, which is the silent direction.

    The two guards matter as much as the match: a prefix is a guess, and this predicate
    feeds a classification, so a confident wrong answer is worse than the unmanaged row
    it replaces.
    """

    LONG = ("A Renamed Task's Session Becomes Unaddressable, Because the Registry Name "
            "Is Write-Once and the Title Is Not")

    def index(self, *titles):
        return fb.VaultIndex(task_titles=list(titles))

    def test_an_exact_title_matches(self):
        self.assertTrue(self.index("Some Task").has_task_file("Some Task"))

    def test_case_does_not_matter(self):
        self.assertTrue(self.index("Some Task").has_task_file("some task"))

    def test_the_glyph_decoration_is_stripped(self):
        """`⚙ ` is the marker a task title never carries."""
        self.assertTrue(self.index("Some Task").has_task_file("⚙ Some Task"))

    def test_a_truncated_name_matches_its_full_title(self):
        """The measured case: the registry holds the title cut short."""
        self.assertTrue(self.index(self.LONG).has_task_file(
            "⚙ A Renamed Task's Session Becomes Unaddressable"))

    def test_an_ambiguous_prefix_is_not_a_match(self):
        """Guard 1 — two titles under one prefix is a guess with no single answer,
        so the row stays unmanaged rather than picking one."""
        idx = self.index("Shared Prefix That Is Long Enough One",
                         "Shared Prefix That Is Long Enough Two")
        self.assertFalse(idx.has_task_file("Shared Prefix That Is Long Enough"))

    def test_a_short_name_that_opens_a_title_is_not_a_match(self):
        """Guard 2 — a role name is not a truncation, however the title reads."""
        self.assertFalse(self.index("boss of nothing in particular").has_task_file("boss"))

    def test_a_name_matching_no_title_is_not_a_match(self):
        self.assertFalse(self.index("Some Task").has_task_file("Fleet Manager"))

    def test_an_empty_or_missing_name_is_not_a_match(self):
        idx = self.index("Some Task")
        for bad in ("", "   ", None, "⚙ "):
            with self.subTest(name=bad):
                self.assertFalse(idx.has_task_file(bad))

    def test_the_normalizer_strips_the_marker_and_collapses_space(self):
        self.assertEqual(fb._norm_session_name("⚙ Some Task"), "some task")
        self.assertEqual(fb._norm_session_name("⚙ "), "")
        self.assertEqual(fb._norm_session_name(None), "")


class TestNameTitleMismatch(unittest.TestCase):
    """SC3's discrimination — a drifted name is a MISMATCH, never an absent worker.

    ⚠️ **Both halves are measured.** A live session held the registry name
    `⚙ A Renamed Task's Session Becomes Unaddressable` against a 108-character title, and
    `fleet-sweep-reader Misresolves Sibling-Vault Tasks` rendered under `Unmanaged` with no
    vault task while it owned one. Same failure: a name that no longer names the row,
    rendered as a session that has no row at all.

    The negative half is asserted as hard as the positive one — an id resolving to no task
    is a genuinely different fact, and collapsing it into `mismatch` would rebuild the
    defect from the other side.
    """

    LONG = ("A Renamed Task's Session Becomes Unaddressable, Because the Registry Name "
            "Is Write-Once and the Title Is Not")

    def mismatch(self, registry, task_titles):
        return fb.name_title_mismatches(registry, task_titles)

    DRIFTED = "⚙ Sentry Dropped by Filters Not Quota"
    DRIFTED_TITLE = "The Zero-Events Detector Reports an Outage While Sentry Still Stores Events"

    def test_a_truncated_name_is_NOT_a_mismatch(self):
        """⚠️ **The regression the bot review's CRITICAL named.** A truncated registry name
        is the *normal healthy shape* after this change — the board classifies it as
        managed. Reporting it as drift made `--mismatches` call every long-titled,
        correctly managed session a mismatch. ⚠️ The earlier revision **pinned** this as a
        mismatch, which is why CI did not surface it."""
        held = "⚙ A Renamed Task's Session Becomes Unaddressable"
        self.assertEqual(self.mismatch({_sid(1): {"name": held}}, {_sid(1): [self.LONG]}), [])

    def test_a_drifted_name_is_reported_with_the_row_it_resolves_to(self):
        """A genuinely renamed task: the held name is not a prefix of the title, so it
        names nothing under either tier — the case this mode exists for."""
        self.assertEqual(
            self.mismatch({_sid(1): {"name": self.DRIFTED}}, {_sid(1): [self.DRIFTED_TITLE]}),
            [(_sid(1), self.DRIFTED, [self.DRIFTED_TITLE])])

    def test_a_matching_name_is_not_a_mismatch(self):
        self.assertEqual(
            self.mismatch({_sid(1): {"name": "Some Task"}}, {_sid(1): ["Some Task"]}), [])

    def test_a_session_with_no_row_is_absent_not_a_mismatch(self):
        """The other half of the discrimination — reporting this here would re-create the
        defect, calling an unowned session a drifted one."""
        self.assertEqual(self.mismatch({_sid(1): {"name": "Fleet Manager"}}, {}), [])

    def test_a_nameless_row_is_not_a_mismatch(self):
        """A heartbeat-only row carries `name: ""` — nothing is held, so nothing drifted."""
        self.assertEqual(self.mismatch({_sid(1): {"name": ""}}, {_sid(1): ["Some Task"]}), [])

    def test_a_name_matching_ANOTHER_task_is_still_a_mismatch(self):
        """⚠️ **The scoping that matters, and the bot review caught its absence.** The
        weaker test — "names no task anywhere in the vault" — silently skips a session
        that stamps task X while holding task Y's exact title. That is the same drift
        class this mode exists to surface, so the comparison is against the session's own
        titles and nothing else."""
        held = "Some Other Task"
        self.assertEqual(
            self.mismatch({_sid(1): {"name": held}}, {_sid(1): [self.LONG]}),
            [(_sid(1), held, [self.LONG])])

    def test_the_report_is_sorted_and_deduplicated(self):
        got = self.mismatch({_sid(2): {"name": self.DRIFTED}, _sid(1): {"name": self.DRIFTED}},
                            {_sid(2): [self.DRIFTED_TITLE],
                             _sid(1): [self.DRIFTED_TITLE, self.DRIFTED_TITLE]})
        self.assertEqual([row[0] for row in got], [_sid(1), _sid(2)])
        self.assertEqual(got[0][2], [self.DRIFTED_TITLE])


class TestDeclaredWait(unittest.TestCase):
    """`⏰ Ends:` suppresses `nudge` — and nothing else.

    The `nudge` value is the live half of the false-stall defect: a worker whose turn
    ended inside a `run_in_background` watcher is inactive *by design*, and transcript
    age cannot tell it apart from one that has genuinely stalled. The declaration can,
    so the value is suppressed. The three controls below pin that the suppression is
    narrow — an unrelated session, a finished task and an operator keystroke all keep
    their own value, so a build that suppressed `nudge` for everyone would fail here.
    """

    IDLE = fb.NUDGE_SECONDS + 60
    META = {"status": "in_progress", "phase": "execution", "open_boxes": 2}

    def unblocks(self, declared=frozenset(), panels=frozenset(), meta=None):
        return fb.unblocks_for(_sid(1), self.IDLE, self.META if meta is None else meta,
                               panels, declared_wait=declared)

    def test_a_stale_execution_row_is_nudged(self):
        self.assertEqual(self.unblocks(), fb.UNBLOCKS_NUDGE)

    def test_a_declared_wait_is_not_nudged(self):
        self.assertEqual(self.unblocks(declared={_sid(1)}), fb.UNBLOCKS_WORKING)

    def test_a_declaration_on_another_session_suppresses_nothing(self):
        self.assertEqual(self.unblocks(declared={_sid(2)}), fb.UNBLOCKS_NUDGE)

    def test_a_finished_task_is_still_reaped(self):
        meta = dict(self.META, status="completed")
        self.assertEqual(self.unblocks(declared={_sid(1)}, meta=meta), fb.UNBLOCKS_REAP)

    def test_an_operator_keystroke_still_surfaces(self):
        self.assertEqual(self.unblocks(declared={_sid(1)}, panels={_sid(1)}),
                         fb.UNBLOCKS_OPERATOR)

    def test_the_default_is_empty_so_callers_are_not_broken(self):
        self.assertEqual(fb.unblocks_for(_sid(1), self.IDLE, self.META, frozenset()),
                         fb.UNBLOCKS_NUDGE)

class TestSessionTaskTitle(unittest.TestCase):
    """A `sessions` entry names the task its row resolved to, or says why it has none.

    `build_rows` renders the resolved title into `cells[2]`, but the `sessions`
    projection used to drop it. A consumer reading the documented structure then
    got a registry label and nothing to match it against, so a row whose label
    differs from its task title read as an unresolvable session — which is what
    happened to `77f7ff67` on 2026-10-20. The fixtures make both halves
    observable: a resolved title must reach the entry, and each distinct absence
    must carry its own wording rather than one shared sentence.
    """

    def _by_sid(self):
        return {s["session_id"]: s for s in fb.build_sessions(_group_rows()[1])}

    def test_a_worker_row_carries_its_resolved_task_title(self):
        entry = self._by_sid()[_sid(3)]
        self.assertEqual(entry["task_title"], "Some Task")
        self.assertIsNone(entry["task_title_reason"], "a resolved row needs no reason")

    def test_a_manager_row_carries_its_own_reason(self):
        entry = self._by_sid()[_sid(9)]
        self.assertIsNone(entry["task_title"], "a manager manages a page, not a task")
        self.assertEqual(entry["task_title_reason"], fb.TASK_TITLE_NO_MANAGER)

    def test_an_unmanaged_row_carries_a_different_reason(self):
        entry = self._by_sid()[_sid(5)]
        self.assertIsNone(entry["task_title"])
        self.assertEqual(entry["task_title_reason"], fb.TASK_TITLE_NO_TASK_FILE)

    def test_every_absence_has_its_own_wording(self):
        reasons = {fb.TASK_TITLE_NO_MANAGER, fb.TASK_TITLE_NO_TASK_FILE,
                   fb.TASK_TITLE_NO_BINDING}
        self.assertEqual(len(reasons), 3, "one wording per distinct absence, never shared")


class _EmptyIndex:
    """A `VaultIndex` with no pages — enough for `build_grouping` to run offline.

    `build_grouping` and `manager_subject` reach for `.topics`, `.goals`,
    `.subject()`, `.has_task_file()`, `.goals_of()` and `.managed_by_of()`; every
    one of them answers empty here, so the grouping classifies the fixture rows and
    touches no vault.
    """

    topics = {}
    goals = {}

    def subject(self, name):
        return None

    def has_task_file(self, name):
        return False

    def goals_of(self, title):
        return ()

    def managed_by_of(self, title):
        return None


class TestExitRecordRelay(unittest.TestCase):
    """The board↔coverage wiring — the three things a refactor breaks silently.

    `fleet-board.py` relays `exit-record-coverage`'s answer in three places: the
    `--json` document, the default `{header, rows, widths}` render (where it must
    NOT appear), and stderr. Until this class nothing drove `main()` at all, so
    dropping the doc key, widening the render whitelist, or deleting the stderr
    relay left every other test green. Each test below pins one of them by name.

    `erc.live_coverage` and the registry are stubbed; the remaining live reads are
    stubbed too, because `main()` reads them before it ever reaches the coverage
    call and a test that left them live would be neither hermetic nor fast.
    """

    SID = _sid(1)
    #: The pane map `collect_signals()` now RETURNS — the object the coverage call must
    #: reuse rather than re-reading `wezterm cli list` for.
    PANE_MAP = {"7": {"title": "✳ Fleet Manager"}}
    LINE = ("⚠️ UNRECORDED: Fleet Manager — pane 7, session aaaabbbb runs without the "
            "exit recorder (no live `kind=spawn` line); its death would leave no record")
    UNKNOWN = "⚠️ UNRECORDED unknown: 1 manager pane(s) unresolvable from `wezterm cli list` — X Manager"

    def _result(self):
        return {
            "unrecorded": [{"session_id": self.SID, "name": "Fleet Manager",
                            "pane": "7", "line": self.LINE}],
            "unknown": [{"session_id": _sid(2), "name": "X Manager"}],
        }

    def _run(self, argv, result):
        """Drive `main()` with every live read stubbed. Returns (rc, stdout, stderr)."""
        registry = {self.SID: {"status": "idle", "name": "Fleet Manager", "cwd": CWD}}
        heartbeat = type("_LW", (), {
            "read_live": staticmethod(lambda directory: []),
            "heartbeat_dir": staticmethod(lambda: "/nonexistent/heartbeat"),
        })
        saved = {
            "registry_records": fb.registry_records,
            "collect_signals": fb.collect_signals,
            "transcript_fresh_ids": fb.transcript_fresh_ids,
            "vault_index": fb.vault_index,
            "colour_census": fb.colour_census,
            "loop_slugs": fb.loop_slugs,
            "_load": fb._load,
        }
        saved_age = fb.wnm.session_transcript_age
        saved_panes = fb.wnm.wezterm_panes
        saved_bti = fb.fs.build_task_index
        saved_live = fb.erc.live_coverage
        saved_argv = sys.argv
        try:
            fb.registry_records = lambda sessions_dir=None: registry
            fb.collect_signals = lambda stuck_min: (set(), set(), {}, self.PANE_MAP, set(), set())
            fb.transcript_fresh_ids = lambda window=None: set()
            fb.vault_index = lambda: _EmptyIndex()
            fb.colour_census = lambda: {}
            fb.loop_slugs = lambda state_dir=None: set()
            fb._load = lambda name, filename: heartbeat
            fb.wnm.session_transcript_age = lambda sid: 60
            # `main()` evaluates `wnm.wezterm_panes()` as an ARGUMENT at the coverage
            # call, so patching `live_coverage` alone would still spawn `wezterm`.
            # Counting the call is what the reuse assertion below observes.
            self.wezterm_calls = 0
            self.received_pane_map = None

            def _panes(timeout=None):
                self.wezterm_calls += 1
                return {}

            def _coverage(managers, pane_map):
                self.received_pane_map = pane_map
                return result

            fb.wnm.wezterm_panes = _panes
            fb.fs.build_task_index = lambda: ({}, {})
            fb.erc.live_coverage = _coverage
            sys.argv = ["fleet-board.py"] + argv
            out, err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                rc = fb.main()
        finally:
            for name, value in saved.items():
                setattr(fb, name, value)
            fb.wnm.session_transcript_age = saved_age
            fb.wnm.wezterm_panes = saved_panes
            fb.fs.build_task_index = saved_bti
            fb.erc.live_coverage = saved_live
            sys.argv = saved_argv
        return rc, out.getvalue(), err.getvalue()

    def test_exit_record_rides_the_json_document(self):
        """`--json` carries `exit_record`. Dropping the doc key fails this test and nothing else."""
        rc, out, _ = self._run(["--json"], self._result())
        self.assertEqual(rc, 0)
        doc = json.loads(out)
        self.assertIn("exit_record", doc)
        self.assertEqual([r["pane"] for r in doc["exit_record"]["unrecorded"]], ["7"])

    def test_exit_record_is_absent_from_the_default_render(self):
        """The default render is a whitelist, so `exit_record` must not leak into it.

        Widening the whitelist, or switching the board to dumping `doc` whole, fails
        this test and nothing else.
        """
        rc, out, _ = self._run([], self._result())
        self.assertEqual(rc, 0)
        doc = json.loads(out)
        self.assertNotIn("exit_record", doc)
        self.assertEqual(sorted(doc), ["header", "rows", "widths"])

    def test_the_coverage_call_reuses_the_pane_map_collect_signals_read(self):
        """One `wezterm cli list` per render, and the coverage check gets THAT map.

        `collect_signals()` reads the pane map already; re-reading it at the coverage
        call costs a second subprocess (up to its 5 s timeout) per render. Two
        assertions, because either half can regress alone: zero calls means no second
        read, and identity means the reused object is the one already read rather
        than a fresh `{}`.
        """
        self._run(["--json"], self._result())
        self.assertEqual(self.wezterm_calls, 0,
                         "a second `wezterm cli list` per render is the cost this reuse removes")
        self.assertIs(self.received_pane_map, self.PANE_MAP,
                      "the coverage check must receive the map collect_signals() already read")

    def test_exit_record_lines_reach_stderr(self):
        """The UNRECORDED and unknown lines are relayed to stderr.

        Deleting the relay fails this test and nothing else: the doc would still
        carry the key, so only this assertion notices that the operator's warning
        never printed.
        """
        _, out, err = self._run([], self._result())
        self.assertIn(self.LINE, err)
        self.assertIn(self.UNKNOWN, err)
        self.assertNotIn(self.LINE, out, "the operator's warning belongs on stderr, not the doc")


class TestBelowBoxActionLineOrder(unittest.TestCase):
    """The below-box action lines keep their position relative to the DRAWN rows.

    Three orderings are easy to confuse here, and only one is the drawn one:

    1. `list(details)` — insertion order, filled inside `build_rows()`'s
       `for sid, rec in registry.items()` loop. Says nothing about drawing.
    2. `build_rows()`'s flat `rows` — the bucket/label sort. **Not** what the board
       draws; a test pinned here passes while the drawn order changes.
    3. `build_tree()`'s `ordered` — the emission order, which re-sorts each sibling
       group by `(role != manager, _age_key, label)` and so diverges from the flat
       sort whenever ages differ.

    This asserts (3). The fixture's ages are set to 300 s and 5 s precisely so the
    flat and drawn orders disagree — with equal ages the test would pass against the
    wrong ordering and prove nothing. The golden carries a `None` for every row with
    no action line, so the *absence* of a line for the four ungated rows is pinned
    too, not silently filtered away.
    """

    GOLDEN = ["pane 1039 — open permission gate", "pane 1040 — open question gate",
              None, None, None, None]

    def test_action_lines_follow_the_drawn_row_order(self):
        attribution = {_sid(3): "pane 1039 — open permission gate",
                       _sid(6): "pane 1040 — open question gate"}
        ages = dict(AGES)
        ages[_sid(3)] = 300
        ages[_sid(6)] = 5
        rows, details = fb.build_rows(REGISTRY, GATES, STUCK, TITLES, ages,
                                      gate_attribution=attribution)
        _, ordered, _ = fb.build_tree(rows, fb.Grouping(None, {}, {}, {}))
        self.assertEqual([details.get(sid) for sid in ordered], self.GOLDEN)


class TestCollectSignalsPaneMap(unittest.TestCase):
    """`collect_signals()`'s fourth value is the pane MAP, never a bool.

    `TestExitRecordRelay` stubs `collect_signals`, so it cannot see this contract at
    all: reverting the return to `pmap is not None` leaves every relay test green,
    while `main()` hands a bool to `live_coverage`, whose `pane_map.items()` raises,
    is swallowed by the try/except, and silently degrades the check to all-unknown —
    a false "every manager is unresolvable" on every render. These two drive the real
    function over stubbed stores and pin the value and its `None` sentinel.
    """

    PANE_MAP = {"7": {"title": "✳ Fleet Manager"}}

    def _signals(self, pane_map):
        names = ("read_registry", "load", "quiet_session_ids", "wezterm_panes",
                 "reclassify_idle", "is_live", "is_open_gate", "rendered_panels")
        saved = {name: getattr(fb.wnm, name) for name in names}
        saved_wait = fb.declared_wait_ids
        try:
            fb.wnm.read_registry = lambda sessions_dir=None: {}
            fb.wnm.load = lambda kind: []
            fb.wnm.quiet_session_ids = lambda records, live_ids: set()
            fb.wnm.wezterm_panes = lambda timeout=None: pane_map
            fb.wnm.reclassify_idle = lambda record: record
            fb.wnm.is_live = lambda record, pmap, quiet: True
            fb.wnm.is_open_gate = lambda record, **kwargs: False
            fb.wnm.rendered_panels = lambda needs, **kwargs: []
            fb.declared_wait_ids = lambda state_dir=None: set()
            return fb.collect_signals(20)
        finally:
            for name, value in saved.items():
                setattr(fb.wnm, name, value)
            fb.declared_wait_ids = saved_wait

    def test_the_fourth_value_is_the_pane_map_itself(self):
        self.assertIs(self._signals(self.PANE_MAP)[3], self.PANE_MAP,
                      "a bool here degrades the coverage check to all-unknown on every render")

    def test_an_unreadable_pane_map_is_none(self):
        self.assertIsNone(self._signals(None)[3])


if __name__ == "__main__":
    unittest.main()
