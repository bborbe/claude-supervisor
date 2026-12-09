#!/usr/bin/env python3
"""Tests for scripts/answer-tier.py.

The load-bearing properties: a worker with no task file resolves to the Fleet
Manager rather than to nobody, and `cannot-tell` is never folded into `fleet` or
into a refusal. The live goal → topic → fleet chain is `owner.keeper_detail`'s and
is exercised by its own suite; what is pinned here is this script's resolution of
the worker's task, its vault, and its verdict envelope.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import os
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "answer-tier.py")


def load():
    spec = importlib.util.spec_from_file_location("answer_tier", _SCRIPT)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


at = load()


class VaultRootForTest(unittest.TestCase):
    def test_picks_the_deepest_matching_root(self):
        roots = ["/v", "/v/nested"]
        self.assertEqual(at.vault_root_for("/v/nested/tasks/x.md", roots), "/v/nested")

    def test_returns_empty_outside_every_root(self):
        self.assertEqual(at.vault_root_for("/elsewhere/x.md", ["/v"]), "")

    def test_does_not_match_a_sibling_prefix(self):
        self.assertEqual(at.vault_root_for("/v2/x.md", ["/v"]), "")


class FleetManagerSessionTest(unittest.TestCase):
    def test_finds_the_root_by_name(self):
        registry = {"s1": {"name": "Fleet Manager"}, "s2": {"name": "Other"}}
        self.assertEqual(at.fleet_manager_session(registry), "s1")

    def test_returns_empty_when_absent(self):
        self.assertEqual(at.fleet_manager_session({"s2": {"name": "Other"}}), "")


class ResolveTest(unittest.TestCase):
    def test_a_worker_with_no_task_file_is_owned_by_the_fleet(self):
        # `ledger={}` is "the ledger was read and carries no row for w1".
        registry = {"fleet": {"name": at.fb.ROOT_NAME}}
        tier, expected, _reason = at.resolve(
            "w1", registry, titles={}, meta={}, roots=[], ledger={})
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_no_task_file_and_no_fleet_manager_is_cannot_tell(self):
        tier, expected, _reason = at.resolve(
            "w1", {"s2": {"name": "Other"}}, titles={}, meta={}, roots=[], ledger={})
        self.assertEqual(tier, at.CANNOT_TELL)
        self.assertEqual(expected, "")

    def test_a_task_outside_every_vault_is_cannot_tell(self):
        meta = {"w1": {"title": "T", "path": "/elsewhere/T.md"}}
        tier, expected, _reason = at.resolve(
            "w1", {"fleet": {"name": at.fb.ROOT_NAME}},
            titles={}, meta=meta, roots=["/v"])
        self.assertEqual(tier, at.CANNOT_TELL)
        self.assertEqual(expected, "")


class SpawnLedgerTest(unittest.TestCase):
    """`worker not in meta` — the spawn ledger read (SC2, SC3).

    The red case: a worker absent from the task index whose ledger row names a live
    spawner must resolve to that spawner, not to fleet. The cannot-tell cases: no
    row, a row with no spawner, an unreadable ledger and a dead spawner all stay
    fleet, so the read can never turn an unknown into a false owner.
    """

    REGISTRY = {"fleet": {"name": at.fb.ROOT_NAME}}
    LIVE = {"spawner": {"alive": True}}

    def _resolve(self, ledger, liveness=None):
        return at.resolve(
            "w1", self.REGISTRY, titles={}, meta={}, roots=[], ledger=ledger,
            liveness=self.LIVE if liveness is None else liveness)

    def test_a_live_spawner_wins_over_the_fleet_fallback(self):
        ledger = {"w1": {"session_id": "w1", "spawner_session_id": "spawner"}}
        tier, expected, reason = self._resolve(ledger)
        self.assertEqual(tier, at.SPAWNER)
        self.assertEqual(expected, "spawner")
        self.assertIn("spawn ledger", reason)

    def test_the_old_parent_session_spelling_is_honoured(self):
        ledger = {"w1": {"session_id": "w1", "parent_session": "spawner"}}
        tier, expected, _reason = self._resolve(ledger)
        self.assertEqual(tier, at.SPAWNER)
        self.assertEqual(expected, "spawner")

    def test_no_ledger_row_still_falls_to_fleet(self):
        tier, expected, _reason = self._resolve({})
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_a_row_naming_no_spawner_still_falls_to_fleet(self):
        tier, expected, _reason = self._resolve({"w1": {"session_id": "w1"}})
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_an_unreadable_ledger_still_falls_to_fleet(self):
        tier, expected, _reason = self._resolve(None)
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_a_spawner_absent_from_the_registry_still_falls_to_fleet(self):
        ledger = {"w1": {"session_id": "w1", "spawner_session_id": "gone"}}
        tier, expected, _reason = self._resolve(ledger)
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_a_dead_spawner_still_falls_to_fleet(self):
        # `alive: False` — the pid is gone, or another process holds it.
        ledger = {"w1": {"session_id": "w1", "spawner_session_id": "spawner"}}
        tier, expected, _reason = self._resolve(
            ledger, liveness={"spawner": {"alive": False}})
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_an_unprovable_spawner_identity_still_falls_to_fleet(self):
        # `alive: None` is cannot-tell, never life: an occupied pid whose identity
        # cannot be established must not be typed as a live manager.
        ledger = {"w1": {"session_id": "w1", "spawner_session_id": "spawner"}}
        tier, expected, _reason = self._resolve(
            ledger, liveness={"spawner": {"alive": None}})
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_the_ledger_never_overrides_an_indexed_worker(self):
        # Control (SC2): a worker the vault CAN answer resolves through managed_by,
        # even when a ledger row names a live spawner — the read is scoped to the
        # branch where the vault answers nothing.
        meta = {"w1": {"title": "T", "path": "/v/tasks/T.md"}}
        ledger = {"w1": {"session_id": "w1", "spawner_session_id": "spawner"}}
        index = _Index("goal", "Ship It")
        with mock.patch.object(at.owner, "of_subject", return_value=_Own("owner", "goal-mgr")):
            tier, expected, _reason = at.resolve(
                "w1", self.REGISTRY, titles={}, meta=meta, roots=["/v"],
                index_for=lambda _vault: index, ledger=ledger, liveness=self.LIVE)
        self.assertEqual(tier, "goal")
        self.assertEqual(expected, "goal-mgr")


class _Own:
    """A minimal `owner.Ownership` stand-in for the managed_by tests."""

    def __init__(self, verdict, session_id="", reason=""):
        self._owner = verdict == "owner"
        self._cannot_tell = verdict == "cannot-tell"
        self.session_id = session_id
        self.reason = reason

    @property
    def is_owner(self):
        return self._owner

    @property
    def is_cannot_tell(self):
        return self._cannot_tell


class _Index:
    def __init__(self, subject_kind, subject_title, goals=(), task_topics=()):
        self._subject = (subject_kind, subject_title) if subject_kind else None
        self._goals = list(goals)
        self._task_topics = list(task_topics)

    def subject(self, name):
        return self._subject

    def goals_of(self, title):
        return self._goals

    def managed_by_of(self, title):
        return self._subject[1] if self._subject else None

    def topics_of_task(self, title):
        return self._task_topics


class ManagedByTest(unittest.TestCase):
    """Tier 1 — `managed_by` may name a goal OR a topic (the CHANGES_REQUESTED fix)."""

    def _resolve(self, index, own):
        meta = {"w1": {"title": "T", "path": "/v/tasks/T.md"}}
        registry = {"fleet": {"name": at.fb.ROOT_NAME}}
        with mock.patch.object(at.owner, "of_subject", return_value=own):
            return at.resolve(
                "w1", registry, titles={}, meta=meta, roots=["/v"],
                index_for=lambda _vault: index,
            )

    def test_a_topic_valued_managed_by_resolves_to_that_topic_manager(self):
        tier, expected, _reason = self._resolve(
            _Index("topic", "Fleet Ops"), _Own("owner", session_id="topic-mgr"))
        self.assertEqual(tier, "topic")
        self.assertEqual(expected, "topic-mgr")

    def test_a_goal_valued_managed_by_resolves_to_that_goal_manager(self):
        tier, expected, _reason = self._resolve(
            _Index("goal", "Ship It"), _Own("owner", session_id="goal-mgr"))
        self.assertEqual(tier, "goal")
        self.assertEqual(expected, "goal-mgr")

    def test_a_cannot_tell_managed_by_is_not_escalated_past_its_rung(self):
        tier, expected, _reason = self._resolve(
            _Index("topic", "Fleet Ops"), _Own("cannot-tell", reason="loop-unread"))
        self.assertEqual(tier, at.CANNOT_TELL)
        self.assertEqual(expected, "")

    def test_an_unresolvable_managed_by_falls_through_to_the_fleet(self):
        tier, expected, _reason = self._resolve(
            _Index(None, None), _Own("owner", session_id="ignored"))
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")


class VerdictTest(unittest.TestCase):
    def test_allows_the_expected_tier(self):
        registry = {"fleet": {"name": at.fb.ROOT_NAME}}
        out, code = at.verdict(
            "w1", "fleet", registry, titles={}, meta={}, roots=[], ledger={})
        self.assertTrue(out["allowed"])
        self.assertEqual(code, 0)

    def test_refuses_a_different_answerer(self):
        registry = {"fleet": {"name": at.fb.ROOT_NAME}}
        out, code = at.verdict(
            "w1", "spawner", registry, titles={}, meta={}, roots=[], ledger={})
        self.assertFalse(out["allowed"])
        self.assertEqual(code, 1)
        self.assertEqual(out["expected"], "fleet")
        self.assertEqual(out["answerer"], "spawner")


if __name__ == "__main__":
    unittest.main()
