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
        registry = {"fleet": {"name": at.fb.ROOT_NAME}}
        tier, expected, _reason = at.resolve("w1", registry, titles={}, meta={}, roots=[])
        self.assertEqual(tier, "fleet")
        self.assertEqual(expected, "fleet")

    def test_no_task_file_and_no_fleet_manager_is_cannot_tell(self):
        tier, expected, _reason = at.resolve(
            "w1", {"s2": {"name": "Other"}}, titles={}, meta={}, roots=[])
        self.assertEqual(tier, at.CANNOT_TELL)
        self.assertEqual(expected, "")

    def test_a_task_outside_every_vault_is_cannot_tell(self):
        meta = {"w1": {"title": "T", "path": "/elsewhere/T.md"}}
        tier, expected, _reason = at.resolve(
            "w1", {"fleet": {"name": at.fb.ROOT_NAME}},
            titles={}, meta=meta, roots=["/v"])
        self.assertEqual(tier, at.CANNOT_TELL)
        self.assertEqual(expected, "")


class VerdictTest(unittest.TestCase):
    def test_allows_the_expected_tier(self):
        registry = {"fleet": {"name": at.fb.ROOT_NAME}}
        out, code = at.verdict("w1", "fleet", registry, titles={}, meta={}, roots=[])
        self.assertTrue(out["allowed"])
        self.assertEqual(code, 0)

    def test_refuses_a_different_answerer(self):
        registry = {"fleet": {"name": at.fb.ROOT_NAME}}
        out, code = at.verdict("w1", "spawner", registry, titles={}, meta={}, roots=[])
        self.assertFalse(out["allowed"])
        self.assertEqual(code, 1)
        self.assertEqual(out["expected"], "fleet")
        self.assertEqual(out["answerer"], "spawner")


if __name__ == "__main__":
    unittest.main()
