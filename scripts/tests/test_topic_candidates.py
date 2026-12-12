#!/usr/bin/env python3
"""Tests for scripts/topic-candidates.py.

The defect these pin: the leg's population was filtered on `claude_session_id`, the field
the stood-down handover clears, so a handed-over topic page dropped out and no replacement
manager was ever opened for it. These tests hand the selector a topic page carrying **no**
session id and assert it is still a candidate — the case the pre-fix heredoc dropped.

The verdicts are injected rather than manufactured: a fabricated session id answers
`UNKNOWN`, never the `no-session` a handed-over page reads, so a test that faked one would
be asserting a state the instrument does not produce.
"""

import importlib.util
import os
import pathlib
import tempfile
import types
import unittest

_HERE = pathlib.Path(__file__).resolve().parent


def load():
    spec = importlib.util.spec_from_file_location(
        "topic_candidates", str(_HERE.parent / "topic-candidates.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


TOPIC_PAGE = """---
page_type: topic
status: in_progress
phase: execution
{session}---
Tags: [[Topic]]
"""


def verdict(reason, verdict_word="not-owner"):
    return types.SimpleNamespace(verdict=verdict_word, reason=reason)


class CandidatesTest(unittest.TestCase):
    def setUp(self):
        self.mod = load()
        self._tmp = tempfile.TemporaryDirectory()
        self.vault = pathlib.Path(self._tmp.name)
        (self.vault / "23 Topics").mkdir()

    def tearDown(self):
        self._tmp.cleanup()

    def topic(self, name, session=""):
        """Write a topic page; `session` is a raw frontmatter line, empty for none."""
        line = f"claude_session_id: {session}\n" if session else ""
        path = self.vault / "23 Topics" / f"{name}.md"
        path.write_text(TOPIC_PAGE.format(session=line), encoding="utf-8")
        return path

    def select(self, reason, verdict_word="not-owner", ladder=None):
        return self.mod.candidates(
            str(self.vault), "23 Topics", "ladder.py",
            of_page=lambda fm, subject, branch="goal", vault="": verdict(reason, verdict_word),
            ladder=ladder or (lambda *a: "open\n  / lapsed-managers"),
        )

    # -- the defect ---------------------------------------------------------

    def test_handed_over_page_is_a_candidate(self):
        """No session id + `no-session` is exactly what a handed-over page reads."""
        self.topic("Handed Over Topic")
        rows = self.select("no-session")
        self.assertEqual([name for name, _ in rows], ["Handed Over Topic"])

    def test_the_resolver_is_asked_about_a_page_carrying_no_session(self):
        """The field is never a prefilter — the resolver sees the page either way."""
        self.topic("Handed Over Topic")
        asked = []

        def of_page(fm, subject, branch="goal", vault=""):
            asked.append(subject)
            return verdict("no-session")

        self.mod.candidates(str(self.vault), "23 Topics", "ladder.py",
                            of_page=of_page, ladder=lambda *a: "open")
        self.assertIn("Handed Over Topic", asked)

    # -- the non-regression -------------------------------------------------

    def test_stopped_topic_is_excluded(self):
        """A deliberate stand-down is never re-opened — it must not even be a candidate."""
        self.topic("Stopped Topic", session="11111111-1111-4111-8111-111111111111")
        self.assertEqual(self.select("loop-stopped"), [])

    # -- behaviour preserved ------------------------------------------------

    def test_live_owner_is_still_listed(self):
        """`jump` rows exist so the operator is told where a live manager is."""
        self.topic("Live Topic", session="22222222-2222-4222-8222-222222222222")
        rows = self.select("live-armed", "owner")
        self.assertEqual([name for name, _ in rows], ["Live Topic"])

    def test_dotfiles_are_skipped(self):
        self.topic(".hidden")
        self.assertEqual(self.select("no-session"), [])

    def test_ladder_head_is_flattened_onto_one_tabbed_line(self):
        self.topic("Some Topic")
        rows = self.select("no-session", ladder=lambda *a: "open\n  / lapsed-managers")
        self.assertEqual(rows, [("Some Topic", "open\n  / lapsed-managers")])


class ResolveDirectory(unittest.TestCase):
    """`resolve_directory` reads the topics folder through the Go resolver now.

    The two defects pinned here are the ones a re-point can introduce: a wrapper
    invoked by BARE NAME does not resolve under the launchd PATH the keep-alive
    tick runs with, and an uncaught `OSError` there aborts the whole selection leg
    instead of reporting a problem the caller prints.
    """

    def setUp(self):
        self.mod = load()
        self._saved = (self.mod.WRAPPER, self.mod.subprocess.run)
        self.addCleanup(self.restore)

    def restore(self):
        self.mod.WRAPPER, self.mod.subprocess.run = self._saved

    def test_the_wrapper_is_an_absolute_path(self):
        """A bare name is the regression: it fails under the tick's launchd PATH."""
        self.assertTrue(
            os.path.isabs(self.mod.WRAPPER),
            f"WRAPPER must be absolute, got {self.mod.WRAPPER!r}",
        )

    def test_a_missing_wrapper_is_a_reported_problem_not_a_crash(self):
        def boom(*args, **kwargs):
            raise FileNotFoundError(2, "No such file or directory")

        self.mod.subprocess.run = boom
        directory, problem = self.mod.resolve_directory("/some/vault", "")
        self.assertEqual(directory, "")
        self.assertIn("could not be run", problem)

    def test_a_resolved_folder_is_split_from_the_first_field(self):
        class Result:
            stdout = "/v/23 Topics|/v/24 Goals|/v/25 Tasks|private-personal\n"

        captured = {}

        def fake(argv, **kwargs):
            captured["argv"] = argv
            return Result()

        self.mod.subprocess.run = fake
        directory, problem = self.mod.resolve_directory("/some/vault", "")
        self.assertEqual(directory, "/v/23 Topics")
        self.assertEqual(problem, "")
        self.assertEqual(captured["argv"][0], self.mod.WRAPPER)
        self.assertEqual(captured["argv"][1], "resolve-folders")
        self.assertIn("--require", captured["argv"])

    def test_an_unknown_answer_is_reported(self):
        class Result:
            stdout = "UNKNOWN vault 'x' does not configure topics_dir\n"

        self.mod.subprocess.run = lambda *a, **k: Result()
        directory, problem = self.mod.resolve_directory("/some/vault", "")
        self.assertEqual(directory, "")
        self.assertIn("UNKNOWN", problem)

    def test_an_explicit_directory_short_circuits(self):
        self.mod.subprocess.run = lambda *a, **k: self.fail("the resolver was invoked")
        self.assertEqual(
            self.mod.resolve_directory("/some/vault", "/explicit/topics"),
            ("/explicit/topics", ""),
        )


if __name__ == "__main__":
    unittest.main()
