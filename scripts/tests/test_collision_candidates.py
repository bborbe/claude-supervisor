#!/usr/bin/env python3
"""Tests for scripts/collision-candidates.py.

Covers the collision-candidate comparison: a pair is a candidate only when the
two task bodies name the same concrete artifact (same repo + same PR, or the
same Deployment/StatefulSet/topic/queue). A shared subject alone -- a shared
repo with different PRs, overlapping distinctive name tokens, or a shared
parent goal -- is not a collision.

The paired negative/positive control is deliberate: the same run holds a
false-positive pair (token-only) and a true-positive pair (same repo + same
PR), so a filter that emits nothing and a filter that emits everything both
fail.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import re
import subprocess
import sys
import tempfile
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "collision-candidates.py")

_spec = importlib.util.spec_from_file_location("collision_candidates", _SCRIPT)
cc = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(cc)


def task_file(directory, name, frontmatter="", body=""):
    path = os.path.join(directory, name)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(f"---\n{frontmatter}\n---\n{body}\n")
    return path


class Comparison(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.dir = self._tmp.name
        self.addCleanup(self._tmp.cleanup)

    def pairs(self, tasks):
        """tasks: [(name, frontmatter, body)] -> rendered candidate rows."""
        sessions = []
        for name, frontmatter, body in tasks:
            path = task_file(self.dir, name + ".md", frontmatter, body)
            sessions.append((name, path))
        return cc.find_candidates(sessions)

    def test_name_token_only_pair_is_not_a_candidate(self):
        """False positive: two sessions matched only on a distinctive token."""
        found = self.pairs([
            ("Update-Go Alpha", "", "Bump the update-go module for alpha."),
            ("Update-Go Beta", "", "Bump the update-go module for beta."),
        ])
        self.assertEqual(found, [])

    def test_shared_parent_goal_only_is_not_a_candidate(self):
        """A shared parent goal in `goals:` is a prior, not a collision."""
        goal = "goals:\n    - '[[Leverage Autonomous Agents]]'"
        found = self.pairs([
            ("Alpha Task", goal, "No artifact named here."),
            ("Beta Task", goal, "No artifact named here either."),
        ])
        self.assertEqual(found, [])

    def test_same_repo_different_pr_is_not_a_candidate(self):
        """A shared repo alone is a shared subject, not the same artifact."""
        found = self.pairs([
            ("Alpha Task", "", "`bborbe/attention-controller` PR #588 changes pkg/attention-item.go."),
            ("Beta Task", "", "`bborbe/attention-controller` PR #589 changes pkg/pane-carrier.go."),
        ])
        self.assertEqual(found, [])

    def test_same_repo_same_pr_is_a_candidate(self):
        """True positive: same repo + same PR number."""
        found = self.pairs([
            ("Alpha Task", "", "`bborbe/attention-controller` PR #588 changes pkg/attention-item.go."),
            ("Beta Task", "", "Follow-up on `bborbe/attention-controller` PR #588 in the board view."),
        ])
        self.assertEqual(len(found), 1)
        self.assertEqual(found[0], ("Alpha Task", "Beta Task", ["bborbe/attention-controller#588"]))

    def test_github_pull_url_is_the_same_artifact(self):
        found = self.pairs([
            ("Alpha Task", "", "See [PR #588](https://github.com/bborbe/attention-controller/pull/588)."),
            ("Beta Task", "", "bborbe/attention-controller#588 is the PR under review."),
        ])
        self.assertEqual(len(found), 1)
        self.assertEqual(found[0][2], ["bborbe/attention-controller#588"])

    def test_same_deployment_is_a_candidate(self):
        found = self.pairs([
            ("Alpha Task", "", "Restart Deployment attention-controller on nuke."),
            ("Beta Task", "", "Deployment attention-controller logs show the error."),
        ])
        self.assertEqual(len(found), 1)
        self.assertIn("Deployment attention-controller", found[0][2])

    def test_same_statefulset_is_a_candidate(self):
        found = self.pairs([
            ("Alpha Task", "", "Scale StatefulSet kafka-broker to three replicas."),
            ("Beta Task", "", "StatefulSet kafka-broker is crash-looping."),
        ])
        self.assertEqual(len(found), 1)
        self.assertIn("StatefulSet kafka-broker", found[0][2])

    def test_paired_control_in_one_run(self):
        """False-positive pair and true-positive pair in the same input.

        The token-only pair must produce no row while the same-repo + same-PR
        pair produces exactly one -- a suppress-all or emit-all filter fails.
        """
        found = self.pairs([
            ("Update-Go Alpha", "", "Bump the update-go module for alpha."),
            ("Update-Go Beta", "", "Bump the update-go module for beta."),
            ("Alpha Task", "", "`bborbe/attention-controller` PR #588 changes pkg/attention-item.go."),
            ("Beta Task", "", "Follow-up on `bborbe/attention-controller` PR #588 in the board view."),
        ])
        self.assertEqual(len(found), 1)
        self.assertEqual(found[0][2], ["bborbe/attention-controller#588"])

    def test_same_topic_is_a_candidate(self):
        found = self.pairs([
            ("Alpha Task", "", "The Topic alerts-fire Queue carries the event."),
            ("Beta Task", "", "The Topic alerts-fire Queue is backed up."),
        ])
        self.assertEqual(len(found), 1)
        self.assertIn("Topic alerts-fire", found[0][2])

    def test_same_queue_is_a_candidate(self):
        found = self.pairs([
            ("Alpha Task", "", "Drain Queue attention-events before restart."),
            ("Beta Task", "", "Queue attention-events is growing."),
        ])
        self.assertEqual(len(found), 1)
        self.assertIn("Queue attention-events", found[0][2])

    def test_bare_pr_attaches_to_sole_repo(self):
        found = self.pairs([
            ("Alpha Task", "", "`bborbe/attention-controller` is the repo. PR #588 adds the view."),
            ("Beta Task", "", "PR #588 in `bborbe/attention-controller` is reviewed."),
        ])
        self.assertEqual(len(found), 1)
        self.assertEqual(found[0][2], ["bborbe/attention-controller#588"])

    def test_bare_pr_does_not_attach_when_two_repos_are_named(self):
        found = self.pairs([
            ("Alpha Task", "", "`bborbe/vault-ui` and `bborbe/attention-controller`. PR #588."),
            ("Beta Task", "", "PR #588."),
        ])
        self.assertEqual(found, [])

    def test_branch_prefix_is_not_a_repo(self):
        """`fix/board-arrival-order` is a branch, not an owner/repo slug."""
        found = self.pairs([
            ("Alpha Task", "", "Branch fix/board-arrival-order. PR #588."),
            ("Beta Task", "", "Branch fix/board-arrival-order. PR #588."),
        ])
        self.assertEqual(found, [])

    def test_artifact_stopword_is_not_an_artifact(self):
        """`Deployment is broken` is prose, not a deployment named `is`."""
        found = self.pairs([
            ("Alpha Task", "", "Deployment is broken after the restart."),
            ("Beta Task", "", "Deployment is broken again."),
        ])
        self.assertEqual(found, [])

    def test_multi_repo_line_pairs_pr_with_nearest_repo(self):
        """`vault-ui PR #401 vs attention-controller PR #589` attaches each PR to its repo."""
        found = self.pairs([
            ("Alpha Task", "", "`bborbe/vault-ui` PR #401 vs `bborbe/attention-controller` PR #589."),
            ("Beta Task", "", "`bborbe/attention-controller` PR #401 is unrelated."),
        ])
        self.assertEqual(found, [])

    def test_lowercase_topic_artifact_is_a_candidate(self):
        found = self.pairs([
            ("Alpha Task", "", "The topic alerts-fire is lagging."),
            ("Beta Task", "", "topic alerts-fire needs a partition bump."),
        ])
        self.assertEqual(len(found), 1)
        self.assertIn("topic alerts-fire", found[0][2])

    def test_lowercase_prose_word_is_not_an_artifact(self):
        found = self.pairs([
            ("Alpha Task", "", "The topic page exists under the vault."),
            ("Beta Task", "", "The topic page is absent."),
        ])
        self.assertEqual(found, [])

    def test_trailing_period_is_not_part_of_artifact_name(self):
        found = self.pairs([
            ("Alpha Task", "", "Deployment attention-controller is down."),
            ("Beta Task", "", "Restart Deployment attention-controller."),
        ])
        self.assertEqual(len(found), 1)
        self.assertIn("Deployment attention-controller", found[0][2])

    def test_trailing_period_on_repo_is_ignored(self):
        found = self.pairs([
            ("Alpha Task", "", "PR #588 in bborbe/attention-controller."),
            ("Beta Task", "", "`bborbe/attention-controller` PR #588."),
        ])
        self.assertEqual(len(found), 1)
        self.assertEqual(found[0][2], ["bborbe/attention-controller#588"])

    def test_github_pull_url_not_repaired_with_other_repo_on_line(self):
        found = self.pairs([
            ("Alpha Task", "", "`bborbe/vault-ui` see https://github.com/bborbe/attention-controller/pull/588"),
            ("Beta Task", "", "`bborbe/vault-ui` PR #588 is a different change."),
        ])
        self.assertEqual(found, [])

    def test_empty_input_yields_no_candidates(self):
        self.assertEqual(self.pairs([]), [])

    def test_single_session_yields_no_candidates(self):
        found = self.pairs([
            ("Alpha Task", "", "`bborbe/attention-controller` PR #588."),
        ])
        self.assertEqual(found, [])


class Parsing(unittest.TestCase):
    def test_common_words_do_not_form_a_token_subject(self):
        """Generic words in titles are not distinctive tokens."""
        tokens = cc.distinctive_tokens("Fix the Build for the Project")
        self.assertNotIn("the", tokens)
        self.assertNotIn("for", tokens)

    def test_distinctive_token_is_kept(self):
        self.assertIn("update-go", cc.distinctive_tokens("Update-Go Module Bump"))

    def test_parent_goals_read_from_frontmatter(self):
        block = "goals:\n    - '[[Goal One]]'\n    - '[[Goal Two]]'"
        self.assertEqual(cc.parent_goals(block), {"Goal One", "Goal Two"})


def step_2c_section():
    reader = os.path.join(
        os.path.dirname(_HERE), "..", "agents", "fleet-sweep-reader.md"
    )
    with open(reader, encoding="utf-8") as handle:
        text = handle.read()
    start = text.index("Collision candidates (Step 2c)")
    end = text.find("\n7. ", start)
    return text[start:end if end != -1 else None]


class Wiring(unittest.TestCase):
    def test_step_2c_invokes_the_script(self):
        """The shipped reader prompt must call this script, not restate the rule."""
        section = step_2c_section()
        self.assertIn("collision-candidates.py --stdin", section)
        self.assertIn("printf '%s\\t%s\\n'", section)


class CommandLine(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.dir = self._tmp.name
        self.addCleanup(self._tmp.cleanup)
        self.a = task_file(
            self.dir, "Alpha Task.md", "",
            "`bborbe/attention-controller` PR #588 changes pkg/attention-item.go.",
        )
        self.b = task_file(
            self.dir, "Beta Task.md", "",
            "Follow-up on `bborbe/attention-controller` PR #588 in the board view.",
        )

    def run_script(self, stdin_text=None, args=()):
        args = list(args)
        if stdin_text is not None and "--stdin" not in args:
            args = ["--stdin", *args]
        return subprocess.run(
            [sys.executable, _SCRIPT, *args],
            input=stdin_text,
            capture_output=True,
            text=True,
            check=False,
        )

    def test_stdin_tsv_input_prints_candidate_row(self):
        proc = self.run_script(stdin_text=f"Alpha Task\t{self.a}\nBeta Task\t{self.b}\n")
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("Alpha Task ↔ Beta Task", proc.stdout)
        self.assertIn("bborbe/attention-controller#588", proc.stdout)

    def test_task_flags_input_prints_candidate_row(self):
        proc = self.run_script(args=["--task", f"Alpha Task={self.a}", "--task", f"Beta Task={self.b}"])
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("Alpha Task ↔ Beta Task", proc.stdout)

    def test_json_output(self):
        proc = self.run_script(
            stdin_text=f"Alpha Task\t{self.a}\nBeta Task\t{self.b}\n",
            args=["--json"],
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        rows = json.loads(proc.stdout)
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["a"], "Alpha Task")
        self.assertEqual(rows[0]["b"], "Beta Task")
        self.assertEqual(rows[0]["artifacts"], ["bborbe/attention-controller#588"])

    def test_unreadable_task_file_fails_loud(self):
        proc = self.run_script(
            stdin_text=f"Alpha Task\t{self.a}\nMissing Task\t{os.path.join(self.dir, 'nope.md')}\n",
        )
        self.assertEqual(proc.returncode, 2)
        self.assertIn("UNKNOWN", proc.stdout)

    def test_malformed_stdin_line_fails_loud(self):
        proc = self.run_script(stdin_text=f"Alpha Task {self.a}\n")
        self.assertEqual(proc.returncode, 2)
        self.assertIn("UNKNOWN", proc.stdout)

    def test_documented_printf_command_passes_real_tabs(self):
        """The Step 2c command must emit a real tab, not the literal `\\t`."""
        section = step_2c_section()
        found = re.search(r"printf '([^']+)'", section)
        self.assertIsNotNone(found, "Step 2c documents a printf command")
        fmt = found.group(1)
        proc = subprocess.run(
            [
                "bash",
                "-c",
                f"""printf '{fmt}' "Alpha Task" "{self.a}" "Beta Task" "{self.b}" | python3 "{_SCRIPT}" --stdin""",
            ],
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)
        self.assertIn("Alpha Task ↔ Beta Task", proc.stdout)

    def test_task_flag_without_equals_fails_loud(self):
        proc = self.run_script(args=["--task", "Alpha Task"])
        self.assertEqual(proc.returncode, 2)
        self.assertIn("UNKNOWN", proc.stdout)

    def test_argparse_error_prints_unknown(self):
        proc = self.run_script(args=["--no-such-flag"])
        self.assertEqual(proc.returncode, 2)
        self.assertIn("UNKNOWN", proc.stdout)


if __name__ == "__main__":
    unittest.main()
