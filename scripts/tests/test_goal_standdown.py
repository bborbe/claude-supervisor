#!/usr/bin/env python3
"""Tests for scripts/goal-standdown.py.

The script shells out to `vault-cli` for both the read and the write, so both seams are
injected: a test that ran the real CLI would mutate a real goal page, and a test that
asserted against a fake CLI's argv would assert the shape of the call rather than the
verdict.

Each case guards one claim:

  * **the stamp writes both keys** — `stopped` and `stop_date`. `stopped` is what the
    wrapper's flagged tick reads; the criterion names the pair.
  * **a goal row's `stopped` is what makes it un-resumable** — the whole reason the
    field exists (the tick already checks `row.Stopped`; it was starved of input for
    goals). A script that wrote only the state file would leave the defect.
  * **an unreadable goal list is `cannot-tell`, never `no-goal`** — the third state.
  * **`--clear` removes both keys**, and a clear that cannot run is reported, not
    swallowed.
"""

import importlib.util
import io
import os
import unittest
from contextlib import redirect_stdout

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "goal-standdown.py")

_spec = importlib.util.spec_from_file_location("goal_standdown", _SCRIPT)
gs = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(gs)


class GoalStanddownTest(unittest.TestCase):
    def setUp(self):
        self.writes = []
        self.removals = []
        self._orig = (gs.goals, gs.set_field, gs.clear_field, gs.field_present)
        gs.goals = lambda vault: ["A Goal"]
        gs.set_field = lambda name, key, value, vault: (
            self.writes.append((name, key, value, vault)) or None
        )
        gs.clear_field = lambda name, key, vault: (
            self.removals.append((name, key, vault)) or None
        )
        gs.field_present = lambda name, key, vault: False

    def tearDown(self):
        (gs.goals, gs.set_field, gs.clear_field, gs.field_present) = self._orig

    def run_main(self, argv):
        out = io.StringIO()
        with redirect_stdout(out):
            code = gs.main(argv)
        return code, out.getvalue().splitlines()

    # -- stamp ------------------------------------------------------------

    def test_the_stamp_writes_both_keys(self):
        code, out = self.run_main(["--subject", "A Goal", "--vault", "v"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\tA Goal", out[0])
        self.assertEqual([w[1] for w in self.writes], [gs.STOPPED, gs.STOP_DATE])
        self.assertEqual(self.writes[0][2], "true")
        self.assertEqual(self.writes[0][3], "v", "the vault must be passed through")

    def test_a_by_name_stamp_of_an_unknown_name_writes_nothing(self):
        code, out = self.run_main(["--subject", "Nope"])

        self.assertEqual(1, code)
        self.assertEqual("no-goal\t", out[0])
        self.assertEqual([], self.writes)

    def test_an_ambiguous_name_writes_nothing(self):
        gs.goals = lambda vault: ["A Goal", "A Goal"]
        code, out = self.run_main(["--subject", "A Goal"])

        self.assertEqual(1, code)
        self.assertEqual("ambiguous\t", out[0])
        self.assertEqual([], self.writes)

    def test_a_case_insensitive_match_resolves(self):
        code, out = self.run_main(["--subject", "a goal"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\tA Goal", out[0])

    def test_an_unreadable_goal_list_is_cannot_tell(self):
        """The third state: 'I could not look' must never render as 'no such goal'."""
        gs.goals = lambda vault: None
        code, out = self.run_main(["--subject", "A Goal"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t", out[0])
        self.assertEqual([], self.writes)

    def test_a_failed_stop_write_is_reported_not_swallowed(self):
        gs.set_field = lambda name, key, value, vault: "boom"
        code, out = self.run_main(["--subject", "A Goal"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\tA Goal", out[0])

    def test_a_failed_date_write_keeps_the_stop(self):
        """`stopped` is the operative key; a missing `stop_date` must not undo it."""
        def write(name, key, value, vault):
            self.writes.append((name, key, value, vault))
            return "boom" if key == gs.STOP_DATE else None

        gs.set_field = write
        code, out = self.run_main(["--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\tA Goal", out[0])

    # -- clear ------------------------------------------------------------

    def test_clear_removes_both_keys(self):
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("cleared\tA Goal", out[0])
        self.assertEqual([r[1] for r in self.removals], [gs.STOPPED, gs.STOP_DATE])

    def test_clear_of_absent_fields_is_cleared(self):
        """A key already absent is the state we want — a refusal there is not a failure."""
        gs.clear_field = lambda name, key, vault: "field not found"
        gs.field_present = lambda name, key, vault: False
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("cleared\tA Goal", out[0])

    def test_a_clear_that_leaves_the_field_present_is_cannot_tell(self):
        gs.clear_field = lambda name, key, vault: "boom"
        gs.field_present = lambda name, key, vault: True
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\tA Goal", out[0])

    def test_clear_needs_a_subject(self):
        with self.assertRaises(SystemExit):
            gs.main(["--clear"])


if __name__ == "__main__":
    unittest.main()
