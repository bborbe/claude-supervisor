#!/usr/bin/env python3
"""Tests for the page's `running` field as the preferred stand-down.

`is_subject_stopped()` used to be marker-only. It now asks the page first, because the
cutover moves the stop state to `running` and the markers are deleted. Four properties
must hold, and each is pinned here:

  * an explicit `running: false` stops the subject with no marker present;
  * an explicit `running: true` outranks a stale marker — the operator re-armed, and the
    file the old writer left behind must not keep the subject asleep;
  * a page with no `running` falls back to the marker, so a pre-cutover page behaves
    exactly as before (⚠️ CUTOVER-DELETABLE);
  * an unreadable `vault-cli` also falls back to the marker rather than flipping the
    answer — failing open would reopen every retired subject, failing closed would stop
    every live one.

Run: python3 -m unittest scripts.tests.test_subject_stopped_running -v
"""

import importlib.util
import json
import os
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)

SUBJECT = "Some Goal"


def _load(name):
    spec = importlib.util.spec_from_file_location(
        name.replace("-", "_"), os.path.join(_SCRIPTS, name)
    )
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class _Completed:
    def __init__(self, returncode, stdout=""):
        self.returncode = returncode
        self.stdout = stdout
        self.stderr = ""


class SubjectStoppedRunningTest(unittest.TestCase):
    def setUp(self):
        self.ml = _load("manager-liveness.py")
        self._tmp = None

    # ---- helpers ----------------------------------------------------------------------

    def _state_dir(self):
        import tempfile

        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        return self._tmp.name

    def _write_marker(self, name):
        state = self._state_dir()
        with open(os.path.join(state, name), "w", encoding="utf-8") as fh:
            fh.write("2026-12-09T20:00:00+01:00")
        return state

    def _patch_vault(self, completed):
        return mock.patch.object(self.ml.subprocess, "run", return_value=completed)

    # ---- the four properties ----------------------------------------------------------

    def test_running_false_stops_with_no_marker(self):
        state = self._state_dir()
        self.ml.STATE_DIR = state
        with self._patch_vault(_Completed(0, "false")):
            self.assertTrue(self.ml.is_subject_stopped(SUBJECT, "goal"))

    def test_running_true_outranks_a_stale_marker(self):
        state = self._write_marker("goal--some-goal.stopped")
        self.ml.STATE_DIR = state
        with self._patch_vault(_Completed(0, "true")):
            self.assertFalse(self.ml.is_subject_stopped(SUBJECT, "goal"))

    def test_absent_running_falls_back_to_the_marker(self):
        state = self._write_marker("goal--some-goal.stopped")
        self.ml.STATE_DIR = state
        with self._patch_vault(_Completed(0, "")):
            self.assertTrue(self.ml.is_subject_stopped(SUBJECT, "goal"))

    def test_unreadable_vault_falls_back_to_the_marker(self):
        state = self._write_marker("goal--some-goal.stopped")
        self.ml.STATE_DIR = state
        with self._patch_vault(_Completed(2, "")):
            self.assertTrue(self.ml.is_subject_stopped(SUBJECT, "goal"))

    def test_absent_running_and_no_marker_is_running(self):
        state = self._state_dir()
        self.ml.STATE_DIR = state
        with self._patch_vault(_Completed(0, "")):
            self.assertFalse(self.ml.is_subject_stopped(SUBJECT, "goal"))

    def test_reads_the_field_with_get_not_show(self):
        """The silent-no-op guard.

        `task show --output json` does not expose `running` at all, so a reader written
        to the `show` payload never sees it on the task tier and passes a mock built to
        the goal shape. Pin the accessor: `vault-cli <kind> get <name> running`.
        """
        state = self._state_dir()
        self.ml.STATE_DIR = state
        with mock.patch.object(
            self.ml.subprocess, "run", return_value=_Completed(0, "true")
        ) as run:
            self.ml.is_subject_stopped(SUBJECT, "task")
        argv = run.call_args[0][0]
        self.assertEqual(["vault-cli", "task", "get", SUBJECT, "running"], argv)

    # ---- the WRITE half: a stop must stamp the page, a resume must clear it ----------

    def test_page_stand_down_writes_running_false_on_a_topic(self):
        """A topic stop wrote no page field at all, so a stopped topic read awake."""
        with mock.patch.object(
            self.ml.subprocess, "run", return_value=_Completed(0, "")
        ) as run:
            self.ml.page_stand_down(SUBJECT, "topic")
        argvs = [c[0][0] for c in run.call_args_list]
        self.assertIn(["vault-cli", "topic", "set", SUBJECT, "running", "false"], argvs)
        self.assertIn(["vault-cli", "topic", "set", SUBJECT, "stopped", "true"], argvs)

    def test_page_resume_clears_running_and_the_legacy_pair(self):
        """Removing only `<slug>.stopped` left the page saying `running: false`."""
        with mock.patch.object(
            self.ml.subprocess, "run", return_value=_Completed(0, "")
        ) as run:
            self.ml.page_resume(SUBJECT, "goal")
        argvs = [c[0][0] for c in run.call_args_list]
        self.assertEqual([
            ["vault-cli", "goal", "clear", SUBJECT, "running"],
            ["vault-cli", "goal", "clear", SUBJECT, "stopped"],
            ["vault-cli", "goal", "clear", SUBJECT, "stop_date"],
        ], argvs)


if __name__ == "__main__":
    unittest.main()
