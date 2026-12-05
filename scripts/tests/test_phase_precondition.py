"""phase-precondition.py: the loop's arm / run-gate / refuse verdict for a subject page.

The load-bearing cases are the negatives. A change that ran the gate on EVERY subject
below `execution` — flagged or not — would pass any test that only checked the flagged
path, so each refusal the rule keeps (unflagged, agent-flagged, unattributed, absent
phase) is its own case, on both branches.
"""
import importlib.util
import os
import pathlib
import subprocess
import sys
import tempfile
import unittest

SCRIPT = pathlib.Path(__file__).resolve().parent.parent / "phase-precondition.py"
spec = importlib.util.spec_from_file_location("phase_precondition", SCRIPT)
phase_precondition = importlib.util.module_from_spec(spec)
spec.loader.exec_module(phase_precondition)


def page(**fields):
    body = "".join("%s: %s\n" % (key, value) for key, value in fields.items())
    return "---\n%s---\nTags: [[Goal]]\n" % body


class VerdictTest(unittest.TestCase):
    def check(self, text, expected, branch="goal"):
        block = phase_precondition.frontmatter(text)
        self.assertEqual(phase_precondition.verdict(block, branch)[0], expected, text)

    def test_execution_arms_flagged_or_not(self):
        for branch in ("goal", "topic"):
            self.check(page(phase="execution"), "arm", branch)
            self.check(page(phase="execution", flag="true", flag_set_by="agent"), "arm", branch)

    def test_operator_flag_runs_the_gate_below_execution(self):
        for branch in ("goal", "topic"):
            for phase in ("todo", "planning"):
                for actor in ("operator", "legacy"):
                    self.check(page(phase=phase, flag="true", flag_set_by=actor), "run-gate", branch)

    def test_unflagged_subject_keeps_the_refusal(self):
        for branch in ("goal", "topic"):
            for phase in ("todo", "planning"):
                self.check(page(phase=phase), "refuse", branch)
                self.check(page(phase=phase, flag="false", flag_set_by="operator"), "refuse", branch)

    def test_agent_set_or_unattributed_flag_refuses(self):
        for branch in ("goal", "topic"):
            self.check(page(phase="planning", flag="true", flag_set_by="agent"), "refuse", branch)
            self.check(page(phase="planning", flag="true", flag_set_by="unknown"), "refuse", branch)
            self.check(page(phase="todo", flag="true"), "refuse", branch)

    def test_absent_or_terminal_phase_refuses_even_when_flagged(self):
        flagged = {"flag": "true", "flag_set_by": "operator"}
        self.check(page(**flagged), "refuse")
        self.check(page(phase="done", **flagged), "refuse")
        self.check(page(phase="human_review", **flagged), "refuse")

    def test_unreadable_page_refuses(self):
        self.check("no frontmatter here\n", "refuse")
        self.assertEqual(phase_precondition.verdict(None, "goal"), ("refuse", None))

    def test_crlf_and_case_are_normalised(self):
        text = page(phase="Planning", flag="true", flag_set_by="operator").replace("\n", "\r\n")
        self.check(text, "run-gate")
        self.check(page(phase="EXECUTION"), "arm")


class CliTest(unittest.TestCase):
    def run_cli(self, text, branch):
        with tempfile.TemporaryDirectory() as tmp:
            path = os.path.join(tmp, "Subject.md")
            with open(path, "w", encoding="utf-8") as handle:
                handle.write(text)
            out = subprocess.run(
                [sys.executable, str(SCRIPT), "--page", path, "--branch", branch],
                capture_output=True, text=True, check=True,
            )
        return out.stdout.strip()

    def test_prints_one_line_naming_the_level_gate(self):
        self.assertEqual(
            self.run_cli(page(phase="planning", flag="true", flag_set_by="operator"), "goal"),
            "verdict=run-gate phase=planning gate=/vault-cli:execute-goal",
        )
        self.assertEqual(
            self.run_cli(page(phase="todo"), "topic"),
            "verdict=refuse phase=todo gate=/vault-cli:execute-topic",
        )

    def test_missing_page_refuses_rather_than_failing(self):
        out = subprocess.run(
            [sys.executable, str(SCRIPT), "--page", "/nonexistent/Subject.md", "--branch", "goal"],
            capture_output=True, text=True, check=True,
        )
        self.assertEqual(out.stdout.strip(), "verdict=refuse phase=none gate=/vault-cli:execute-goal")


if __name__ == "__main__":
    unittest.main()
