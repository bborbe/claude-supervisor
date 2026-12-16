#!/usr/bin/env python3
"""Tests for scripts/goal-standdown.py.

The script shells out to `vault-cli` for both the read and the write, so both seams are
injected: a test that ran the real CLI would mutate a real goal page, and a test that
asserted against a fake CLI's argv would assert the shape of the call rather than the
verdict.

Each case guards one claim:

  * **the stamp writes the stop keys** — `stopped`, `running: false` and `stop_date`.
    `running` is the preferred stand-down the readers now honour; `stopped` is what the
    wrapper's flagged tick falls back to.
  * **a goal row's `stopped` is what makes it un-resumable** — the whole reason the
    field exists (the tick already checks `row.Stopped`; it was starved of input for
    goals). A script that wrote only the state file would leave the defect.
  * **an unreadable goal list is `cannot-tell`, never `no-goal`** — the third state.
  * **a stopped goal still resolves** — `goal list` retires it by design, so the
    resolution falls back to `goal show`, which uses the same lookup the writers do.
    This is the `--clear`-cannot-find-what-`--subject`-stamped defect.
  * **`--vault` takes a name or a path** — `vault-cli` matches a registry name only, so
    a path is translated here and an unregistered path is a usage error.
  * **`--check` writes nothing** — the read-only mode.
  * **`--clear` removes both keys**, and a clear that cannot run is reported, not
    swallowed.
"""

import importlib.util
import io
import os
import tempfile
import unittest
from contextlib import redirect_stdout
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "goal-standdown.py")

_spec = importlib.util.spec_from_file_location("goal_standdown", _SCRIPT)
gs = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(gs)


class GoalStanddownTest(unittest.TestCase):
    def setUp(self):
        self.writes = []
        self.removals = []
        self.marker_clears = []
        self._orig = (
            gs.goals,
            gs.set_field,
            gs.clear_field,
            gs.field_present,
            gs.goal_show,
            gs.config_vaults,
            gs.clear_state_marker,
        )
        gs.goals = lambda vault: ["A Goal"]
        gs.set_field = lambda name, key, value, vault: (
            self.writes.append((name, key, value, vault)) or None
        )
        gs.clear_field = lambda name, key, vault: (
            self.removals.append((name, key, vault)) or None
        )
        gs.field_present = lambda name, key, vault: False
        # The fallback lookup: a readable vault with no match by default.
        gs.goal_show = lambda subject, vault: ("", {}, True)
        gs.config_vaults = lambda: []
        # The sweep-gate marker clear shells out to a sibling script; stub the seam.
        gs.clear_state_marker = lambda name, branch: (
            self.marker_clears.append((name, branch)) or None
        )

    def tearDown(self):
        (
            gs.goals,
            gs.set_field,
            gs.clear_field,
            gs.field_present,
            gs.goal_show,
            gs.config_vaults,
            gs.clear_state_marker,
        ) = self._orig

    def run_main(self, argv):
        out = io.StringIO()
        with redirect_stdout(out):
            code = gs.main(argv)
        return code, out.getvalue().splitlines()

    # -- stamp ------------------------------------------------------------

    def test_the_stamp_clears_running_and_writes_no_stopped_or_stop_date(self):
        code, out = self.run_main(["--subject", "A Goal", "--vault", "v"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\tA Goal", out[0])
        # `running: false` is the stop — the key every current reader prefers. No
        # `stopped`/`stop_date` field is written.
        self.assertEqual([w[1] for w in self.writes], [gs.RUNNING])
        self.assertEqual(self.writes[0][2], "false")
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

    def test_an_empty_goal_list_rendered_as_null_is_not_unreadable(self):
        """`vault-cli goal list --output json` prints `null` for an empty result, not `[]`.

        Reading that as unreadable made every operation on a vault whose only goal is
        stopped report `cannot-tell` — the same false negative this script exists to
        remove, one layer down. The command exited 0, so the vault was readable.
        """
        class Proc:
            returncode = 0
            stdout = "null"
            stderr = ""

        # `gs.goals` is stubbed in setUp; test the real one against a faked CLI.
        real_goals = self._orig[0]
        original = gs.run
        gs.run = lambda cmd, timeout=60: Proc()
        try:
            self.assertEqual([], real_goals("v"))
        finally:
            gs.run = original

    def test_a_failed_stop_write_is_reported_not_swallowed(self):
        gs.set_field = lambda name, key, value, vault: "boom"
        code, out = self.run_main(["--subject", "A Goal"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\tA Goal", out[0])

    # -- a stopped goal still resolves ------------------------------------

    def test_a_stopped_goal_absent_from_the_list_resolves_via_goal_show(self):
        """`goal list` retires a stopped goal by design, so it cannot be the only source.

        The defect: `--clear` on the goal `--subject` just stamped returned `no-goal`,
        because the stamp makes the row disappear from `goal list`.
        """
        gs.goals = lambda vault: []
        gs.goal_show = lambda subject, vault: ("A Goal", {"stopped": "true"}, True)
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("cleared\tA Goal", out[0])
        self.assertEqual([r[1] for r in self.removals], [gs.STOPPED, gs.STOP_DATE, gs.RUNNING])

    def test_a_stamp_onto_an_already_stopped_goal_resolves(self):
        gs.goals = lambda vault: []
        gs.goal_show = lambda subject, vault: ("A Goal", {"stopped": "true"}, True)
        code, out = self.run_main(["--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("stopped\tA Goal", out[0])

    def test_an_unreadable_goal_show_is_cannot_tell(self):
        gs.goals = lambda vault: []
        gs.goal_show = lambda subject, vault: ("", {}, False)
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\t", out[0])
        self.assertEqual([], self.removals)

    # -- --vault: name or absolute path -----------------------------------

    def test_an_absolute_path_resolves_to_the_registered_name(self):
        gs.config_vaults = lambda: [("v", os.path.realpath("/tmp/v"))]
        code, out = self.run_main(["--subject", "A Goal", "--vault", "/tmp/v"])

        self.assertEqual(0, code)
        self.assertEqual("v", self.writes[0][3])

    def test_an_unregistered_absolute_path_is_a_usage_error(self):
        gs.config_vaults = lambda: [("v", os.path.realpath("/tmp/v"))]
        with self.assertRaises(SystemExit):
            gs.main(["--subject", "A Goal", "--vault", "/tmp/elsewhere"])

    def test_a_name_is_forwarded_unchanged(self):
        code, out = self.run_main(["--subject", "A Goal", "--vault", "explicit"])

        self.assertEqual(0, code)
        self.assertEqual("explicit", self.writes[0][3])

    # -- --check ----------------------------------------------------------

    def test_check_reports_would_stamp_without_writing(self):
        gs.goal_show = lambda subject, vault: ("A Goal", {}, True)
        code, out = self.run_main(["--check", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("would-stamp\tA Goal", out[0])
        self.assertEqual([], self.writes)
        self.assertEqual([], self.removals)

    def test_check_reports_would_clear_on_a_stamped_goal(self):
        gs.goal_show = lambda subject, vault: ("A Goal", {"stopped": "true"}, True)
        code, out = self.run_main(["--check", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("would-clear\tA Goal", out[0])
        self.assertEqual([], self.writes)
        self.assertEqual([], self.removals)

    def test_check_reads_running_false_as_stopped(self):
        """`running: false` is the stop signal; the legacy `stopped` field is optional."""
        gs.goal_show = lambda subject, vault: ("A Goal", {"running": "false"}, True)
        code, out = self.run_main(["--check", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("would-clear\tA Goal", out[0])

    def test_check_reads_running_true_as_not_stopped_over_a_stale_stopped(self):
        gs.goal_show = lambda subject, vault: (
            "A Goal", {"running": "true", "stopped": "true"}, True)
        code, out = self.run_main(["--check", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("would-stamp\tA Goal", out[0])

    def test_check_reads_a_leftover_stop_date_as_stopped(self):
        gs.goal_show = lambda subject, vault: ("A Goal", {"stop_date": "2026-12-16"}, True)
        code, out = self.run_main(["--check", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("would-clear\tA Goal", out[0])

    def test_check_of_an_unknown_name_is_no_goal(self):
        gs.goals = lambda vault: []
        gs.goal_show = lambda subject, vault: ("", {}, True)
        code, out = self.run_main(["--check", "--subject", "Nope"])

        self.assertEqual(1, code)
        self.assertEqual("no-goal\t", out[0])

    def test_check_and_clear_together_is_a_usage_error(self):
        with self.assertRaises(SystemExit):
            gs.main(["--check", "--clear", "--subject", "A Goal"])

    # -- clear ------------------------------------------------------------

    def test_clear_removes_the_stop_keys_and_running(self):
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("cleared\tA Goal", out[0])
        # `running` is cleared too: leaving `running: false` behind would retire a
        # subject the operator just released.
        self.assertEqual([r[1] for r in self.removals], [gs.STOPPED, gs.STOP_DATE, gs.RUNNING])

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

    def test_clear_also_removes_the_state_marker(self):
        """The marker is a consumer now: a clear that leaves it holds the row."""
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(0, code)
        self.assertEqual("cleared\tA Goal", out[0])
        self.assertEqual(self.marker_clears, [("A Goal", "goal")])

    def test_a_clear_that_cannot_remove_the_marker_is_cannot_tell(self):
        gs.clear_state_marker = lambda name, branch: "manager-liveness.py timed out"
        code, out = self.run_main(["--clear", "--subject", "A Goal"])

        self.assertEqual(1, code)
        self.assertEqual("cannot-tell\tA Goal", out[0])

    def test_clear_state_marker_removes_the_file_through_manager_liveness(self):
        """The argv is load-bearing: the stubs above would pass on a wrong flag or branch."""
        real = self._orig[6]
        with tempfile.TemporaryDirectory() as tmp:
            marker = os.path.join(tmp, "goal--a-goal.stopped")
            with open(marker, "w", encoding="utf-8") as handle:
                handle.write("2026-11-30T12:08:21+0100")
            # The Go clear shells `vault-cli <kind> clear`; CI has no vault-cli on
            # PATH, and a missing binary is a reported failure by design — so stand a
            # no-op stub in for it.
            stub = os.path.join(tmp, "vault-cli")
            with open(stub, "w", encoding="utf-8") as handle:
                handle.write("#!/bin/sh\nexit 0\n")
            os.chmod(stub, 0o755)
            env = {
                "MANAGER_LIVENESS_STATE_DIR": tmp,
                "PATH": tmp + os.pathsep + os.environ.get("PATH", ""),
            }
            with mock.patch.dict(os.environ, env):
                reason = real("A Goal", "goal")
            self.assertIsNone(reason)
            self.assertFalse(os.path.exists(marker))

    def test_clear_needs_a_subject(self):
        with self.assertRaises(SystemExit):
            gs.main(["--clear"])


if __name__ == "__main__":
    unittest.main()
