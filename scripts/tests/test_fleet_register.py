#!/usr/bin/env python3
"""Tests for scripts/fleet-register.py.

The load-bearing property: it writes the ONE file `scripts/answer-path-check.py` gates on,
with the subject and branch that check expects. A cadence-only fix shipped once and did not
work — the probe refuses at the registration gate before it asks about liveness — so the
payload shape is pinned here rather than left to the command body.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest
from datetime import datetime, timezone

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)
_SCRIPT = os.path.join(_SCRIPTS, "fleet-register.py")


def load():
    spec = importlib.util.spec_from_file_location("fleet_register", _SCRIPT)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def probe_env(manager_dir):
    """The env the REAL consumer reads, pointed at the same registration dir.

    ⚠️ The reach dir is pinned to a tempdir for the same reason the registration dir is:
    an ambient `SUPERVISOR_ANSWER_REACH_DIR` would let a real reach on this machine satisfy
    a test that means to prove the *registration* shape.
    """
    env = dict(os.environ)
    env["WORKER_MANAGER_STATE_DIR"] = manager_dir
    env.pop("SUPERVISOR_WORKER_MANAGER_DIR", None)
    env["SUPERVISOR_ANSWER_REACH_DIR"] = os.path.join(manager_dir, "reach")
    return env


class FleetRegister(unittest.TestCase):
    # Every env var this class touches, snapshotted once and restored after each test — the
    # probe loader sets two and the arm tests set a third, and leaving them mutated makes the
    # suite order-dependent for any later module that resolves a path at import.
    ENV_KEYS = (
        "WORKER_MANAGER_STATE_DIR",
        "SUPERVISOR_WORKER_MANAGER_DIR",
        "MANAGER_LIVENESS_STATE_DIR",
        "CLAUDE_CODE_SESSION_ID",
    )

    def setUp(self):
        self._saved_env = {key: os.environ.get(key) for key in self.ENV_KEYS}
        self.mod = load()
        self.dir = tempfile.mkdtemp()

    def tearDown(self):
        for key, value in self._saved_env.items():
            if value is None:
                os.environ.pop(key, None)
            else:
                os.environ[key] = value

    def test_writes_the_registration_answer_path_check_reads(self):
        path = self.mod.write_registration("sid-1", "private-personal", directory=self.dir)
        self.assertEqual(path, os.path.join(self.dir, "sid-1.json"))
        with open(path, encoding="utf-8") as handle:
            payload = json.load(handle)
        self.assertEqual(payload["subject"], "Fleet Manager")
        self.assertEqual(payload["branch"], "fleet")
        self.assertEqual(payload["vault"], "private-personal")
        self.assertTrue(payload["resolved_at"])

    def test_rewriting_is_idempotent(self):
        first = self.mod.write_registration("sid-1", "v", directory=self.dir)
        second = self.mod.write_registration("sid-1", "v", directory=self.dir)
        self.assertEqual(first, second)
        self.assertEqual(len(os.listdir(self.dir)), 1)

    def test_a_session_id_that_is_not_a_bare_filename_is_refused(self):
        for bad in ("../escape", "a/b", "..", ".", "", "/etc/passwd", "a\\b"):
            with self.subTest(session_id=bad):
                with self.assertRaises(ValueError):
                    self.mod.write_registration(bad, "v", directory=self.dir)
        self.assertEqual(os.listdir(self.dir), [], "a refused id must write nothing")

    def test_the_subject_and_branch_are_the_ones_the_probe_expects(self):
        # `answer-path-check.py` passes these straight to `manager-liveness.py --state`, whose
        # BRANCHES must contain the value — a rename on either side breaks the pass direction
        # silently, which is exactly how the cadence-only fix failed.
        self.assertEqual(self.mod.SUBJECT, "Fleet Manager")
        self.assertEqual(self.mod.BRANCH, "fleet")

    def test_the_written_file_satisfies_the_real_probe(self):
        # ⚠️ THE SEAM THIS PR EXISTS TO PROVE, and the one the review asked for. Pinning both
        # sides to the same literals proves nothing: a payload-shape change here would leave
        # both suites green while the probe refused every fleet spawn — the failure this PR
        # repairs. So: run the real writer, then the real consumer.
        self.mod.write_registration("sid-1", "v", directory=self.dir)
        env = probe_env(self.dir)
        state = tempfile.mkdtemp()
        env["MANAGER_LIVENESS_STATE_DIR"] = state
        try:
            subprocess.run(
                [os.environ.get("CLAUDE_WRAPPER_BIN") or "claude-wrapper",
                 "manager-liveness", "--arm", "--subject", "Fleet Manager",
                 "--branch", "fleet", "--interval", "900"],
                check=True, capture_output=True, env=env,
            )
            # ⚠️ Since stage 2 the loop state alone is not enough: the probe also requires a
            # fresh wrapper reach, so this seam has to seed one or it proves the registration
            # by failing at a check the registration was never about.
            reach_dir = env["SUPERVISOR_ANSWER_REACH_DIR"]
            os.makedirs(reach_dir, exist_ok=True)
            with open(os.path.join(reach_dir, "sid-1.wrapper.json"), "w", encoding="utf-8") as fh:
                fh.write(json.dumps({
                    "session_id": "sid-1",
                    "leg": "wrapper",
                    "ts": datetime.now(timezone.utc).isoformat().replace("+00:00", "Z"),
                    "outcome": "http-404",
                }))
            # The consumer is the Go subcommand — the Python probe it replaced is gone.
            done = subprocess.run(
                [os.environ.get("CLAUDE_WRAPPER_BIN") or "claude-wrapper",
                 "answer-path-check", "--session-id", "sid-1", "--json"],
                capture_output=True, text=True, env=env,
            )
            payload = json.loads(done.stdout)
            self.assertTrue(payload["ok"], payload.get("detail"))
            self.assertEqual((payload["subject"], payload["branch"]), ("Fleet Manager", "fleet"))
        finally:
            os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)

    def test_the_arm_writes_the_registration_itself(self):
        """SC1 — arming the fleet loop creates the registration with NO separate call.

        ⚠️ **THE DEFECT THIS PINS.** The registration used to come only from a doc step in
        `commands/steps/re-arm.md`, so a fleet manager that armed through
        `commands/fleet-loop.md`'s loop-start arm — which must pass `--resume` and therefore
        runs a different command — held liveness and no registration, and every headless
        spawn it made was refused `answer-path` (measured 2026-12-05: seven flagged agent
        rows refused until `fleet-register.py` was run by hand). `--arm --branch fleet` now
        writes the record itself, so no arm site can omit it.

        The probe is discriminating: the registration must land at the dir the REAL
        consumer reads (`WORKER_MANAGER_STATE_DIR`), carry the subject/branch that consumer
        expects, and the arm must still exit 0.
        """
        env = dict(os.environ, CLAUDE_CODE_SESSION_ID="sid-arm",
                   WORKER_MANAGER_STATE_DIR=self.dir)
        env.pop("SUPERVISOR_WORKER_MANAGER_DIR", None)
        env["MANAGER_LIVENESS_STATE_DIR"] = tempfile.mkdtemp()
        done = subprocess.run(
            [os.environ.get("CLAUDE_WRAPPER_BIN") or "claude-wrapper",
             "manager-liveness", "--arm", "--subject", "Fleet Manager",
             "--branch", "fleet", "--interval", "900"],
            capture_output=True, text=True, env=env,
        )
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        path = os.path.join(self.dir, "sid-arm.json")
        self.assertTrue(os.path.exists(path), f"no registration written; stderr={done.stderr}")
        with open(path, encoding="utf-8") as handle:
            payload = json.load(handle)
        self.assertEqual((payload["subject"], payload["branch"]), ("Fleet Manager", "fleet"))

    def test_a_goal_arm_writes_no_fleet_registration(self):
        """The fleet-only guard: a goal manager's arm must not file a Fleet Manager record.

        Without the branch check every goal and topic manager that armed would register as
        the Fleet Manager, and `answer-path-check.py` would certify a goal session as a
        fleet one.
        """
        env = dict(os.environ, CLAUDE_CODE_SESSION_ID="sid-goal",
                   WORKER_MANAGER_STATE_DIR=self.dir)
        env.pop("SUPERVISOR_WORKER_MANAGER_DIR", None)
        env["MANAGER_LIVENESS_STATE_DIR"] = tempfile.mkdtemp()
        done = subprocess.run(
            [os.environ.get("CLAUDE_WRAPPER_BIN") or "claude-wrapper",
             "manager-liveness", "--arm", "--subject", "A Goal",
             "--branch", "goal", "--interval", "900"],
            capture_output=True, text=True, env=env,
        )
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertEqual(os.listdir(self.dir), [], "a goal arm must write no registration")

    def test_the_cli_writes_the_registration_and_exits_zero(self):
        env = dict(os.environ, CLAUDE_CODE_SESSION_ID="sid-cli", WORKER_MANAGER_STATE_DIR=self.dir)
        env.pop("SUPERVISOR_WORKER_MANAGER_DIR", None)
        done = subprocess.run(
            [sys.executable, _SCRIPT, "--vault", "v"], capture_output=True, text=True, env=env
        )
        self.assertEqual(done.returncode, 0, done.stdout + done.stderr)
        self.assertIn("registered", done.stdout)
        self.assertTrue(os.path.exists(os.path.join(self.dir, "sid-cli.json")))

    def test_the_cli_refuses_without_a_session_id(self):
        env = dict(os.environ, WORKER_MANAGER_STATE_DIR=self.dir)
        env.pop("CLAUDE_CODE_SESSION_ID", None)
        env.pop("SUPERVISOR_WORKER_MANAGER_DIR", None)
        done = subprocess.run([sys.executable, _SCRIPT], capture_output=True, text=True, env=env)
        self.assertEqual(done.returncode, 1)
        self.assertTrue(done.stdout.startswith("REFUSED\t"))
        self.assertEqual(os.listdir(self.dir), [], "a refused run must write nothing")


if __name__ == "__main__":
    unittest.main()
