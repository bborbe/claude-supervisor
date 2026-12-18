#!/usr/bin/env python3
"""Tests for scripts/standing-permission.py.

The store is a local file anything can write, so the reader's job is to trust
none of it. Every test below is a shape a hand-written or stale entry can take,
plus the guard that keeps the operator-only class out of a standing grant.
"""

import importlib.util
import json
import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

SCRIPT = Path(__file__).resolve().parents[1] / "standing-permission.py"
TIER = os.environ.get("CLAUDE_WRAPPER_BIN", "claude-wrapper")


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
            "#!/usr/bin/env python3\n"
            "import os, sys\n"
            "if 'post' in sys.argv:\n"
            "    print('ITEM_ID: ' + 'a' * 32)\n"
            "else:\n"
            "    print(os.environ.get('STANDING_TEST_POLL', 'ANSWERED: option: yes, standing'))\n",
            encoding="utf-8",
        )
        os.chmod(self.store / "ask.py", 0o755)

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
            [TIER, "permission-tier", "--tool", "Skill",
             "--input", '{"skill":"vault-cli:execute-goal"}'],
            capture_output=True,
            text=True,
        )
        self.assertEqual(0, out.returncode)
        self.assertEqual("manager", json.loads(out.stdout)["tier"])


class BashScopeTest(unittest.TestCase):
    """`check` must accept the same Bash commands the wrapper releases.

    The grant names a command SCOPE, not one exact line: the worker composes the
    command each time. These are the shapes `bashScopeMatches` releases, and the
    CLI must agree or it refuses a call the daemon would allow.
    """

    SCOPE = "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npx vitest run"

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.store = Path(self._tmp.name)
        (self.store / "ask.py").write_text(
            "#!/usr/bin/env python3\n"
            "import os, sys\n"
            "if 'post' in sys.argv:\n"
            "    print('ITEM_ID: ' + 'a' * 32)\n"
            "else:\n"
            "    print(os.environ.get('STANDING_TEST_POLL', 'ANSWERED: option: yes, standing'))\n",
            encoding="utf-8",
        )
        os.chmod(self.store / "ask.py", 0o755)
        self.key = "vitest-run-echo-sky-run-1-4"
        write_entry(
            self.store,
            self.key,
            json.dumps(
                {"key": self.key, "tool": "Bash", "input": self.SCOPE, "card_id": "7" * 32}
            ),
        )

    def tearDown(self):
        self._tmp.cleanup()

    def test_sc1_the_four_live_shapes_pass_check(self):
        """SC1: bare, `2>&1 | sed`, `2>&1 | grep | head`, and a different test file."""
        shapes = [
            self.SCOPE,
            self.SCOPE + " 2>&1 | sed -n '1,80p'",
            self.SCOPE + ' 2>&1 | grep -E "FAIL|PASS" | head -n 20',
            self.SCOPE + " src/levels/level2-3.replay.test.ts",
        ]
        for live in shapes:
            out = run("check", "--key", self.key, "--tool", "Bash", "--input", live, store=self.store)
            self.assertEqual(0, out.returncode, msg=f"{live!r} -> {out.stdout}{out.stderr}")
            self.assertIn("GRANTED", out.stdout)

    def test_sc2_a_different_command_class_is_refused(self):
        """SC2: `npm run build` against the vitest scope is refused."""
        out = run(
            "check", "--key", self.key, "--tool", "Bash",
            "--input", "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npm run build",
            store=self.store,
        )
        self.assertEqual(1, out.returncode)
        self.assertIn("not this call", out.stdout)

    def test_a_matching_prefix_with_a_write_tail_is_refused(self):
        """A naive any-tail matcher would wrongly grant this; the scope rule must not."""
        out = run(
            "check", "--key", self.key, "--tool", "Bash",
            "--input", self.SCOPE + " && echo hi",
            store=self.store,
        )
        self.assertEqual(1, out.returncode)


class BashScopeUnitTest(unittest.TestCase):
    """Direct tests of the ported matcher, independent of the classifier gate."""

    SCOPE = "cd /Users/bborbe/Documents/workspaces/echo-sky-run-improve-1-4 && npx vitest run"

    @classmethod
    def setUpClass(cls):
        spec = importlib.util.spec_from_file_location("standing_permission", SCRIPT)
        cls.mod = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(cls.mod)

    def test_exact_match(self):
        self.assertTrue(self.mod.bash_scope_matches(self.SCOPE, self.SCOPE))

    def test_word_boundary_prefix(self):
        self.assertTrue(self.mod.bash_scope_matches(self.SCOPE, self.SCOPE + " src/x.test.ts"))
        # `...runx` fuses into a different word and must not match.
        self.assertFalse(self.mod.bash_scope_matches(self.SCOPE, self.SCOPE + "x"))

    def test_read_only_filters_allowed(self):
        self.assertTrue(self.mod.bash_scope_matches(self.SCOPE, self.SCOPE + " 2>&1 | sed -n '1,80p'"))
        self.assertTrue(
            self.mod.bash_scope_matches(self.SCOPE, self.SCOPE + ' 2>&1 | grep -E "a|b" | head -n 5')
        )

    def test_write_and_separator_tails_refused(self):
        for tail in [" && rm -rf x", " ; touch x", " > out.txt", " | tee x", " | sort", " | cat"]:
            self.assertFalse(self.mod.bash_scope_matches(self.SCOPE, self.SCOPE + tail), msg=tail)

    def test_separator_suffixed_scope_refused(self):
        self.assertFalse(self.mod.bash_scope_matches(self.SCOPE + " &&", self.SCOPE + " && echo hi"))
        self.assertFalse(self.mod.bash_scope_matches(self.SCOPE + " &&", self.SCOPE + " &&"))

    def test_other_tool_is_exact(self):
        # Non-Bash stays exact: the JSON-canonicalisation path is out of scope.
        self.assertTrue(self.mod.grant_input_matches('{"a":1}', "Skill", '{"a":1}'))
        self.assertFalse(self.mod.grant_input_matches('{"a": 1}', "Skill", '{"a":1}'))


if __name__ == "__main__":
    unittest.main()


class LegacyStoreFallbackTest(unittest.TestCase):
    """The store moved off ~/.claude/state; a grant written there before the move
    must still release its call, and an explicit STANDING_PERMISSION_DIR must not
    read the legacy store."""

    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.home = Path(self._tmp.name)
        self.legacy = self.home / ".claude" / "state" / "standing-permissions"
        self.current = self.home / ".local" / "state" / "claude-supervisor" / "standing-permissions"
        (self.home / "ask.py").write_text(
            "#!/usr/bin/env python3\n"
            "import os\n"
            "print(os.environ.get('STANDING_TEST_POLL', 'ANSWERED: option: yes, standing'))\n",
            encoding="utf-8",
        )
        os.chmod(self.home / "ask.py", 0o755)

    def tearDown(self):
        self._tmp.cleanup()

    def run_default(self, *args, extra_env=None):
        env = {k: v for k, v in os.environ.items()
               if k not in ("STANDING_PERMISSION_DIR", "XDG_STATE_HOME")}
        env["HOME"] = str(self.home)
        env["STANDING_PERMISSION_ASK"] = str(self.home / "ask.py")
        env.update(extra_env or {})
        return subprocess.run(
            [sys.executable, str(SCRIPT), *args], capture_output=True, text=True, env=env,
        )

    def entry(self, card_id):
        return json.dumps({"key": "execute-goal", "card_id": card_id, "granted_at": "now",
                           "tool": "Bash", "input": "echo hi"})

    def test_check_reads_a_grant_from_the_legacy_store(self):
        write_entry(self.legacy, "execute-goal", self.entry("a" * 32))
        out = self.run_default("check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi")
        self.assertEqual(0, out.returncode)
        self.assertIn("GRANTED", out.stdout)

    def test_show_reads_a_grant_from_the_legacy_store(self):
        write_entry(self.legacy, "execute-goal", self.entry("a" * 32))
        out = self.run_default("show")
        self.assertEqual(0, out.returncode)
        self.assertIn("execute-goal", out.stdout)

    def test_the_current_store_wins_over_the_legacy_one(self):
        write_entry(self.legacy, "execute-goal", self.entry("a" * 32))
        write_entry(self.current, "execute-goal", self.entry("b" * 32))
        out = self.run_default("show", "--key", "execute-goal")
        self.assertIn("b" * 32, out.stdout)
        self.assertNotIn("a" * 32, out.stdout)

    def test_revoke_removes_a_legacy_grant(self):
        write_entry(self.legacy, "execute-goal", self.entry("a" * 32))
        out = self.run_default("revoke", "--key", "execute-goal")
        self.assertEqual(0, out.returncode)
        self.assertFalse((self.legacy / "execute-goal.json").exists())

    def test_an_explicit_store_dir_does_not_read_the_legacy_store(self):
        write_entry(self.legacy, "execute-goal", self.entry("a" * 32))
        out = self.run_default(
            "check", "--key", "execute-goal", "--tool", "Bash", "--input", "echo hi",
            extra_env={"STANDING_PERMISSION_DIR": str(self.home / "elsewhere")},
        )
        self.assertEqual(1, out.returncode)
        self.assertIn("NOT-GRANTED", out.stdout)
