#!/usr/bin/env python3
"""Tests for scripts/session-scope.py.

The module answers one question — does this session's page belong to the asking manager's
goal? — and every case here pins a way it could answer wrongly. The dangerous direction is
always the same: excluding a gate the manager EXISTS to see, or excluding on a read that
failed. Each test therefore carries a positive and a negative control where the distinction
matters.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import tempfile
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "session-scope.py")

_spec = importlib.util.spec_from_file_location("session_scope", _SCRIPT)
ss = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ss)

#: The real `owner.py`, for its `## Goals` parser only — never for a verdict.
_OWNER_SPEC = importlib.util.spec_from_file_location(
    "owner_real", os.path.join(os.path.dirname(_HERE), "owner.py"))
_REAL_OWNER = importlib.util.module_from_spec(_OWNER_SPEC)
_OWNER_SPEC.loader.exec_module(_REAL_OWNER)


class _Verdict:
    """What `owner.verdict_of` hands back: a verdict, a reason, the two facts."""

    def __init__(self, verdict, reason):
        self.verdict, self.reason = verdict, reason
        self.session, self.loop, self.session_id, self.detail = "LIVE", "OK", "", ""

    def describe(self):
        return f"session {self.session}, loop {self.loop}"


class _OwnerStub:
    """`scripts/owner.py` as the scope tests need it: a verdict, no probes.

    ⚠️ Injected, never left live. The real resolver spawns `liveness-oracle.py` and
    `manager-liveness.py`, so an unstubbed `load()` would read this machine's state — a test
    whose result depends on whether a real goal happens to be armed asserts nothing.

    ⚠️ **`declared_goals` delegates to the REAL parser, and must.** It is a pure text function
    with no probes, so stubbing it would make the topic tests assert a fixture's idea of the
    `## Goals` edge instead of the one production reads. Only the verdict is stubbed.
    """

    NOT_OWNER = "not-owner"
    OWNER = "owner"
    CANNOT_TELL = "cannot-tell"

    def __init__(self, verdict="owner", reason="live-armed"):
        self.verdict, self.reason = verdict, reason
        self.asked = []

    def of_session(self, sid, subject="", branch="goal"):
        self.asked.append((sid, subject, branch))
        return _Verdict(self.verdict, self.reason)

    @staticmethod
    def declared_goals(text):
        return _REAL_OWNER.declared_goals(text)


_ORIGINAL_OWNER = ss._owner


def setUpModule():
    ss._OWNER = _OwnerStub()


def tearDownModule():
    ss._OWNER = _ORIGINAL_OWNER

ME = "49b471f1-a8a6-48b0-b2b2-14b9cb2437e3"
OWN_TASK_SESSION = "aaaaaaaa-1111-4111-8111-111111111111"
FOREIGN_SESSION = "bbbbbbbb-2222-4222-8222-222222222222"
NO_GOAL_SESSION = "cccccccc-3333-4333-8333-333333333333"
METRICS_SESSION = "dddddddd-4444-4444-8444-444444444444"
SECOND_PAGE_SESSION = "eeeeeeee-5555-4555-8555-555555555555"
PROSE_SESSION = "ffffffff-6666-4666-8666-666666666666"
LAST_KEY_FOREIGN = "12121212-1212-4212-8212-121212121212"
LAST_KEY_OWN = "13131313-1313-4313-8313-131313131313"

SELF_GOAL = "Managers Unblock Their Own Workers and Approve Routine Permissions Within Policy"


def _page(front, body="\n# Impact\n\nstub\n"):
    return "---\n" + front + "page_type: task\n---\nTags: [[Task]]\n\n---\n" + body


class Vault:
    """A throwaway vault with the `25 Tasks` / `24 Goals` / `23 Topics` layout the resolver probes."""

    def __init__(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = self._tmp.name
        os.makedirs(os.path.join(self.root, "25 Tasks"))
        os.makedirs(os.path.join(self.root, "24 Goals"))
        os.makedirs(os.path.join(self.root, "23 Topics"))

    def task(self, name, front, body="\n# Impact\n\nstub\n"):
        with open(os.path.join(self.root, "25 Tasks", name + ".md"), "w", encoding="utf-8") as handle:
            handle.write(_page(front, body))
        return self

    def task_ending_at(self, name, front, body="\n# Impact\n\nstub\n"):
        """A task whose frontmatter ENDS at `front` — no `page_type:` trailer.

        `task()` appends `page_type: task`, so a `goals:` block written through it is never
        the LAST key in the frontmatter. That trailer is exactly what hid the last-key bug:
        every page it builds has a key after the block under test. This writer removes it.
        """
        with open(os.path.join(self.root, "25 Tasks", name + ".md"), "w", encoding="utf-8") as handle:
            handle.write("---\n" + front + "\n---\nTags: [[Task]]\n\n---\n" + body)
        return self

    def goal(self, name, front, links):
        body = "\n# Impact\n\nstub\n\n# Tasks\n\n" + "".join(
            f"- [ ] [[{link}]] (→ SC1)\n" for link in links
        ) + "\n# Progress\n\nnothing\n"
        with open(os.path.join(self.root, "24 Goals", name + ".md"), "w", encoding="utf-8") as handle:
            handle.write(_page(front, body))
        return self

    def topic(self, name, front, goals, extra_section=""):
        """A `23 Topics/` page — its `## Goals` list is the only declaration that counts."""
        body = ("\n# Impact\n\nstub\n\n## Goals\n\n"
                + "".join(f"- [[{goal}]] — supports G1\n" for goal in goals)
                + "\n## Current Reading\n\nnothing\n" + extra_section)
        with open(os.path.join(self.root, "23 Topics", name + ".md"), "w", encoding="utf-8") as handle:
            handle.write(_page(front, body))
        return self

    def close(self):
        self._tmp.cleanup()


class Scope(unittest.TestCase):
    def setUp(self):
        self.vault = Vault()
        self.vault.goal(SELF_GOAL, f"claude_session_id: {ME}\n", ["Own Task"])
        self.vault.task("Own Task", f"claude_session_id: {OWN_TASK_SESSION}\n")
        self.vault.task(
            "Foreign Task",
            f"claude_session_id: {FOREIGN_SESSION}\n"
            "goals:\n    - '[[Some Other Goal]]'\n",
        )
        self.vault.task("No Goal Task", f"claude_session_id: {NO_GOAL_SESSION}\n")
        self.vault.task(
            "Metrics Task",
            "claude_session_id: 99999999-9999-4999-8999-999999999999\n"
            "goals:\n    - '[[Third Goal]]'\n"
            "metrics_sessions:\n"
            f"    - session_id: {METRICS_SESSION}\n",
        )
        self.vault.task(
            "Declares The Goal But Is Unlisted",
            "claude_session_id: 88888888-8888-4888-8888-888888888888\n"
            f"goals:\n    - '[[{SELF_GOAL}]]'\n",
        )
        self.scope = ss.load(ME, [self.vault.root])

    def tearDown(self):
        self.vault.close()

    def test_a_goal_page_manager_session_scopes_to_its_tasks_list(self):
        """An operator-opened manager is never spawned, so this stamp is its only identity."""
        self.assertTrue(self.scope.resolved, self.scope.reason)
        self.assertEqual(self.scope.self_goals, [SELF_GOAL])

    def test_a_mixed_goal_page_resolves_claude_session_id_first(self):
        """A re-armed legacy page carries both keys; the surviving one wins.

        The writer sets `claude_session_id` without clearing the retired key, so the
        stale manager id is still on the page. Reading it first would scope this
        manager to no goal at all and EXCLUDE its own gates as foreign.
        """
        vault = Vault()
        vault.goal(
            SELF_GOAL,
            "manager_session_id: 77777777-7777-4777-8777-777777777777\n"
            f"claude_session_id: {ME}\n",
            ["Own Task"],
        )
        vault.task("Own Task", f"claude_session_id: {OWN_TASK_SESSION}\n")
        scope = ss.load(ME, [vault.root])
        self.assertTrue(scope.resolved, scope.reason)
        self.assertEqual(scope.self_goals, [SELF_GOAL])

    def test_an_own_task_is_not_excluded(self):
        self.assertEqual(self.scope.exclusion(OWN_TASK_SESSION, ME), (False, ""))

    def test_a_foreign_task_names_its_goal(self):
        self.assertEqual(
            self.scope.exclusion(FOREIGN_SESSION, ME),
            (True, "foreign-goal:Some Other Goal"),
        )

    def test_a_task_declaring_no_goal_is_owner_unknown(self):
        """The exclusion that names nobody, and still an exclusion by contract."""
        self.assertEqual(self.scope.exclusion(NO_GOAL_SESSION, ME), (True, "owner-unknown"))

    def test_a_session_stamped_only_through_a_metrics_entry_resolves(self):
        """Measured case pane 260: `claude_session_id` alone would leave it unattributed."""
        self.assertEqual(
            self.scope.exclusion(METRICS_SESSION, ME),
            (True, "foreign-goal:Third Goal"),
        )

    def test_a_task_declaring_the_goal_is_in_scope_even_when_the_goal_page_omits_it(self):
        """The widening arm: under-inclusion excludes an own gate, the dangerous direction."""
        self.assertEqual(self.scope.exclusion("88888888-8888-4888-8888-888888888888", ME), (False, ""))

    def test_the_asking_session_is_never_excluded(self):
        self.assertEqual(self.scope.exclusion(ME, ME), (False, ""))

    def test_a_session_with_no_page_is_not_excluded(self):
        """Unattributed is not foreign — the fail-open direction every hop takes."""
        self.assertEqual(self.scope.exclusion("11111111-1111-4111-8111-111111111111", ME), (False, ""))

    def test_a_session_on_two_pages_is_not_excluded(self):
        """An ambiguous stamp is not a foreign one; excluding it would guess."""
        self.vault.task("Second Claim", f"claude_session_id: {SECOND_PAGE_SESSION}\n")
        self.vault.task(
            "Second Claim Two",
            f"claude_session_id: {SECOND_PAGE_SESSION}\n"
            "goals:\n    - '[[Some Other Goal]]'\n",
        )
        scope = ss.load(ME, [self.vault.root])
        self.assertEqual(scope.exclusion(SECOND_PAGE_SESSION, ME), (False, ""))

    def test_a_stamp_quoted_in_progress_prose_is_not_read(self):
        """Frontmatter only: a `- session_id:` line in prose must never attribute a session."""
        self.vault.task(
            "Prose Quoter",
            "claude_session_id: 77777777-7777-4777-8777-777777777777\n",
            body=f"\n# Progress\n\n- session_id: {PROSE_SESSION}\n",
        )
        scope = ss.load(ME, [self.vault.root])
        self.assertEqual(scope.exclusion(PROSE_SESSION, ME), (False, ""))


class TopicManagerScope(unittest.TestCase):
    """A session stamped on a `23 Topics/` page resolves to that topic's member goals.

    Until 2026-12-13 a topic page was never read, so a topic manager resolved no scope and its
    cards escalated as unanswerable. ⚠️ **The negative control is the load-bearing half:** a
    session stamped on a DIFFERENT topic must still be foreign, or the widening has become
    blanket admission.
    """

    TOPIC_SESSION = "a1a1a1a1-1111-4111-8111-a1a1a1a1a1a1"
    OTHER_TOPIC_SESSION = "b2b2b2b2-2222-4222-8222-b2b2b2b2b2b2"
    MEMBER_TASK_SESSION = "c3c3c3c3-3333-4333-8333-c3c3c3c3c3c3"
    FOREIGN_TASK_SESSION = "d4d4d4d4-4444-4444-8444-d4d4d4d4d4d4"

    def setUp(self):
        self.vault = Vault()
        self.vault.goal(SELF_GOAL, "", ["Member Task"])
        self.vault.goal("Foreign Goal", "", ["Foreign Task"])
        self.vault.task("Member Task", f"claude_session_id: {self.MEMBER_TASK_SESSION}\n"
                                       f"goals:\n    - '[[{SELF_GOAL}]]'\n")
        self.vault.task("Foreign Task", f"claude_session_id: {self.FOREIGN_TASK_SESSION}\n"
                                        "goals:\n    - '[[Foreign Goal]]'\n")
        self.vault.topic("My Topic", f"claude_session_id: {self.TOPIC_SESSION}\n",
                         [SELF_GOAL])
        self.vault.topic("Other Topic", f"claude_session_id: {self.OTHER_TOPIC_SESSION}\n",
                         ["Foreign Goal"])
        self.scope = ss.load(self.TOPIC_SESSION, [self.vault.root])

    def tearDown(self):
        self.vault.close()

    def test_a_topic_stamp_resolves_the_scope(self):
        self.assertTrue(self.scope.resolved, self.scope.reason)
        self.assertEqual(self.scope.self_topics, ["My Topic"])
        self.assertEqual(self.scope.self_goals, [SELF_GOAL])

    def test_the_topic_title_itself_is_in_scope(self):
        """A card targeted `topic:<title>` resolves here, not only one targeted at a goal."""
        self.assertIn("My Topic", self.scope.own_titles)

    def test_a_member_goals_task_is_admitted(self):
        """The positive arm SC1 needs: a worker under a member goal may be answered."""
        admit, why = self.scope.admission(self.MEMBER_TASK_SESSION, self.TOPIC_SESSION)
        self.assertTrue(admit, why)
        self.assertIn("in this manager's subject", why)

    def test_a_foreign_topics_task_still_escalates(self):
        """THE NEGATIVE CONTROL — the widening is by subject, never blanket."""
        admit, why = self.scope.admission(self.FOREIGN_TASK_SESSION, self.TOPIC_SESSION)
        self.assertFalse(admit)
        self.assertEqual(why, "foreign-goal:Foreign Goal")

    def test_a_member_goals_task_is_not_excluded_from_the_feed(self):
        """The fail-open half: `exclusion()` now has a scope to exclude with, and must not
        drop a member goal's task. The old docstring's hazard — a member task excluded here
        never reaches the keeper route that hands it to the topic tier — is satisfied by
        construction only if this holds."""
        self.assertEqual(self.scope.exclusion(self.MEMBER_TASK_SESSION, self.TOPIC_SESSION),
                         (False, ""))

    def test_a_foreign_topics_task_is_excluded_as_foreign(self):
        """The other half: a task under a goal the topic does not declare is foreign to it."""
        self.assertEqual(self.scope.exclusion(self.FOREIGN_TASK_SESSION, self.TOPIC_SESSION),
                         (True, "foreign-goal:Foreign Goal"))

    def test_another_topic_manager_is_not_this_one(self):
        other = ss.load(self.OTHER_TOPIC_SESSION, [self.vault.root])
        self.assertEqual(other.self_topics, ["Other Topic"])
        self.assertEqual(other.self_goals, ["Foreign Goal"])

    def test_a_stood_down_topic_manager_scopes_nothing(self):
        """The stamp names a candidate; `owner.py` says whether it still owns — same as goals."""
        stub = _OwnerStub(verdict=_OwnerStub.NOT_OWNER, reason="stood down")
        with mock.patch.object(ss, "_OWNER", stub):
            scope = ss.load(self.TOPIC_SESSION, [self.vault.root])
        self.assertFalse(scope.resolved)
        self.assertIn("is not an owner", scope.reason)

    def test_a_non_canonical_case_link_still_resolves_the_member_goal(self):
        """Obsidian resolves `[[link]]` case-insensitively — the closure must too.

        `owner.declares()` already case-folds, and this join is the second reader of the same
        edge. A topic page writing `[[some goal]]` against `Some Goal.md` would otherwise
        resolve NO member goal, and the answerability this change adds would silently not
        fire — an under-resolve, which is the direction this module must never take.
        """
        vault = Vault()
        try:
            vault.goal("Some Goal", "", ["Lower Task"])
            vault.task("Lower Task", f"claude_session_id: {self.MEMBER_TASK_SESSION}\n"
                                     "goals:\n    - '[[Some Goal]]'\n")
            vault.topic("Lower Topic", f"claude_session_id: {self.TOPIC_SESSION}\n",
                        ["some goal"])
            scope = ss.load(self.TOPIC_SESSION, [vault.root])
            self.assertTrue(scope.resolved, scope.reason)
            self.assertEqual(scope.self_goals, ["Some Goal"],
                             "the raw wikilink text must resolve to the goal page's own title")
            admit, why = scope.admission(self.MEMBER_TASK_SESSION, self.TOPIC_SESSION)
            self.assertTrue(admit, why)
        finally:
            vault.close()

    def test_a_topicless_vault_is_a_reason_not_a_crash(self):
        """The topic leg must degrade, not raise, when a vault has no `23 Topics/`."""
        empty = Vault()
        try:
            os.rmdir(os.path.join(empty.root, "23 Topics"))
            scope = ss.load(self.TOPIC_SESSION, [empty.root])
            self.assertFalse(scope.resolved)
            self.assertIn("no task, goal or topic page", scope.reason)
        finally:
            empty.close()


class GoalsBlockAsLastFrontmatterKey(unittest.TestCase):
    """A `goals:` block that is the LAST key in the frontmatter.

    `_frontmatter()` returns `text[3:end]`, so a block that ends the frontmatter has no
    trailing newline. `_GOALS_BLOCK` required every list item to end `\\n`, so such a block
    matched ZERO items — silently, with no error — and `_goals()` returned `[]`.

    Two faces, and the second is the dangerous one:

    - a foreign page loses its owner, so the exclusion names nobody (`owner-unknown`) instead
      of the goal it actually belongs to — the "it can never name the owner" defect this
      whole change exists to remove, restored for that page shape;
    - the asking manager's own goal stops widening its scope, so its own workers' gates are
      excluded from the feed it exists to see — the fleet-silence direction the module says
      it fails open to avoid.

    Every earlier case missed both because `Vault.task()` appends `page_type: task`, which
    always puts a key AFTER the block under test.
    """

    def test_goals_reads_a_block_with_no_key_after_it(self):
        """The mechanism, pinned at the line the defect lives on."""
        front = "\nclaude_session_id: %s\ngoals:\n    - '[[Some Other Goal]]'" % ME
        self.assertEqual(ss._goals(front), ["Some Other Goal"])

    def test_a_foreign_page_whose_goals_block_is_last_still_names_its_goal(self):
        vault = Vault()
        try:
            vault.goal(SELF_GOAL, f"claude_session_id: {ME}\n", ["Own Task"])
            vault.task("Own Task", f"claude_session_id: {OWN_TASK_SESSION}\n")
            vault.task_ending_at(
                "Last Key Foreign",
                f"claude_session_id: {LAST_KEY_FOREIGN}\ngoals:\n    - '[[Some Other Goal]]'",
            )
            scope = ss.load(ME, [vault.root])
            self.assertEqual(
                scope.exclusion(LAST_KEY_FOREIGN, ME),
                (True, "foreign-goal:Some Other Goal"),
            )
        finally:
            vault.close()

    def test_a_task_page_manager_whose_goals_block_is_last_still_scopes_its_goal(self):
        """The dangerous direction: an own gate excluded because the goal never widened."""
        vault = Vault()
        try:
            vault.goal(
                "Some Goal",
                "claude_session_id: 12341234-1234-4123-8123-123412341234\n",
                ["Manager Task", "Own Task"],
            )
            vault.task_ending_at(
                "Manager Task",
                f"claude_session_id: {ME}\ngoals:\n    - '[[Some Goal]]'",
            )
            vault.task("Own Task", f"claude_session_id: {LAST_KEY_OWN}\n")
            scope = ss.load(ME, [vault.root])
            self.assertEqual(scope.self_goals, ["Some Goal"])
            self.assertEqual(scope.exclusion(LAST_KEY_OWN, ME), (False, ""))
        finally:
            vault.close()


class GoalsDeclarationShapes(unittest.TestCase):
    """Every `goals:` shape the vault writes must name its goal.

    `_goals()` used to extract `[[...]]` matches only, so a bare list item
    (`goals:` then `    - Some Goal`) yielded `[]` with no error: a foreign page then named
    no owner (`owner-unknown`) and a manager whose own task declared the goal that way never
    widened its scope, so its own workers' gates left the feed it exists to see. The plain
    scalar and the nested list-of-list were dropped the same way. The parsing now belongs to
    `scripts/goals-declaration.py`; these cases pin that `_goals()` reaches it.
    """

    SHAPES = {
        "wikilink list": "goals:\n    - '[[Some Goal]]'\n",
        "plain scalar": "goals: Some Goal\n",
        "nested list-of-list": "goals:\n    - - Some Goal\n",
        "plain-list item": "goals:\n    - Some Goal\n",
    }

    def test_every_shape_yields_the_bare_goal_name(self):
        for label, front in self.SHAPES.items():
            with self.subTest(shape=label):
                self.assertEqual(ss._goals(front), ["Some Goal"])

    def test_a_task_page_manager_whose_goals_is_a_bare_item_scopes_its_goal(self):
        """End to end through `load()`: the bare item widens the manager's own scope."""
        vault = Vault()
        try:
            vault.goal(
                "Some Goal",
                "claude_session_id: 12341234-1234-4123-8123-123412341234\n",
                ["Manager Task", "Own Task"],
            )
            vault.task("Manager Task", f"claude_session_id: {ME}\ngoals:\n    - Some Goal\n")
            vault.task("Own Task", f"claude_session_id: {LAST_KEY_OWN}\n")
            scope = ss.load(ME, [vault.root])
            self.assertEqual(scope.self_goals, ["Some Goal"])
            self.assertEqual(scope.exclusion(LAST_KEY_OWN, ME), (False, ""))
        finally:
            vault.close()

    def test_load_reads_every_task_page_in_one_batch_call(self):
        """One `--batch` call, not a process per task page — the walk spans tens of thousands."""
        vault = Vault()
        try:
            vault.goal(
                "Some Goal",
                "claude_session_id: 12341234-1234-4123-8123-123412341234\n",
                ["Manager Task", "Other Task", "Third Task"],
            )
            vault.task("Manager Task", f"claude_session_id: {ME}\ngoals:\n    - Some Goal\n")
            vault.task("Other Task", "goals:\n    - Some Goal\n")
            vault.task("Third Task", "goals:\n    - Some Goal\n")
            real_run = ss.subprocess.run
            calls = []

            def counting_run(cmd, *args, **kwargs):
                if isinstance(cmd, (list, tuple)) and "goals-declaration" in cmd:
                    calls.append(list(cmd))
                return real_run(cmd, *args, **kwargs)

            with mock.patch.object(ss.subprocess, "run", side_effect=counting_run):
                scope = ss.load(ME, [vault.root])
            self.assertEqual(len(calls), 1)
            self.assertIn("--batch", calls[0])
            self.assertEqual(scope.self_goals, ["Some Goal"])
        finally:
            vault.close()

    def test_a_failed_goals_batch_leaves_the_scope_unresolved_and_excludes_nothing(self):
        """A failed Go read must not read as "no task declares a goal" (fail-open)."""
        vault = Vault()
        try:
            vault.goal(
                "Some Goal",
                "claude_session_id: 12341234-1234-4123-8123-123412341234\n",
                ["Own Task"],
            )
            vault.task("Own Task", f"claude_session_id: {ME}\n")
            vault.task("Foreign Task", f"claude_session_id: {FOREIGN_SESSION}\n"
                                       "goals:\n    - '[[Some Goal]]'\n")
            real_run = ss.subprocess.run

            def failing_run(cmd, *args, **kwargs):
                if isinstance(cmd, (list, tuple)) and "goals-declaration" in cmd:
                    return mock.Mock(returncode=1, stdout="")
                return real_run(cmd, *args, **kwargs)

            with mock.patch.object(ss.subprocess, "run", side_effect=failing_run):
                scope = ss.load(ME, [vault.root])
            self.assertFalse(scope.resolved)
            self.assertIn("goals-declaration", scope.reason)
            self.assertEqual(scope.exclusion(FOREIGN_SESSION, ME), (False, ""))
        finally:
            vault.close()


class Unresolved(unittest.TestCase):
    """A scope that cannot be read must exclude NOTHING — never "nothing is mine"."""

    def setUp(self):
        self.vault = Vault()
        self.vault.goal("Some Goal", "claude_session_id: 12341234-1234-4123-8123-123412341234\n", [])
        self.vault.task("A Task", f"claude_session_id: {FOREIGN_SESSION}\n"
                                  "goals:\n    - '[[Some Goal]]'\n")

    def tearDown(self):
        self.vault.close()

    def test_a_manager_with_no_page_is_unresolved_and_excludes_nothing(self):
        scope = ss.load(ME, [self.vault.root])
        self.assertFalse(scope.resolved)
        self.assertIn("stamped on no task or goal page", scope.reason)
        self.assertEqual(scope.exclusion(FOREIGN_SESSION, ME), (False, ""))

    def test_a_missing_vault_path_is_a_reason_not_an_exception(self):
        scope = ss.load(ME, [os.path.join(self.vault.root, "nope")])
        self.assertFalse(scope.resolved)
        self.assertIn("does not exist", scope.reason)

    def test_a_stamped_manager_that_is_not_an_owner_scopes_nothing(self):
        """THE BOUNDARY: a goal page's `claude_session_id` names a candidate, not an owner.

        A manager stood down with `/supervisor:stop` keeps its session and its page stamp, so
        reading the stamp as ownership let its watcher keep excluding other goals' gates as
        foreign — while the round that would make it a manager is exactly what stopped. A
        `not-owner` verdict leaves the scope UNRESOLVED, which excludes nothing (fail open).
        """
        vault = Vault()
        try:
            vault.goal("A Goal", f"claude_session_id: {ME}\n", ["Own Task"])
            vault.task("Own Task", f"claude_session_id: {LAST_KEY_OWN}\n")
            scope = ss.load(ME, [vault.root],
                            ownership=_Verdict("not-owner", "loop-stopped"))
            self.assertFalse(scope.resolved)
            self.assertIn("is not an owner (loop-stopped)", scope.reason)
            self.assertEqual(scope.exclusion(LAST_KEY_OWN, ME), (False, ""))
        finally:
            vault.close()

    def test_a_cannot_tell_verdict_keeps_the_scope(self):
        # An unreadable probe must not strip a manager of its scope: that would flood the
        # manager with every other goal's gates on evidence it does not have.
        vault = Vault()
        try:
            vault.goal("A Goal", f"claude_session_id: {ME}\n", ["Own Task"])
            vault.task("Own Task", f"claude_session_id: {LAST_KEY_OWN}\n")
            scope = ss.load(ME, [vault.root],
                            ownership=_Verdict("cannot-tell", "loop-unarmed"))
            self.assertTrue(scope.resolved)
            self.assertEqual(scope.own_titles, {"A Goal", "Own Task"})
        finally:
            vault.close()

    def test_a_goal_with_no_tasks_scopes_to_itself_alone(self):
        """A manager with no workers still has a scope — its own goal — and everything
        attributable outside it is foreign. Unresolved is a MISSING page, not an empty one."""
        vault = Vault()
        try:
            vault.goal("Lonely Goal", "claude_session_id: 12341234-1234-4123-8123-123412341234\n", [])
            vault.task("Elsewhere", f"claude_session_id: {FOREIGN_SESSION}\n"
                                    "goals:\n    - '[[Another Goal]]'\n")
            scope = ss.load("12341234-1234-4123-8123-123412341234", [vault.root])
            self.assertTrue(scope.resolved)
            self.assertEqual(scope.own_titles, {"Lonely Goal"})
            self.assertEqual(
                scope.exclusion(FOREIGN_SESSION, "12341234-1234-4123-8123-123412341234"),
                (True, "foreign-goal:Another Goal"),
            )
        finally:
            vault.close()

    def test_no_self_id_is_unresolved(self):
        scope = ss.load(None, [self.vault.root])
        self.assertFalse(scope.resolved)
        self.assertIn("no --self", scope.reason)


class DuplicateGoalBasename(unittest.TestCase):
    """Two vaults carrying a goal page with the same basename must not fight.

    `goals` is keyed by page basename, and the `private-*` / `seibert-*` families routinely
    reuse one (`24 Goals/…` appears in every vault). Overwriting made the LAST vault's
    `# Tasks` the only input `own_titles` was built from, so an own task linked only from
    the first vault's page was EXCLUDEd as foreign -- the fleet-silence direction the
    module names as the dangerous one.
    """

    def setUp(self):
        self.first = Vault()
        self.second = Vault()

    def tearDown(self):
        self.first.close()
        self.second.close()

    def test_a_second_page_with_the_same_basename_merges_rather_than_replaces(self):
        self.first.goal(SELF_GOAL, f"claude_session_id: {ME}\n", ["Own Task"])
        self.first.task("Own Task", f"claude_session_id: {OWN_TASK_SESSION}\n")
        self.second.goal(SELF_GOAL, "", ["Some Other Task"])

        scope = ss.load(ME, [self.first.root, self.second.root])

        # Asserted as the UNION so the pin does not depend on which vault the walk reads
        # first: a replace fails this in either order.
        self.assertEqual(scope.goals[SELF_GOAL], {"Own Task", "Some Other Task"})
        self.assertEqual(scope.exclusion(OWN_TASK_SESSION, ME), (False, ""))

    def test_an_empty_second_page_does_not_wipe_the_first(self):
        """A duplicate-basename page with no `# Tasks` heading is an empty set, not an eraser."""
        self.first.goal(SELF_GOAL, f"claude_session_id: {ME}\n", ["Own Task"])
        self.first.task("Own Task", f"claude_session_id: {OWN_TASK_SESSION}\n")
        self.second.goal(SELF_GOAL, "", [])

        scope = ss.load(ME, [self.first.root, self.second.root])

        self.assertEqual(scope.goals[SELF_GOAL], {"Own Task"})
        self.assertEqual(scope.exclusion(OWN_TASK_SESSION, ME), (False, ""))


class VaultDirs(unittest.TestCase):
    """The `vault-cli config list` failure branches and the `_probe_root` fallback.

    These are the fail-open paths the module's docstring promises: a broken instrument must
    WIDEN the search, never narrow it, or it reads as "nothing is mine" and silences a
    manager's own gates. Every `ss.load(...)` elsewhere in this file passes an explicit vault
    list, so `_vault_dirs` only ever took its explicit branch and none of this was covered.
    """

    def setUp(self):
        self.root = tempfile.TemporaryDirectory()
        self.addCleanup(self.root.cleanup)
        patcher = mock.patch.object(ss, "VAULTS_ROOT", self.root.name)
        patcher.start()
        self.addCleanup(patcher.stop)

    def stub(self, returncode=0, stdout=""):
        """Replace `vault-cli config list` with a canned result."""
        return mock.patch.object(
            ss.subprocess,
            "run",
            return_value=mock.Mock(returncode=returncode, stdout=stdout),
        )

    def test_a_non_zero_exit_reports_its_own_reason(self):
        with self.stub(returncode=3):
            dirs, reason = ss._vault_dirs()
        self.assertEqual(dirs, [])
        self.assertIn("exited 3", reason)

    def test_unparseable_json_reports_its_own_reason(self):
        with self.stub(stdout="{not json"):
            dirs, reason = ss._vault_dirs()
        self.assertEqual(dirs, [])
        self.assertIn("unparseable JSON", reason)

    def test_a_non_list_payload_reports_its_own_reason(self):
        with self.stub(stdout='{"vaults": []}'):
            dirs, reason = ss._vault_dirs()
        self.assertEqual(dirs, [])
        self.assertIn("something other than a list", reason)

    def test_the_probe_root_widens_to_a_stub_vault_tree(self):
        """A broken config must find MORE vaults, never none — "nothing is mine" is the bug."""
        os.makedirs(os.path.join(self.root.name, "stub-vault", "25 Tasks"))
        os.makedirs(os.path.join(self.root.name, "stub-vault", "24 Goals"))
        with self.stub(returncode=1):
            dirs, reason = ss._vault_dirs()
        self.assertEqual(reason, "")
        self.assertEqual(len(dirs), 1)
        self.assertTrue(dirs[0][0][0].endswith("25 Tasks"), dirs[0][0])


_OWNER_SCRIPT = os.path.join(os.path.dirname(_HERE), "owner.py")

GOAL_MANAGER = "a1a1a1a1-1111-4111-8111-111111111111"
OTHER_GOAL_MANAGER = "a2a2a2a2-1111-4111-8111-111111111111"
TOPIC_MANAGER = "b2b2b2b2-2222-4222-8222-222222222222"
GOAL_WORKER = "d4d4d4d4-4444-4444-8444-444444444444"


class KeeperOf(unittest.TestCase):
    """`Scope.keeper_of` — the gate filter's question to the ONE keeper resolver.

    Driven through the real `owner.py` over real pages; only its two process probes
    (`session_verdict`, `loop_state`) are replaced, because they read this machine. What is
    pinned here is everything this module adds on the way to the resolver: WHICH goals it
    hands over, WHICH vault it asks and under which folder name, and HOW LONG it believes
    the answer. A wrong choice in any of the three is silent — the row reads `not-owner` and
    slides to the fleet, or stays with a manager that is gone.
    """

    def setUp(self):
        spec = importlib.util.spec_from_file_location("owner_for_keeper_of", _OWNER_SCRIPT)
        self.owner = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.owner)
        self.live = {GOAL_MANAGER, OTHER_GOAL_MANAGER, TOPIC_MANAGER}
        self.undecidable = set()
        self.sessions_probed, self.vaults_probed = [], []

        def session_verdict(sid):
            self.sessions_probed.append(sid)
            if sid in self.undecidable:
                return "UNKNOWN"
            return "LIVE" if sid in self.live else "ABSENT"

        def loop_state(subject, branch="goal", vault=""):
            self.vaults_probed.append(vault)
            return "OK", ""

        self.owner.session_verdict = session_verdict
        self.owner.loop_state = loop_state
        self.addCleanup(setattr, ss, "_OWNER", ss._OWNER)
        ss._OWNER = self.owner
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)

    def root(self, name):
        return os.path.join(self._tmp.name, name)

    def page(self, vault, folder, name, front, body=""):
        os.makedirs(os.path.join(self.root(vault), folder), exist_ok=True)
        with open(os.path.join(self.root(vault), folder, name + ".md"), "w",
                  encoding="utf-8") as handle:
            handle.write("---\n" + front + "---\n" + body)

    def task(self, vault, goals, folder="25 Tasks", name="A Worker Task",
             session=GOAL_WORKER):
        declared = "".join(f"    - '[[{goal}]]'\n" for goal in goals)
        self.page(vault, folder, name,
                  f"claude_session_id: {session}\n" + ("goals:\n" + declared if goals else ""))

    def goal(self, vault, name, manager, folder="24 Goals"):
        self.page(vault, folder, name, f"claude_session_id: {manager}\n")

    def topic(self, vault, name, manager, goals):
        self.page(vault, "23 Topics", name, f"claude_session_id: {manager}\n",
                  "## Goals\n\n" + "".join(f"- [[{goal}]]\n" for goal in goals))

    def scope(self, *vaults):
        """A scope for a reader with no page of its own — a topic or fleet manager's."""
        return ss.load(ME, [self.root(vault) for vault in vaults])

    def keeper(self, scope, session=GOAL_WORKER, **kwargs):
        tier, own = scope.keeper_of(session, **kwargs)
        return tier, (own.session_id if own is not None else None)

    def test_load_records_where_each_page_lives(self):
        self.task("vault", ["A Goal"])
        self.goal("vault", "A Goal", GOAL_MANAGER)
        scope = self.scope("vault")
        self.assertEqual(scope.sessions[GOAL_WORKER][0].root, self.root("vault"))
        self.assertEqual(scope.goal_homes, {"a goal": [self.root("vault")]})
        self.assertEqual(scope.goal_folders, {self.root("vault"): ["24 Goals"]})

    def test_an_unresolved_scope_still_answers(self):
        """The two tiers above a goal manager never resolve a scope, and they are the ones
        that must ask — so the lookup must not depend on `resolved`."""
        self.task("vault", ["A Goal"])
        self.goal("vault", "A Goal", GOAL_MANAGER)
        scope = self.scope("vault")
        self.assertFalse(scope.resolved)
        self.assertEqual(self.keeper(scope), ("goal", GOAL_MANAGER))

    def test_the_declaring_topic_keeps_a_goal_whose_manager_is_gone(self):
        self.live.discard(GOAL_MANAGER)
        self.task("vault", ["A Goal"])
        self.goal("vault", "A Goal", GOAL_MANAGER)
        self.topic("vault", "A Topic", TOPIC_MANAGER, ["A Goal"])
        self.assertEqual(self.keeper(self.scope("vault")), ("topic", TOPIC_MANAGER))

    def test_every_declared_goal_is_handed_over_in_order(self):
        """A task's SECOND goal has the live manager, and that manager keeps the row.

        A topic manager that declares the FIRST goal is live too, so the two readings differ:
        the whole list answers `goal`, and `goals[0]` alone would walk up to the topic. The
        answer is also compared with the call the worker keep-alive makes for the same task
        — the keep-alive and the gate route must not disagree about one row.
        """
        self.live.discard(GOAL_MANAGER)
        self.task("vault", ["First Goal", "Second Goal"])
        self.goal("vault", "First Goal", GOAL_MANAGER)
        self.goal("vault", "Second Goal", OTHER_GOAL_MANAGER)
        self.topic("vault", "A Topic", TOPIC_MANAGER, ["First Goal"])
        scope = self.scope("vault")
        self.assertEqual(self.keeper(scope), ("goal", OTHER_GOAL_MANAGER))
        tier, own, _ = self.owner.keeper_detail(
            self.root("vault"), goals=["First Goal", "Second Goal"], directory="24 Goals")
        self.assertEqual(self.keeper(scope), (tier, own.session_id))

    def test_a_vault_on_the_older_folder_names_resolves(self):
        """`24 Tasks` / `23 Goals` — the pre-2026-09-13 layout several vaults still carry."""
        self.task("vault", ["A Goal"], folder="24 Tasks")
        self.goal("vault", "A Goal", GOAL_MANAGER, folder="23 Goals")
        scope = self.scope("vault")
        self.assertEqual(scope.goal_folders, {self.root("vault"): ["23 Goals"]})
        self.assertEqual(self.keeper(scope), ("goal", GOAL_MANAGER))

    def test_a_configured_goals_folder_outside_the_probe_names_is_still_read(self):
        """`vault-cli` may name the folder anything; the resolver's own list has three names.

        Without the folder handed over, `owner.locate()` misses the page, the goal reads
        `not-owner`, and a row with a live goal manager slides silently to the fleet.
        """
        self.task("vault", ["A Goal"], folder="Aufgaben")
        self.goal("vault", "A Goal", GOAL_MANAGER, folder="Ziele")
        config = [{"path": self.root("vault"), "tasks_dir": "Aufgaben", "goals_dir": "Ziele"}]
        real_run = ss.subprocess.run

        def fake_run(cmd, *args, **kwargs):
            # Only the vault-cli config read is faked; the `claude-wrapper` subcommands
            # (goals-declaration) run for real.
            if isinstance(cmd, (list, tuple)) and "vault-cli" in cmd[:1] and "config" in cmd:
                return mock.Mock(returncode=0, stdout=json.dumps(config))
            return real_run(cmd, *args, **kwargs)

        with mock.patch.object(ss.subprocess, "run", side_effect=fake_run):
            scope = ss.load(ME)
        self.assertEqual(scope.goal_folders, {self.root("vault"): ["Ziele"]})
        self.assertEqual(self.keeper(scope), ("goal", GOAL_MANAGER))
        # The control: the same vault through the resolver's own probe list finds no page.
        self.assertEqual(self.owner.keeper_for(self.root("vault"), goals=["A Goal"]), "fleet")

    def test_a_same_named_goal_in_another_vault_is_not_this_rows_keeper(self):
        """Goal names repeat across vaults; the row belongs to the manager in ITS vault.

        `a-vault` sorts first and its same-named goal has a live manager, so a lookup that
        asked every vault in order would hand this row to a manager of another vault's goal.
        """
        self.goal("a-vault", "A Goal", OTHER_GOAL_MANAGER)
        self.live.discard(GOAL_MANAGER)
        self.task("b-vault", ["A Goal"])
        self.goal("b-vault", "A Goal", GOAL_MANAGER)
        self.topic("b-vault", "A Topic", TOPIC_MANAGER, ["A Goal"])
        self.assertEqual(self.keeper(self.scope("a-vault", "b-vault")),
                         ("topic", TOPIC_MANAGER))

    def test_a_goal_page_kept_in_another_vault_is_still_found(self):
        """The task's own vault has no page for the goal, so the vault that does is asked."""
        self.goal("a-vault", "A Goal", GOAL_MANAGER)
        self.task("b-vault", ["A Goal"])
        self.assertEqual(self.keeper(self.scope("a-vault", "b-vault")),
                         ("goal", GOAL_MANAGER))

    def test_only_a_vault_that_can_answer_is_asked(self):
        """Three vaults walked, one holds the goal: one vault's worth of probes, not three."""
        self.task("b-vault", ["A Goal"])
        self.goal("b-vault", "A Goal", GOAL_MANAGER)
        self.task("a-vault", [], name="Unrelated", session=OTHER_GOAL_MANAGER)
        self.task("c-vault", [], name="Unrelated Too", session=TOPIC_MANAGER)
        scope = self.scope("a-vault", "b-vault", "c-vault")
        self.assertEqual(self.keeper(scope), ("goal", GOAL_MANAGER))
        self.assertEqual(set(self.vaults_probed), {self.root("b-vault")})

    def test_an_answer_is_believed_for_the_bound_and_no_longer(self):
        """The goal manager dies mid-arm: cached until the bound, re-read at it.

        The middle read is the residual this cache leaves — a drop to a manager that is
        already gone — and the last one is what bounds it. An answer kept for the life of
        the scope would never reach the third state at all.
        """
        self.task("vault", ["A Goal"])
        self.goal("vault", "A Goal", GOAL_MANAGER)
        self.topic("vault", "A Topic", TOPIC_MANAGER, ["A Goal"])
        scope = self.scope("vault")
        self.assertEqual(self.keeper(scope, now=1000.0), ("goal", GOAL_MANAGER))

        self.live.discard(GOAL_MANAGER)
        self.sessions_probed.clear()
        inside = 1000.0 + ss.KEEPER_TTL_SECONDS - 0.5
        self.assertEqual(self.keeper(scope, now=inside), ("goal", GOAL_MANAGER))
        self.assertEqual(self.sessions_probed, [], "a cached answer must not re-probe")

        self.assertEqual(self.keeper(scope, now=1000.0 + ss.KEEPER_TTL_SECONDS),
                         ("topic", TOPIC_MANAGER))
        # And back: the returning goal manager takes the row at the next expiry.
        self.live.add(GOAL_MANAGER)
        self.assertEqual(self.keeper(scope, now=1000.0 + 2 * ss.KEEPER_TTL_SECONDS),
                         ("goal", GOAL_MANAGER))

    def test_an_undecidable_goal_manager_is_returned_as_its_rung_not_as_a_keeper(self):
        """`cannot-tell` stops the walk: the live topic above it is never asked."""
        self.undecidable.add(GOAL_MANAGER)
        self.task("vault", ["A Goal"])
        self.goal("vault", "A Goal", GOAL_MANAGER)
        self.topic("vault", "A Topic", TOPIC_MANAGER, ["A Goal"])
        tier, own = self.scope("vault").keeper_of(GOAL_WORKER)
        self.assertEqual(tier, "goal")
        self.assertTrue(own.is_cannot_tell)
        self.assertFalse(own.is_owner)
        self.assertEqual(self.sessions_probed, [GOAL_MANAGER])

    def test_a_row_that_cannot_be_attributed_asks_nobody(self):
        """No page, two pages, or a page declaring no goal: `(None, None)`, and no probe."""
        self.task("vault", [], name="No Goal Task", session=GOAL_WORKER)
        self.task("vault", ["A Goal"], name="First Page", session=OTHER_GOAL_MANAGER)
        self.task("vault", ["A Goal"], name="Second Page", session=OTHER_GOAL_MANAGER)
        self.goal("vault", "A Goal", GOAL_MANAGER)
        scope = self.scope("vault")
        for session in (GOAL_WORKER, OTHER_GOAL_MANAGER, FOREIGN_SESSION):
            self.assertEqual(scope.keeper_of(session), (None, None), session)
        self.assertEqual(self.sessions_probed, [])
        self.assertEqual(self.vaults_probed, [])

    def test_a_goal_less_task_under_a_live_topic_keeps_that_topic(self):
        """The task's own topic is the rung between its goals and the fleet.

        A task carrying no `goals:` but listed in a topic page's `## Goals` belongs to that
        topic's manager — the nearest-ancestor case `docs/session-tiers.md` states. Before
        this rung the row fell to the fleet manager while the topic manager that declares it
        sat one level up.
        """
        self.task("vault", [], name="Goal-less Task")
        self.topic("vault", "A Topic", TOPIC_MANAGER, ["Goal-less Task"])
        self.assertEqual(self.keeper(self.scope("vault")), ("topic", TOPIC_MANAGER))

    def test_a_goal_less_task_under_a_dead_topic_falls_to_the_fleet(self):
        """The topic is attributed but unkept: the row reaches the fleet, never a guess."""
        self.live.discard(TOPIC_MANAGER)
        self.task("vault", [], name="Goal-less Task")
        self.topic("vault", "A Topic", TOPIC_MANAGER, ["Goal-less Task"])
        self.assertEqual(self.keeper(self.scope("vault")), ("fleet", None))

    def test_the_topic_comes_from_the_topic_page_not_the_task(self):
        """Only the topic page's `## Goals` supplies the rung — the task names no topic.

        A fixture that stubbed the topic onto the task would pass while the real page read
        stayed broken, so the same task is resolved twice: unattributed before the topic page
        exists, and kept by the topic after it is written.
        """
        self.task("vault", [], name="Goal-less Task")
        self.assertEqual(self.keeper(self.scope("vault")), (None, None))
        self.topic("vault", "A Topic", TOPIC_MANAGER, ["Goal-less Task"])
        self.assertEqual(self.keeper(self.scope("vault")), ("topic", TOPIC_MANAGER))


class Cli(unittest.TestCase):
    def test_attributes_named_sessions_and_names_an_unresolved_scope(self):
        import contextlib
        import io

        vault = Vault()
        try:
            vault.goal(SELF_GOAL, f"claude_session_id: {ME}\n", ["Own Task"])
            vault.task("Own Task", f"claude_session_id: {OWN_TASK_SESSION}\n")
            vault.task("Foreign Task", f"claude_session_id: {FOREIGN_SESSION}\n"
                                       "goals:\n    - '[[Some Other Goal]]'\n")
            out, err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                rc = ss.main(["--self", ME, "--vault", vault.root,
                              "--session", OWN_TASK_SESSION,
                              "--session", FOREIGN_SESSION])
            self.assertEqual(rc, 0)
            self.assertIn("own", out.getvalue())
            self.assertIn("excluded foreign-goal:Some Other Goal", out.getvalue())
            self.assertEqual(err.getvalue(), "")

            out, err = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                rc = ss.main(["--self", "00000000-0000-4000-8000-000000000000",
                              "--vault", vault.root])
            self.assertEqual(rc, 0)
            self.assertIn("SCOPE  unresolved:", err.getvalue())
        finally:
            vault.close()

    def test_json_dump_carries_goals_and_sessions(self):
        vault = Vault()
        try:
            vault.goal(SELF_GOAL, f"claude_session_id: {ME}\n", ["Own Task"])
            vault.task("Own Task", f"claude_session_id: {OWN_TASK_SESSION}\n")
            scope = ss.load(ME, [vault.root])
            self.assertEqual(scope.own_titles, {"Own Task", SELF_GOAL})
            self.assertIn(OWN_TASK_SESSION, scope.sessions)
        finally:
            vault.close()
