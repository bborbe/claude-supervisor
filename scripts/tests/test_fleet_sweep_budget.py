#!/usr/bin/env python3
"""Tests for scripts/fleet-sweep-budget.py.

The load-bearing properties, in the order the task states them:

* the share is a **share of the round's own limit**, never an absolute -- a clamped-up
  cadence must move the cap with it, or a legitimate sweep fails on a longer tick;
* the sweep's own elapsed time is what is measured, from the leg's dispatch, so a
  single pass's duration cannot satisfy the bound on an unbounded sweep;
* `TERMINAL` names every unread section, and `REFUSED` is a third state -- neither
  `CONTINUE` nor `TERMINAL` -- because a failed read is not a measurement.

`test_a_clamped_cadence_moves_the_cap` is the relative-vs-absolute guard: it fails if the
cap is ever pinned to a constant, which is the defect SC2's "60 % of the round's own
limit" wording exists to prevent.

Run: python3 -m unittest discover -s scripts/tests -v
"""
import json
import os
import subprocess
import sys
import tempfile
import time
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPTS = os.path.dirname(_HERE)
SCRIPT = os.path.join(SCRIPTS, "fleet-sweep-budget.py")

SUBJECT = "Fleet Manager"
SLUG = "fleet--fleet-manager"


def stamp(epoch):
    """An ISO8601 UTC stamp, the form the act legs read with `date -u`."""
    return time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(epoch))


class FleetSweepBudget(unittest.TestCase):
    def setUp(self):
        self.state = tempfile.TemporaryDirectory()
        self.liveness = tempfile.TemporaryDirectory()
        self.now = time.time()

    def tearDown(self):
        self.state.cleanup()
        self.liveness.cleanup()

    # --- fixtures --------------------------------------------------------------

    def receipt(self, open_round=True):
        """A fleet receipt carrying an open round, or none at all."""
        path = os.path.join(self.state.name, SLUG + ".json")
        body = {"topic": SUBJECT, "fields": {}}
        if open_round:
            body["round_started_at"] = self.now - 60
        with open(path, "w", encoding="utf-8") as fh:
            json.dump(body, fh)

    def cadence(self, seconds):
        """The declared interval `window()` falls back to when no period is observed."""
        with open(os.path.join(self.liveness.name, SLUG + ".cadence"), "w",
                  encoding="utf-8") as fh:
            fh.write("%d\n" % seconds)

    def run_script(self, *argv):
        env = dict(os.environ)
        env["MANAGER_RECEIPT_STATE_DIR"] = self.state.name
        env["MANAGER_LIVENESS_STATE_DIR"] = self.liveness.name
        env["MANAGER_HANDBACK_STATE_DIR"] = os.path.join(self.state.name, "handback")
        # A wrapper that cannot answer leaves `period` unobserved, so `window()` uses the
        # cadence file -- which is what these tests are pinning.
        env["CLAUDE_WRAPPER_BIN"] = "/nonexistent/claude-wrapper"
        proc = subprocess.run(
            [sys.executable, SCRIPT, "--subject", SUBJECT, "--branch", "fleet", *argv],
            capture_output=True, text=True, env=env, timeout=60,
        )
        return proc.returncode, proc.stdout.strip(), proc.stderr.strip()

    def check(self, elapsed, *extra):
        """Run the bound for a sweep that started `elapsed` seconds ago."""
        return self.run_script(
            "--started-at", stamp(self.now - elapsed),
            "--now", stamp(self.now),
            *extra
        )

    # --- CONTINUE --------------------------------------------------------------

    def test_a_young_sweep_continues(self):
        self.receipt()
        rc, out, _ = self.check(100)
        self.assertEqual(rc, 0, out)
        self.assertTrue(out.startswith("CONTINUE"), out)
        self.assertIn("elapsed=100s", out)

    def test_continue_names_the_share_and_the_round_limit(self):
        # The share is derived, so a reader can see where it came from without
        # re-deriving it -- 900 s cadence + 180 s SLACK = a 1080 s round.
        self.receipt()
        rc, out, _ = self.check(100)
        self.assertEqual(rc, 0, out)
        self.assertIn("share=648s", out)
        self.assertIn("round limit 1080s", out)

    # --- TERMINAL --------------------------------------------------------------

    def test_the_share_boundary_is_inclusive(self):
        # At exactly the share the sweep stops: the remainder belongs to the drive leg.
        self.receipt()
        rc, out, _ = self.check(648, "--completed", "2", "--total", "2")
        self.assertEqual(rc, 3, out)
        self.assertTrue(out.startswith("TERMINAL:"), out)

    def test_a_long_sweep_stops_and_names_its_overshoot(self):
        self.receipt()
        rc, out, _ = self.check(700, "--completed", "2", "--total", "4",
                                "--remaining", "CLASSIFICATION", "--remaining", "ORPHAN")
        self.assertEqual(rc, 3, out)
        self.assertIn("overshoot=52s", out)
        self.assertIn("CLASSIFICATION, ORPHAN", out)
        self.assertIn("2 left unread", out)

    def test_the_reported_failure_example_fails_the_bound(self):
        # SC2's own failing example: `sweep_seconds=900` at the default cadence.
        self.receipt()
        rc, out, _ = self.check(900, "--completed", "1", "--total", "1")
        self.assertEqual(rc, 3, out)

    # --- the relative cap ------------------------------------------------------

    def test_a_clamped_cadence_moves_the_cap(self):
        # A 30-minute tick is a 1980 s round, so the sweep's 60 % is 1188 s. A 700 s
        # sweep is legal there and illegal at 15 minutes -- an absolute cap would fail
        # one of the two, which is the defect SC2's wording forbids.
        self.receipt()
        self.cadence(1800)
        rc, out, _ = self.check(700)
        self.assertEqual(rc, 0, out)
        self.assertIn("share=1188s", out)
        self.assertIn("round limit 1980s", out)

    # --- REFUSED is a third state ----------------------------------------------

    def test_an_unusable_stamp_refuses(self):
        self.receipt()
        rc, out, err = self.run_script("--started-at", "not-a-stamp", "--now", stamp(self.now))
        self.assertEqual(rc, 2, out)
        self.assertIn("REFUSED", err)
        self.assertEqual(out, "", "a refused read prints no verdict token")

    def test_a_future_stamp_refuses(self):
        self.receipt()
        rc, _out, err = self.check(-120)
        self.assertEqual(rc, 2)
        self.assertIn("in the future", err)

    def test_no_open_round_refuses(self):
        self.receipt(open_round=False)
        rc, _out, err = self.check(100)
        self.assertEqual(rc, 2)
        self.assertIn("no open round", err)

    def test_a_remainder_that_does_not_match_refuses(self):
        # Two sections left, one name given: the count and the names are two halves of
        # one report, and a half-named line reads as complete.
        self.receipt()
        rc, out, err = self.check(700, "--completed", "2", "--total", "4",
                                  "--remaining", "CLASSIFICATION")
        self.assertEqual(rc, 2, out)
        self.assertIn("REFUSED", err)

    def test_a_remainder_that_does_not_match_refuses_before_the_bound_is_spent(self):
        # The mismatch is a refused READ, not a verdict about the clock: it must be
        # refused on the CONTINUE path too, or a malformed pair rides into the next pass.
        self.receipt()
        rc, out, err = self.check(100, "--completed", "2", "--total", "4",
                                  "--remaining", "CLASSIFICATION")
        self.assertEqual(rc, 2, out)
        self.assertIn("REFUSED", err)

    def test_terminal_without_a_total_counts_the_named_remainder(self):
        # With --total omitted the line still names the sections, so it must not report
        # `0 left unread` beside a list of names.
        self.receipt()
        rc, out, _ = self.check(700, "--completed", "2", "--remaining", "A", "--remaining", "B")
        self.assertEqual(rc, 3, out)
        self.assertIn("2 left unread: A, B", out)

    def test_a_share_percent_outside_the_range_refuses(self):
        self.receipt()
        rc, _out, err = self.check(100, "--share-percent", "0")
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", err)

    def test_an_unknown_branch_refuses_instead_of_tracebacking(self):
        # `slug()` raises ValueError for a branch outside the known set; uncaught it would
        # exit 1 -- a code the caller reads as neither CONTINUE nor TERMINAL nor REFUSED,
        # which breaks the three-state contract this script exists to keep.
        self.receipt()
        rc, out, err = self.check(100, "--branch", "fleet/../../etc")
        self.assertEqual(rc, 2, out)
        self.assertIn("REFUSED", err)
        self.assertNotIn("Traceback", err)


if __name__ == "__main__":
    unittest.main()
