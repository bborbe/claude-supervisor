#!/usr/bin/env python3
"""Tests for scripts/unmanaged-row-cards.py — SC4's card census (Task C).

Each case guards a property the criterion leans on:

  * one target card and one control card are counted, and a card outside the
    window is not — a one-sided fixture passes on a script that counts everything.
  * a card naming a `role: human` row is excluded, never also counted as a target.
  * a target card for a goal that holds no approved-not-started row is dropped.
  * an unreadable store is UNKNOWN and exits 2 — never a count of 0, because 0 is
    the passing answer.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import os
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "unmanaged-row-cards.py")

_spec = importlib.util.spec_from_file_location("unmanaged_row_cards", _SCRIPT)
urc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(urc)

START = urc.parse_iso("2026-11-29T00:00:00Z")
END = urc.parse_iso("2026-12-06T00:00:00Z")


def card(item_id, dedup_key, created_at, payload="", context=""):
    return {
        "item_id": item_id,
        "dedup_key": dedup_key,
        "created_at": created_at,
        "payload": payload,
        "context": context,
    }


class Census(unittest.TestCase):
    def test_one_target_and_one_control_in_window(self):
        items = [
            card("t1", "fleet-propose-manager:Goal A", "2026-11-30T00:00:00Z"),
            card("c1", "fleet-approve-manager:Goal B", "2026-11-30T00:00:00Z"),
            card("old", "fleet-propose-manager:Goal A", "2026-11-01T00:00:00Z"),
        ]
        result = urc.census(items, START, END)
        self.assertEqual(result["target"], 1)
        self.assertEqual(result["control"], 1)
        self.assertEqual(result["excluded"], 0)
        self.assertEqual([i["goal"] for i in result["target_items"]], ["Goal A"])

    def test_human_row_card_is_excluded_not_target(self):
        items = [
            card(
                "h1",
                "fleet-propose-manager:Goal A",
                "2026-11-30T00:00:00Z",
                payload="row Human Row needs a manager",
            )
        ]
        result = urc.census(items, START, END, humans={"Human Row"})
        self.assertEqual(result["target"], 0)
        self.assertEqual(result["excluded"], 1)

    def test_goal_filter_drops_goals_without_rows(self):
        items = [
            card("t1", "fleet-propose-manager:Goal A", "2026-11-30T00:00:00Z"),
            card("t2", "fleet-propose-manager:Goal B", "2026-11-30T00:00:00Z"),
            card("c1", "fleet-approve-manager:Goal B", "2026-11-30T00:00:00Z"),
        ]
        result = urc.census(items, START, END, goals={"Goal A"})
        self.assertEqual(result["target"], 1)
        self.assertEqual(result["target_items"][0]["goal"], "Goal A")
        # The control class is never scoped by the target goal filter.
        self.assertEqual(result["control"], 1)

    def test_a_human_name_is_matched_whole_word_only(self):
        """`Ann` must not exclude a card that mentions `Announcement`."""
        items = [
            card(
                "t1",
                "fleet-propose-manager:Goal A",
                "2026-11-30T00:00:00Z",
                payload="Announcement for Goal A",
            )
        ]
        result = urc.census(items, START, END, humans={"Ann"})
        self.assertEqual(result["excluded"], 0)
        self.assertEqual(result["target"], 1)

    def test_an_empty_goal_set_drops_every_target(self):
        """An empty set is the filter with no rows, not the absence of a filter."""
        items = [card("t1", "fleet-propose-manager:Goal A", "2026-11-30T00:00:00Z")]
        result = urc.census(items, START, END, goals=set())
        self.assertEqual(result["target"], 0)

    def test_window_is_half_open(self):
        items = [
            card("at-start", "fleet-propose-manager:G", "2026-11-29T00:00:00Z"),
            card("at-end", "fleet-propose-manager:G", "2026-12-06T00:00:00Z"),
        ]
        result = urc.census(items, START, END)
        self.assertEqual(result["target"], 1)
        self.assertEqual(result["target_items"][0]["item_id"], "at-start")


class GoalNames(unittest.TestCase):
    def test_wikilink_brackets_are_stripped(self):
        rows = [{"goals": ["[[Goal A]]", "Goal B"]}]
        self.assertEqual(urc.goal_names(rows), {"Goal A", "Goal B"})

    def test_only_gate_bypassed_rows_name_their_goal(self):
        """A row with a manager is not the bypass population SC4 counts."""
        rows = [
            {"goals": ["[[Bypassed]]"], "approved_at": "2026-11-30T00:00:00Z",
             "manager_at_approval": ""},
            {"goals": ["[[Gated]]"], "approved_at": "2026-11-30T00:00:00Z",
             "manager_at_approval": "Some Manager"},
            {"goals": ["[[Old]]"], "approved_at": "2026-11-01T00:00:00Z",
             "manager_at_approval": ""},
        ]
        self.assertEqual(urc.goal_names(rows, START), {"Bypassed"})


class UnreadableStore(unittest.TestCase):
    def test_unreachable_store_exits_2_and_says_unknown(self):
        stdout = io.StringIO()
        stderr = io.StringIO()
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            code = urc.main(
                [
                    "--from",
                    "2026-11-29T00:00:00Z",
                    "--to",
                    "2026-12-06T00:00:00Z",
                    "--store-url",
                    "http://127.0.0.1:1",
                ]
            )
        self.assertEqual(code, 2)
        self.assertIn("unknown", stdout.getvalue())
        self.assertIn("not a count of 0", stderr.getvalue())


if __name__ == "__main__":
    unittest.main()
