#!/usr/bin/env python3
"""Tests for scripts/task-claim.py.

Covers the claim-on-slot record (Task B of [[Give Every Approved Task a Manager
Who Owns Its Start, Not Just an Assignee]]) and the two rules that make it a
claim rather than a note:

  * `claim` refuses a manager that is not the goal's live owner, and writes
    NOTHING when it does -- a claim must not move an assignee onto a manager the
    approval gate would not accept.
  * `claim` rolls the ledger entry back when the `vault-cli task set assignee`
    write fails -- a record of work that did not happen is the exact failure SC3
    exists to catch.

The ownership check and the vault write are injected (a fixture fleet + a fake
`vault-cli`) so the tests are hermetic: no live registry, no real vault.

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

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "task-claim.py")

_spec = importlib.util.spec_from_file_location("task_claim", _SCRIPT)
tc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(tc)

VAULT = "/Users/x/Documents/Obsidian/private-personal"
VAULT_NAME = "private-personal"
TASK = "Some Approved Task"
GOAL = "Some Goal"
MANAGER = "Some Goal Manager"
ROUND = "2026-11-29T10:00:00Z"


class Base(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        # LEDGER and LOCK are redirected so no test can touch the real ledger.
        self._ledger, self._lock = tc.LEDGER, tc.LOCK
        self._owns, self._assign = tc.manager_owns_goal, tc.set_assignee
        tc.LEDGER = os.path.join(self.tmp, "task-claims.json")
        tc.LOCK = tc.LEDGER + ".lock"
        self.addCleanup(self._restore)

        # Default fakes: the goal is owned, the vault write succeeds.
        self.assign_calls = []
        tc.manager_owns_goal = lambda manager, goal, vault: (True, "owned")
        tc.set_assignee = self._ok_assign

    def _restore(self):
        tc.LEDGER, tc.LOCK = self._ledger, self._lock
        tc.manager_owns_goal, tc.set_assignee = self._owns, self._assign

    def _ok_assign(self, vault, task, manager):
        self.assign_calls.append((vault, task, manager))
        return 0, ""

    def _run(self, argv):
        out, err = io.StringIO(), io.StringIO()
        saved = sys.argv
        sys.argv = ["task-claim.py"] + argv
        try:
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                try:
                    code = tc.main()
                except SystemExit as exc:
                    code = exc.code
                    if isinstance(code, str):
                        err.write(code + "\n")
                        code = 1
        finally:
            sys.argv = saved
        return code, out.getvalue(), err.getvalue()

    def claim(self, manager=MANAGER, vault=VAULT, task=TASK, goal=GOAL, round_=ROUND,
              session="mgr-session-1"):
        return self._run([
            "claim", "--vault", vault, "--task", task, "--manager", manager,
            "--goal", goal, "--round", round_, "--manager-session-id", session,
        ])

    def start(self, worker="worker-session-9", vault=VAULT, task=TASK):
        return self._run([
            "start", "--vault", vault, "--task", task, "--worker-session-id", worker,
        ])

    def release(self, vault=VAULT, task=TASK):
        return self._run(["release", "--vault", vault, "--task", task])

    def raw(self):
        # A refused claim writes nothing, so the file may not exist yet.
        try:
            with open(tc.LEDGER, encoding="utf-8") as handle:
                return json.load(handle)
        except FileNotFoundError:
            return {"version": 1, "claims": {}}

    def key(self, vault=VAULT, task=TASK):
        return tc.claim_key(vault, task)


class ClaimWritesTheRecord(Base):
    def test_a_claim_writes_every_field_and_moves_the_assignee(self):
        code, out, _ = self.claim()
        self.assertEqual(code, 0)
        entry = self.raw()["claims"][self.key()]
        self.assertEqual(entry["manager"], MANAGER)
        self.assertEqual(entry["manager_session_id"], "mgr-session-1")
        self.assertEqual(entry["goal"], GOAL)
        self.assertEqual(entry["round"], ROUND)
        self.assertIsNone(entry["worker_session_id"])
        # the vault write ran in the same invocation, with the same manager
        self.assertEqual(self.assign_calls, [(VAULT, TASK, MANAGER)])

    def test_the_key_is_vault_name_slash_task(self):
        self.claim()
        self.assertIn("%s/%s" % (VAULT_NAME, TASK), self.raw()["claims"])

    def test_the_ledger_is_written_0600(self):
        """The repo's state-file convention: 0600 at creation, not a chmod after."""
        self.claim()
        self.assertEqual(
            os.stat(tc.LEDGER).st_mode & 0o777,
            0o600,
            "a bare open() would land at the umask (typically 0644)",
        )

    def test_a_name_and_a_path_address_the_same_key(self):
        """A claim written from the path is visible from the bare name, or SC3's
        read (which passes one form) cannot see a claim written from the other."""
        self.claim(vault=VAULT)
        self.assertIn(self.key(vault=VAULT_NAME), self.raw()["claims"])
        self.assertEqual(self.key(vault=VAULT), self.key(vault=VAULT_NAME))


class RefusesAnUnownedGoal(Base):
    def test_a_dead_manager_is_refused_and_writes_nothing(self):
        tc.manager_owns_goal = lambda manager, goal, vault: (
            False, "goal %r resolves no live manager" % goal)
        code, _, err = self.claim()
        self.assertEqual(code, tc.REFUSED)
        self.assertIn("refused", err)
        self.assertEqual(self.raw()["claims"], {})
        self.assertEqual(self.assign_calls, [], "the assignee must not move on a refusal")

    def test_a_goal_owned_by_a_different_manager_is_refused(self):
        tc.manager_owns_goal = lambda manager, goal, vault: (
            False, "goal %r is owned by 'Other Manager', not %r" % (goal, manager))
        code, _, err = self.claim()
        self.assertEqual(code, tc.REFUSED)
        self.assertEqual(self.raw()["claims"], {})

    def test_an_empty_manager_is_refused(self):
        code, _, err = self.claim(manager="   ")
        self.assertEqual(code, tc.REFUSED)
        self.assertIn("manager", err)


class RollsBackWhenTheVaultWriteFails(Base):
    def test_a_failed_assignee_write_removes_the_entry(self):
        tc.set_assignee = lambda vault, task, manager: (1, "unknown field assignee")
        code, _, err = self.claim()
        self.assertEqual(code, tc.REFUSED)
        self.assertIn("vault-cli task set exited 1", err)
        self.assertEqual(
            self.raw()["claims"], {},
            "a claim whose assignee never moved must leave no record",
        )

    def test_a_failed_write_does_not_clobber_a_prior_claim(self):
        """The rollback removes THIS key only -- a sibling claim survives."""
        self.claim(task="Task A")
        tc.set_assignee = lambda vault, task, manager: (1, "boom")
        self.claim(task="Task B")
        claims = self.raw()["claims"]
        self.assertIn(self.key(task="Task A"), claims)
        self.assertNotIn(self.key(task="Task B"), claims)

    def test_a_rollback_does_not_delete_a_newer_claim_on_the_same_task(self):
        """A round that reclaimed the task between our write and our failure keeps it.

        The lock is released before the vault write, so another round can land a
        claim on the same key in that window. Popping by key alone would delete a
        live claim that belongs to someone else.
        """

        def competing_write(vault, task, manager):
            # A later round claims the task while our assignee write is in flight.
            # It must succeed on its own, so swap in the benign fake for it only.
            saved = tc.set_assignee
            tc.set_assignee = self._ok_assign
            try:
                self.claim(manager="Other Manager")
            finally:
                tc.set_assignee = saved
            return 1, "boom"

        tc.set_assignee = competing_write
        code, _, err = self.claim()
        self.assertEqual(code, tc.REFUSED)
        self.assertIn("vault-cli task set exited 1", err)
        claims = self.raw()["claims"]
        self.assertIn(self.key(), claims, "the newer claim must survive our rollback")
        self.assertEqual(claims[self.key()]["manager"], "Other Manager")


class Takeover(Base):
    def test_a_claim_by_a_new_manager_replaces_a_stale_one(self):
        self.claim(manager="Old Manager")
        code, out, _ = self.claim(manager="New Manager")
        self.assertEqual(code, 0)
        self.assertIn("took over", out)
        self.assertEqual(self.raw()["claims"][self.key()]["manager"], "New Manager")

    def test_reclaiming_preserves_a_recorded_worker_session(self):
        self.claim()
        self.start(worker="w-1")
        self.claim()
        self.assertEqual(self.raw()["claims"][self.key()]["worker_session_id"], "w-1")


class Start(Base):
    def test_start_records_the_worker_session(self):
        self.claim()
        code, out, _ = self.start(worker="worker-abc")
        self.assertEqual(code, 0)
        self.assertIn("started", out)
        self.assertEqual(self.raw()["claims"][self.key()]["worker_session_id"], "worker-abc")

    def test_start_refuses_with_no_claim(self):
        code, _, err = self.start()
        self.assertEqual(code, tc.REFUSED)
        self.assertIn("no claim", err)


class ReleaseAndList(Base):
    def test_release_removes_the_claim(self):
        self.claim()
        code, out, _ = self.release()
        self.assertEqual(code, 0)
        self.assertIn("released", out)
        self.assertEqual(self.raw()["claims"], {})

    def test_release_with_no_claim_is_a_no_op(self):
        code, out, _ = self.release()
        self.assertEqual(code, 0)
        self.assertIn("no claim", out)

    def test_list_json_carries_the_count_and_claims(self):
        self.claim()
        code, out, _ = self._run(["list", "--json"])
        self.assertEqual(code, 0)
        payload = json.loads(out)
        self.assertEqual(payload["count"], 1)
        self.assertIn(self.key(), payload["claims"])

    def test_list_renders_a_claim_and_reports_empty(self):
        code, out, _ = self._run(["list"])
        self.assertEqual(code, 0)
        self.assertIn("no claims", out)
        self.claim()
        code, out, _ = self._run(["list"])
        self.assertEqual(code, 0)
        self.assertIn(self.key(), out)
        self.assertIn(MANAGER, out)


class RefusesAnUnreadableLedger(Base):
    """An unreadable ledger is UNKNOWN, never "no claims".

    Reading a corrupt file as empty would report "no claims" for a ledger that may
    hold a live claim, and a `claim` on top of it would overwrite the file -- the
    claim silently disappearing is the exact failure SC3's cohort read exists to
    catch. Every verb refuses (exit 2) and writes nothing.
    """

    def _corrupt(self, text="{not json"):
        with open(tc.LEDGER, "w", encoding="utf-8") as handle:
            handle.write(text)

    def _bytes(self):
        with open(tc.LEDGER, encoding="utf-8") as handle:
            return handle.read()

    def test_list_refuses_and_does_not_report_no_claims(self):
        self._corrupt()
        code, out, err = self._run(["list"])
        self.assertEqual(code, tc.REFUSED)
        self.assertNotIn("no claims", out)
        self.assertIn("cannot read", err)
        self.assertEqual(self._bytes(), "{not json", "a read must not rewrite the ledger")

    def test_claim_refuses_and_leaves_the_corrupt_file_and_assignee_alone(self):
        self._corrupt()
        code, _, err = self.claim()
        self.assertEqual(code, tc.REFUSED)
        self.assertIn("cannot read", err)
        self.assertEqual(self._bytes(), "{not json")
        self.assertEqual(self.assign_calls, [], "the assignee must not move on a refusal")

    def test_start_and_release_refuse(self):
        self._corrupt()
        for argv in (
            ["start", "--vault", VAULT, "--task", TASK, "--worker-session-id", "w-1"],
            ["release", "--vault", VAULT, "--task", TASK],
        ):
            code, _, err = self._run(argv)
            self.assertEqual(code, tc.REFUSED, argv)
            self.assertIn("cannot read", err)
        self.assertEqual(self._bytes(), "{not json")

    def test_a_wrong_shape_ledger_refuses(self):
        """Parses as JSON but is not a claims map -- equally unreadable."""
        self._corrupt('{"version": 1}')
        code, out, err = self._run(["list"])
        self.assertEqual(code, tc.REFUSED)
        self.assertNotIn("no claims", out)
        self.assertIn("not a claims map", err)

    def test_an_absent_ledger_is_empty_not_unreadable(self):
        """The positive control: no file is genuinely "nothing claimed yet"."""
        self.assertFalse(os.path.exists(tc.LEDGER))
        code, out, _ = self._run(["list"])
        self.assertEqual(code, 0)
        self.assertIn("no claims", out)


if __name__ == "__main__":
    unittest.main()
