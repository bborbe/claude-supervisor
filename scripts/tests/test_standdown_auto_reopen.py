#!/usr/bin/env python3
"""A deliberate stand-down removes its subject from the auto-reopen set, at every tier.

`/supervisor:stop` writes `<branch>--<slug>.stopped` in the sweep-gate state dir. The
MANAGER tier has always read it (`manager-liveness.py --state` reports STOPPED). The
AUTO-OPEN path did not: `open-queue.py` knew only the task tier's `stopped:` page field, so
every flagged task under a stood-down goal or topic was still selected and opened, and
`adopt-orphans.py` handed such a subject's stranded workers to a new owner.

Each case below is a probe with a NEGATIVE CONTROL, because every claim here is an
absence, and an absence passes on a leg that opens nothing:

  * **SC1 — the goal tier.** An OPERATOR-FLAGGED task under a stopped goal is opened (the
    flag is the operator's later, more specific act); an UNFLAGGED task under the same goal
    is still skipped `subject stood down`; clearing the marker restores the unflagged row.
  * **SC2 — the topic tier**, through the `## Goals` BODY path (`fleet-board.py`'s
    population), never the `topics:` task frontmatter — same flag split as SC1.
  * **SC3 — the task tier still works** (regression): the page field still suppresses, and
    an unmarked control row is still selected.
  * **SC5 — the keepalive restart path still leaves a stood-down subject alone**
    (regression). It passes before this change: the guard is TRANSITIVE, through
    `topic-keepalive.py` → `owner.py` → `manager-liveness.py --state`. It is here so the
    new goal/topic reads cannot break it while every other box goes green.
  * **SC6 — the marker read is ONE resolver.** Two copies would drift from `stop()`'s
    writer, and the drift would be silent.
  * **SC7 — same-titled tasks in different vaults do not collide.** The marker is keyed by
    the subject slug, never by the task title; a title-keyed shortcut would pass SC1 and
    fail this.

⚠️ **Every open-queue probe goes through `collect()` → `select(live=0, target=10)`, never
the bare CLI.** `selected` derives from `opened`, which `capacity()` truncates by the live
fleet's worker count — on a fleet at its cap the CLI returns `selected: []` whatever the
markers say, and the probe would be blind exactly where this code runs.

⚠️ **No probe may read the operator's real `~/.claude/state/sweep-gate`.** A marker found
there would suppress a fixture row for the wrong reason, and a marker written there would
stand a live manager down. `MANAGER_LIVENESS_STATE_DIR` is pointed at a fixture dir, and
the in-process module attribute is repointed with it (the module reads `STATE_DIR` at
import, so the env var alone cannot move an already-loaded module).

Run: python3 -m unittest discover -s scripts/tests -v
"""

import glob
import importlib.util
import io
import os
import pathlib
import subprocess
import sys
import tempfile
import time
import unittest
from contextlib import redirect_stdout

_HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPTS = os.path.dirname(_HERE)

_oq_spec = importlib.util.spec_from_file_location(
    "open_queue_standdown", os.path.join(SCRIPTS, "open-queue.py")
)
oq = importlib.util.module_from_spec(_oq_spec)
_oq_spec.loader.exec_module(oq)

TODAY = "2026-10-30"


def task_page(directory, name, frontmatter, body=""):
    """A task page carrying operator provenance on its flag (the admitted shape)."""
    path = os.path.join(directory, name + ".md")
    with open(path, "w", encoding="utf-8") as handle:
        handle.write("---\n%s\n---\n%s\n" % (frontmatter, body))


def topic_page(directory, name, goals):
    """A topic page whose body `## Goals` section lists `goals` — the population SC2 pins."""
    lines = ["---", "page_type: topic", "---", "", "## Goals", ""]
    lines += ["- [[%s]]" % goal for goal in goals]
    path = os.path.join(directory, name + ".md")
    with open(path, "w", encoding="utf-8") as handle:
        handle.write("\n".join(lines) + "\n")


def approved(names):
    """The shape `approved-not-started.py --json` emits."""
    return {
        "rows": [
            {
                "name": name,
                "approved_at": "2026-10-0%dT09:00:00+00:00" % (index % 9 + 1),
                "age_seconds": 60,
                "manager": None,
            }
            for index, name in enumerate(names)
        ],
        "tick_minutes": 30,
        "count": len(names),
    }


def unflagged(goals=None, extra=""):
    """The same row WITHOUT an operator flag — the negative control for the exemption.

    A row carrying no `flag:` is skipped `not flagged` by `select()`, so a probe that only
    asserts "not opened" passes even when the subject guard is deleted. The control asserts
    the REASON is `subject stood down`, which only the guard can produce.
    """
    lines = ["status: in_progress", "priority: 1"]
    if goals:
        lines.append("goals:")
        lines.extend("  - '[[%s]]'" % goal for goal in goals)
    if extra:
        lines.append(extra)
    return "\n".join(lines)


def flagged(goals=None, extra=""):
    """Frontmatter for an approved, operator-flagged task, optionally linked to goals."""
    lines = ["status: in_progress", "priority: 1", "flag: true", "flag_set_by: operator"]
    if goals:
        lines.append("goals:")
        lines.extend("  - '[[%s]]'" % goal for goal in goals)
    if extra:
        lines.append(extra)
    return "\n".join(lines)


class Base(unittest.TestCase):
    def setUp(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self.root = self._tmp.name
        self.tasks = os.path.join(self.root, "25 Tasks")
        self.topics = os.path.join(self.root, "23 Topics")
        self.goals = os.path.join(self.root, "24 Goals")
        self.state = os.path.join(self.root, "sweep-gate")
        for path in (self.tasks, self.topics, self.goals, self.state):
            os.makedirs(path)
        # ⚠️ Never the operator's real store: see the module docstring.
        self._saved_env = os.environ.get("MANAGER_LIVENESS_STATE_DIR")
        os.environ["MANAGER_LIVENESS_STATE_DIR"] = self.state
        self.addCleanup(self._restore)

    def _restore(self):
        if self._saved_env is None:
            os.environ.pop("MANAGER_LIVENESS_STATE_DIR", None)
        else:
            os.environ["MANAGER_LIVENESS_STATE_DIR"] = self._saved_env

    def marker(self, name):
        with open(os.path.join(self.state, name), "w", encoding="utf-8") as handle:
            handle.write("2026-11-12T20:45:58+0100\n")

    def clear(self, name):
        os.remove(os.path.join(self.state, name))

    def run_collect(self, names, tasks_dir=None, topics_dir=None, goals_dir=None):
        """`collect()` → `select(live=0, target=10)`: the seam every SC probe uses."""
        rows, skipped, err = oq.collect(
            tasks_dir or self.tasks,
            TODAY,
            approved_json=approved(names),
            topics_dir=topics_dir or self.topics,
            goals_dir=goals_dir or self.goals,
        )
        self.assertIsNone(err)
        opened, select_skipped = oq.select(rows, live=0, target=10)
        return opened, skipped + select_skipped


class GoalTierTest(Base):
    """SC1 — a flagged row outranks its goal's stand-down; an unflagged one does not."""

    def setUp(self):
        super().setUp()
        task_page(self.tasks, "under-stopped", flagged(["Stopped Goal"]))
        task_page(self.tasks, "under-stopped-plain", unflagged(["Stopped Goal"]))
        task_page(self.tasks, "under-open", flagged(["Open Goal"]))

    def test_a_flagged_row_opens_under_a_stopped_goal(self):
        self.marker("goal--stopped-goal.stopped")

        opened, skipped = self.run_collect(
            ["under-stopped", "under-stopped-plain", "under-open"])

        self.assertEqual(sorted(row["name"] for row in opened),
                         ["under-open", "under-stopped"])
        reasons = {row["name"]: row["reason"] for row in skipped}
        self.assertEqual(reasons.get("under-stopped-plain"), "subject stood down")

    def test_the_unflagged_control_still_stands_down(self):
        """The negative control — deleting the subject guard outright fails this."""
        self.marker("goal--stopped-goal.stopped")

        opened, skipped = self.run_collect(["under-stopped-plain"])

        self.assertEqual(opened, [])
        self.assertEqual([row["reason"] for row in skipped], ["subject stood down"])

    def test_clearing_the_marker_changes_the_reason_to_not_flagged(self):
        """The other direction — without it, a resolver that suppresses everything passes.

        An unflagged row is skipped either way, so the observable is the REASON: only the
        subject guard can produce `subject stood down`; once the marker is gone the row
        falls through to `select()`'s own `not flagged`.
        """
        self.marker("goal--stopped-goal.stopped")
        _, before = self.run_collect(["under-stopped-plain"])
        self.assertEqual([row["reason"] for row in before], ["subject stood down"])

        self.clear("goal--stopped-goal.stopped")

        _, after = self.run_collect(["under-stopped-plain"])
        self.assertEqual([row["reason"] for row in after], ["not flagged"])


class TopicTierTest(Base):
    """SC2 — a stopped topic suppresses through the body `## Goals` path."""

    def setUp(self):
        super().setUp()
        topic_page(self.topics, "Stopped Topic", ["A Goal"])
        topic_page(self.topics, "Open Topic", ["Other Goal"])
        task_page(self.tasks, "topic-task", flagged(["A Goal"]))
        task_page(self.tasks, "topic-task-plain", unflagged(["A Goal"]))
        task_page(self.tasks, "other-task", flagged(["Other Goal"]))

    def test_stopped_topic_suppresses_through_the_goals_body(self):
        self.marker("topic--stopped-topic.stopped")

        opened, skipped = self.run_collect(["topic-task", "other-task"])

        self.assertEqual(sorted(row["name"] for row in opened),
                         ["other-task", "topic-task"])
        self.assertEqual(skipped, [])

    def test_clearing_the_topic_marker_restores_the_row(self):
        self.marker("topic--stopped-topic.stopped")
        self.clear("topic--stopped-topic.stopped")

        opened, _ = self.run_collect(["topic-task", "other-task"])

        self.assertEqual(sorted(row["name"] for row in opened), ["other-task", "topic-task"])

    def test_a_task_named_directly_under_a_topic_is_suppressed(self):
        """A `## Goals` entry that IS a task title — the nearest-ancestor case."""
        topic_page(self.topics, "Stopped Topic", ["direct-task"])
        task_page(self.tasks, "direct-task", unflagged())
        self.marker("topic--stopped-topic.stopped")

        opened, skipped = self.run_collect(["direct-task"])

        self.assertEqual(opened, [])
        self.assertEqual([row["reason"] for row in skipped], ["subject stood down"])

    def test_the_unflagged_control_still_stands_down_under_a_topic(self):
        """The negative control — deleting the subject guard outright fails this."""
        self.marker("topic--stopped-topic.stopped")

        opened, skipped = self.run_collect(["topic-task-plain"])

        self.assertEqual(opened, [])
        self.assertEqual([row["reason"] for row in skipped], ["subject stood down"])


class TaskTierTest(Base):
    """SC3 — the task tier's own page field still suppresses (regression)."""

    def setUp(self):
        super().setUp()
        task_page(self.tasks, "stopped-row", flagged(extra="stopped: true"))
        task_page(self.tasks, "control-row", flagged())

    def test_task_tier_still_suppresses_and_the_control_still_opens(self):
        opened, skipped = self.run_collect(["stopped-row", "control-row"])

        self.assertEqual([row["name"] for row in opened], ["control-row"])
        self.assertEqual({row["name"]: row["reason"] for row in skipped}.get("stopped-row"),
                         "stopped")

    def test_clearing_the_field_restores_the_row(self):
        task_page(self.tasks, "stopped-row", flagged())

        opened, _ = self.run_collect(["stopped-row", "control-row"])

        self.assertEqual(sorted(row["name"] for row in opened),
                         ["control-row", "stopped-row"])


class CrossVaultCollisionTest(Base):
    """SC7 — the marker is keyed by subject slug, never by task title."""

    def setUp(self):
        super().setUp()
        self.other = os.path.join(self.root, "other-vault")
        self.other_tasks = os.path.join(self.other, "25 Tasks")
        self.other_topics = os.path.join(self.other, "23 Topics")
        self.other_goals = os.path.join(self.other, "24 Goals")
        for path in (self.other_tasks, self.other_topics, self.other_goals):
            os.makedirs(path)
        task_page(self.tasks, "Shared Title", unflagged(["Stopped Goal"]))
        task_page(self.other_tasks, "Shared Title", flagged(["Open Goal"]))

    def test_same_titled_task_in_the_other_vault_still_opens(self):
        self.marker("goal--stopped-goal.stopped")

        opened_a, skipped_a = self.run_collect(
            ["Shared Title"], tasks_dir=self.tasks, topics_dir=self.topics,
            goals_dir=self.goals,
        )
        opened_b, skipped_b = self.run_collect(
            ["Shared Title"], tasks_dir=self.other_tasks, topics_dir=self.other_topics,
            goals_dir=self.other_goals,
        )

        self.assertEqual(opened_a, [])
        self.assertEqual([row["reason"] for row in skipped_a], ["subject stood down"])
        self.assertEqual([row["name"] for row in opened_b], ["Shared Title"])
        self.assertEqual(skipped_b, [])


class GoalPageCollisionTest(Base):
    """A `## Goals` entry whose title is BOTH a goal page and a task file is a GOAL.

    `fleet_board.vault_index()` tests the goal table first for exactly this reason, and the
    live vault carries ~5 such titles (`Zero-Touch Container Build and Deploy` lists
    `builds are not tied to the mac`, which exists in `24 Goals/` and `25 Tasks/`). Testing
    the task table first sends the link into `task_topics` only, the goal→topic link is
    lost, and a stopped topic stops suppressing that goal's tasks — silently.
    """

    TITLE = "Builds Are Not Tied To The Mac"

    def setUp(self):
        super().setUp()
        # The collision: the same title as a goal page AND a task file.
        task_page(self.goals, self.TITLE, "page_type: goal\nstatus: in_progress")
        task_page(self.tasks, self.TITLE, "status: in_progress\nphase: planning")
        topic_page(self.topics, "Zero-Touch Container Build", [self.TITLE])
        task_page(self.tasks, "under-the-goal", unflagged([self.TITLE]))

    def test_a_stopped_topic_still_suppresses_through_a_colliding_title(self):
        self.marker("topic--zero-touch-container-build.stopped")

        opened, skipped = self.run_collect(["under-the-goal"])

        self.assertEqual(opened, [])
        self.assertEqual([row["reason"] for row in skipped], ["subject stood down"])


class ManagedByGoalTest(Base):
    """`managed_by` naming a goal page that no topic lists must still resolve.

    The goal set is the vault's goal PAGES, not "every title some topic happens to list" —
    otherwise a hand-authored `managed_by: [[Some Goal]]` resolves to nothing and the row
    opens under a stopped goal.
    """

    def setUp(self):
        super().setUp()
        task_page(self.goals, "Some Goal", "page_type: goal\nstatus: in_progress")
        task_page(self.tasks, "managed-row",
                  unflagged(extra="managed_by: '[[Some Goal]]'"))

    def test_a_managed_by_goal_is_suppressed_without_any_topic_listing_it(self):
        self.marker("goal--some-goal.stopped")

        opened, skipped = self.run_collect(["managed-row"])

        self.assertEqual(opened, [])
        self.assertEqual([row["reason"] for row in skipped], ["subject stood down"])

    def test_clearing_the_marker_changes_the_reason_to_not_flagged(self):
        self.marker("goal--some-goal.stopped")
        _, before = self.run_collect(["managed-row"])
        self.assertEqual([row["reason"] for row in before], ["subject stood down"])

        self.clear("goal--some-goal.stopped")

        _, after = self.run_collect(["managed-row"])
        self.assertEqual([row["reason"] for row in after], ["not flagged"])


class OneResolverTest(unittest.TestCase):
    """SC6 — the marker read is one function, and both consumers call it."""

    def test_no_python_definition_and_both_consumers_reference_the_go_field(self):
        # The predicate has ONE implementation: the Go `manager-liveness --json`
        # `stopped` field. The Python `def is_subject_stopped` that used to mirror it
        # was deleted with `scripts/manager-liveness.py`, so no Python file may define
        # it any more — the consumers delegate to the Go binary rather than calling one.
        hits = []
        for path in glob.glob(os.path.join(SCRIPTS, "*.py")):
            with open(path, encoding="utf-8") as handle:
                if "def is_subject_stopped" in handle.read():
                    hits.append(os.path.basename(path))

        self.assertEqual(hits, [], "the Python predicate is gone; the Go field is its only home")

        for consumer in ("open-queue.py", "adopt-orphans.py"):
            with open(os.path.join(SCRIPTS, consumer), encoding="utf-8") as handle:
                body = handle.read()
                self.assertIn("manager-liveness", body, consumer)
                self.assertIn('"stopped"', body, consumer)


class KeepaliveStillLeavesTest(Base):
    """SC5 — the restart path keeps not restarting a stood-down subject (regression).

    ⚠️ **Asserted on the decision output, never by spawning a session.** The verdict is
    the guard; a real restart would touch the live fleet.

    The loop state is read for real, through `manager-liveness.py --state` against the
    fixture state dir, so the marker reaches this path exactly as it does in production.
    Only the SESSION probe is stubbed: a fabricated id cannot read LIVE, and a `leave` on
    a `restart`-shaped fixture would pass for the wrong reason.
    """

    TOPIC_PAGE = """---
page_type: topic
status: in_progress
phase: execution
claude_session_id: sid-1
---
## Goals
- [[A Goal]]
"""

    def setUp(self):
        super().setUp()
        self.vault = pathlib.Path(self.root) / "vault"
        (self.vault / "23 Topics").mkdir(parents=True)
        (self.vault / "23 Topics" / "A Topic.md").write_text(self.TOPIC_PAGE, encoding="utf-8")
        # A cadence record aged past the stale limit: the manager reads as LAPSED, which is
        # what makes `restart` the verdict once the marker is gone.
        cadence = os.path.join(self.state, "topic--a-topic.cadence")
        with open(cadence, "w", encoding="utf-8") as handle:
            handle.write("300\n")
        old = time.time() - 86_400
        os.utime(cadence, (old, old))

        spec = importlib.util.spec_from_file_location(
            "topic_keepalive_standdown", os.path.join(SCRIPTS, "topic-keepalive.py")
        )
        self.k = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(self.k)
        self._saved_verdict = self.k.session_verdict
        self.k.session_verdict = lambda sid: "LIVE"
        self.addCleanup(self._restore_keepalive)

    def _restore_keepalive(self):
        self.k.session_verdict = self._saved_verdict

    def verdict(self):
        out = io.StringIO()
        with redirect_stdout(out):
            rc = self.k.main(
                ["--vault", str(self.vault), "--subject", "A Topic", "--branch", "topic",
                 "--now", str(time.time())]
            )
        self.assertEqual(0, rc)
        return out.getvalue().splitlines()[0]

    def test_a_stood_down_subject_is_left_alone(self):
        self.marker("topic--a-topic.stopped")

        self.assertEqual("leave", self.verdict())

    def test_clearing_the_marker_lets_the_lapse_be_restarted(self):
        self.marker("topic--a-topic.stopped")
        self.clear("topic--a-topic.stopped")

        self.assertEqual("restart", self.verdict())


if __name__ == "__main__":
    unittest.main()
