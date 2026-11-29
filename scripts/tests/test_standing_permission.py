#!/usr/bin/env python3
"""Tests for scripts/standing-permission.py.

The store is a local file anything can write, so the reader's job is to trust
none of it. Every test below is a shape a hand-written or stale entry can take,
plus the guard that keeps the operator-only class out of a standing grant.
"""

import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "standing-permission.py"
TIER = Path(__file__).resolve().parents[1] / "permission-tier.py"


def run(*args, store: Path, poll: str | None = None):
    """Run the script against a temp store, with a stub standing in for attention-ask.py.

    The stub prints `ANSWERED: yes, standing` by default, so a stored entry is
    provenance-clean; `poll=` overrides it to simulate an open, declined or
    unreachable card.
    """
    env = dict(
        os.environ,
        STANDING_PERMISSION_DIR=str(store),
        STANDING_PERMISSION_ASK=str(store / "ask.py"),
    )
    if poll is not None:
        env["STANDING_TEST_POLL"] = poll
    return subprocess.run(
        [sys.executable, str(SCRIPT), *args],
        capture_output=True,
        text=True,
        env=env,
    )


def write_entry(store: Path, name: str, body: str) -> Path:
    store.mkdir(parents=True, exist_ok=True)
    path = store / f"{name}.json"
    path.write_text(body, encoding="utf-8")
    return path


class StandingPermissionTest(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.store = Path(self._tmp.name)
        (self.store / "ask.py").write_text(
            "import os, sys\n"
            "if 'post' in sys.argv:\n"
            "    print('ITEM_ID: ' + 'a' * 32)\n"
            "else:\n"
            "    print(os.environ.get('STANDING_TEST_POLL', 'ANSWERED: option: yes, standing'))\n",
            encoding="utf-8",
        )

    def tearDown(self):
        self._tmp.cleanup()

    def test_check_without_entry_is_not_granted(self):
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi", store=self.store)
        self.assertEqual(1, out.returncode)
        self.assertIn("NOT-GRANTED", out.stdout)

    def test_request_of_an_operator_only_form_writes_nothing(self):
        out = run(
            "request", "--key", "bad", "--tool", "Bash", "--input", "cat ~/.netrc",
            store=self.store,
        )
        self.assertEqual(2, out.returncode)
        self.assertIn("operator-only form: secret", out.stdout)
        self.assertEqual([], list(self.store.glob("*.json")))

    def test_check_honours_a_valid_entry(self):
        write_entry(
            self.store,
            "execute-goal",
            json.dumps({"key": "execute-goal", "card_id": "a" * 32, "granted_at": "now",
                        "tool": "Bash", "input": "echo hi"}),
        )
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi", store=self.store)
        self.assertEqual(0, out.returncode)
        self.assertIn("GRANTED", out.stdout)

    def test_check_ignores_a_key_that_disagrees_with_the_filename(self):
        write_entry(
            self.store,
            "execute-goal",
            json.dumps({"key": "other", "card_id": "a" * 32}),
        )
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi", store=self.store)
        self.assertEqual(1, out.returncode)
        self.assertIn("NOT-GRANTED", out.stdout)

    def test_check_ignores_unreadable_json(self):
        write_entry(self.store, "execute-goal", "{not json")
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi", store=self.store)
        self.assertEqual(1, out.returncode)

    def test_check_ignores_an_entry_without_a_card_id(self):
        write_entry(self.store, "execute-goal", json.dumps({"key": "execute-goal"}))
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi", store=self.store)
        self.assertEqual(1, out.returncode)

    def test_check_refuses_a_stored_grant_for_an_operator_only_call(self):
        write_entry(
            self.store,
            "secret-read",
            json.dumps({"key": "secret-read", "card_id": "b" * 32}),
        )
        out = run(
            "check", "--key", "secret-read", "--tool", "Bash", "--input", "cat ~/.netrc",
            store=self.store,
        )
        self.assertEqual(1, out.returncode)
        self.assertIn("operator-only form: secret", out.stdout)

    def test_grant_is_key_scoped(self):
        write_entry(
            self.store,
            "plan-goal",
            json.dumps({"key": "plan-goal", "card_id": "d" * 32}),
        )
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi", store=self.store)
        self.assertEqual(1, out.returncode)
        self.assertIn("NOT-GRANTED", out.stdout)

    def test_grant_is_call_scoped(self):
        write_entry(
            self.store,
            "execute-goal",
            json.dumps(
                {
                    "key": "execute-goal",
                    "tool": "Skill",
                    "input": '{"skill":"vault-cli:execute-goal"}',
                    "card_id": "e" * 32,
                }
            ),
        )
        out = run(
            "check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi",
            store=self.store,
        )
        self.assertEqual(1, out.returncode)
        self.assertIn("not this call", out.stdout)
        self.assertTrue((self.store / "execute-goal.json").exists())

    def test_grant_matches_the_call_it_was_asked_for(self):
        write_entry(
            self.store,
            "execute-goal",
            json.dumps(
                {
                    "key": "execute-goal",
                    "tool": "Skill",
                    "input": '{"skill":"vault-cli:execute-goal"}',
                    "card_id": "f" * 32,
                }
            ),
        )
        out = run(
            "check", "--key", "execute-goal", "--tool", "Skill",
            "--input", '{"skill":"vault-cli:execute-goal"}',
            store=self.store,
        )
        self.assertEqual(0, out.returncode)
        self.assertIn("GRANTED", out.stdout)

    def test_check_refuses_a_hand_written_entry_whose_card_is_open(self):
        """The provenance binding: a store file alone is not an operator answer."""
        write_entry(
            self.store,
            "execute-goal",
            json.dumps({"key": "execute-goal", "card_id": "1" * 32}),
        )
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi",
                  store=self.store, poll="OPEN")
        self.assertEqual(1, out.returncode)
        self.assertIn("not an operator answer", out.stdout)

    def test_check_refuses_a_card_answered_no(self):
        write_entry(
            self.store,
            "execute-goal",
            json.dumps({"key": "execute-goal", "card_id": "2" * 32}),
        )
        out = run("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi",
                  store=self.store, poll="ANSWERED: option: no")
        self.assertEqual(1, out.returncode)
        self.assertIn("not an operator answer", out.stdout)

    def test_request_pending_does_not_release(self):
        out = run(
            "request", "--key", "execute-goal", "--tool", "Skill",
            "--input", '{"skill":"vault-cli:execute-goal"}',
            store=self.store, poll="OPEN",
        )
        self.assertEqual(3, out.returncode)
        self.assertIn("PENDING", out.stdout)
        self.assertFalse((self.store / "execute-goal.json").exists())

    def test_half_specified_check_is_refused(self):
        """`--tool` without `--input` must not reach a release: it is an argparse refusal."""
        write_entry(
            self.store,
            "execute-goal",
            json.dumps({"key": "execute-goal", "card_id": "3" * 32}),
        )
        out = run("check", "--key", "execute-goal", "--tool", "Skill", store=self.store)
        self.assertEqual(2, out.returncode)
        self.assertIn("required", out.stderr)
        self.assertNotIn("GRANTED", out.stdout)

    def test_resume_polls_an_existing_card_and_grants(self):
        out = run(
            "request", "--key", "execute-goal", "--tool", "Skill",
            "--input", '{"skill":"vault-cli:execute-goal"}',
            "--resume", "4" * 32, store=self.store,
        )
        self.assertEqual(0, out.returncode)
        self.assertIn("GRANTED", out.stdout)
        grant = json.loads((self.store / "execute-goal.json").read_text())
        self.assertEqual("4" * 32, grant["card_id"])

    def test_request_reuses_an_existing_grant_without_posting(self):
        """Ask-once is cross-session: a live grant means no second card."""
        write_entry(
            self.store,
            "execute-goal",
            json.dumps(
                {
                    "key": "execute-goal",
                    "tool": "Skill",
                    "input": '{"skill":"vault-cli:execute-goal"}',
                    "card_id": "5" * 32,
                }
            ),
        )
        out = run(
            "request", "--key", "execute-goal", "--tool", "Skill",
            "--input", '{"skill":"vault-cli:execute-goal"}', store=self.store,
        )
        self.assertEqual(0, out.returncode)
        self.assertIn("(existing)", out.stdout)
        self.assertNotIn("POSTED", out.stdout)

    def test_revoke_refuses_a_traversing_key(self):
        """`revoke --key ../../settings` must not resolve outside the store."""
        out = run("revoke", "--key", "../../settings", store=self.store)
        self.assertEqual(2, out.returncode)
        self.assertIn("REFUSED", out.stdout)

    def test_show_refuses_a_traversing_key(self):
        out = run("show", "--key", "../../settings", store=self.store)
        self.assertEqual(2, out.returncode)
        self.assertIn("REFUSED", out.stdout)

    def test_revoke_removes_the_entry(self):
        write_entry(
            self.store,
            "execute-goal",
            json.dumps({"key": "execute-goal", "card_id": "c" * 32}),
        )
        out = run("revoke", "--key", "execute-goal", store=self.store)
        self.assertEqual(0, out.returncode)
        self.assertFalse((self.store / "execute-goal.json").exists())

    def test_show_reports_none_on_an_empty_store(self):
        out = run("show", store=self.store)
        self.assertEqual(0, out.returncode)
        self.assertIn("NONE", out.stdout)

    def test_invalid_key_is_refused(self):
        out = run("check", "--key", "../escape", "--tool", "Bash", "--input", "echo hi", store=self.store)
        self.assertEqual(2, out.returncode)
        self.assertIn("REFUSED", out.stdout)


class ClassifierPremiseTest(unittest.TestCase):
    """The grant's eligibility rests on the classifier's own verdict."""

    def test_execute_goal_is_a_manager_tier_call(self):
        out = subprocess.run(
            [sys.executable, str(TIER), "--tool", "Skill",
             "--input", '{"skill":"vault-cli:execute-goal"}'],
            capture_output=True,
            text=True,
        )
        self.assertEqual(0, out.returncode)
        self.assertEqual("manager", json.loads(out.stdout)["tier"])


if __name__ == "__main__":
    unittest.main()
