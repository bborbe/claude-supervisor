#!/usr/bin/env python3
"""Tests for scripts/approved-not-started.py.

Each case guards a defect the line has actually shipped or was filed against:

  * frontmatter-only reading -- a whole-file scan matches keys quoted in task-body
    prose and approves a task on the strength of a sentence *about* approval.
  * the 30-minute tick, asserted in BOTH directions -- a row 31 minutes old is listed
    and a row 29 minutes old is not, because a one-sided fixture passes on a script
    that lists everything.
  * `unknown` on an unreadable registry, never `0` -- the `None`-not-`0` rule from
    `docs/pane-reads.md`. An empty fleet and a failed read must not render the same,
    and only one of them is a fact about the fleet.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import tempfile
import unittest
from unittest import mock
from datetime import datetime, timedelta, timezone

# Side effect only: points the start-time cache at an isolated per-run store, in one shared
# home so five suites cannot each assign the same key and leave only the last standing.
import start_cache_isolation  # noqa: E402,F401
from endpoint_fixture import FixtureEndpoint, row as heartbeat_row  # noqa: E402

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "approved-not-started.py")

_spec = importlib.util.spec_from_file_location("approved_not_started", _SCRIPT)
ans = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ans)

NOW = datetime(2026, 10, 1, 22, 0, 0, tzinfo=timezone.utc)


def task_file(directory, name, frontmatter, body=""):
    path = os.path.join(directory, name + ".md")
    with open(path, "w", encoding="utf-8") as handle:
        handle.write("---\n%s\n---\n%s\n" % (frontmatter, body))
    return path


def row(name, age_minutes, manager=None, cls="never_started"):
    return {
        "name": name,
        "approved_at": (NOW - timedelta(minutes=age_minutes)).isoformat(),
        "age_seconds": age_minutes * 60,
        "manager": manager,
        "class": cls,
    }


class Frontmatter(unittest.TestCase):
    def test_extracts_only_the_frontmatter_block(self):
        text = "---\nstatus: in_progress\n---\n\nstatus: completed\n"
        self.assertEqual(ans.frontmatter(text), "status: in_progress")

    def test_body_prose_does_not_leak_in(self):
        """The bug this guards: a body line quoting a key read as a real claim."""
        text = (
            "---\nstatus: next\n---\n\n"
            "This task is about `approved_at` and why a row without one is not approved.\n"
        )
        self.assertNotIn("approved_at", ans.frontmatter(text))

    def test_missing_frontmatter_is_empty(self):
        self.assertEqual(ans.frontmatter("no frontmatter here\n"), "")


class ParseIso(unittest.TestCase):
    def test_offset_timestamp(self):
        parsed = ans.parse_iso("2026-10-01T21:45:08.137545+02:00")
        self.assertEqual(parsed.astimezone(timezone.utc).hour, 19)

    def test_zulu_suffix(self):
        self.assertEqual(ans.parse_iso("2026-09-28T00:00:00Z").tzinfo, timezone.utc)

    def test_date_only(self):
        self.assertEqual(ans.parse_iso("2026-09-28").date().isoformat(), "2026-09-28")

    def test_quoted_value(self):
        self.assertIsNotNone(ans.parse_iso('"2026-09-28"'))

    def test_garbage_is_none(self):
        self.assertIsNone(ans.parse_iso("not a date"))

    def test_absent_is_none(self):
        self.assertIsNone(ans.parse_iso(None))
        self.assertIsNone(ans.parse_iso(""))


class FormatAge(unittest.TestCase):
    def test_minutes(self):
        self.assertEqual(ans.format_age(45 * 60), "45m")

    def test_hours(self):
        self.assertEqual(ans.format_age((7 * 60 + 35) * 60), "7h35m")

    def test_days(self):
        self.assertEqual(ans.format_age((2 * 24 + 3) * 3600), "2d3h")

    def test_negative_clamps_to_zero(self):
        self.assertEqual(ans.format_age(-90), "0m")


class ManagerFor(unittest.TestCase):
    """The column delegates to `fleet-board.manager_for_goal` — one rule, no second matcher.

    Every case builds a real vault root, because the rule is page-resolving: a subject
    must name a goal page (or a topic page declaring it) to have a manager. That is the
    same predicate the approval gate uses, which is the whole point — before this
    change the column matched a bare session name and could disagree with the gate.
    """

    def setUp(self):
        self.root = tempfile.mkdtemp()
        self.tasks = os.path.join(self.root, "25 Tasks")
        self.goals = os.path.join(self.root, "24 Goals")
        self.topics = os.path.join(self.root, "23 Topics")
        for path in (self.tasks, self.goals, self.topics):
            os.makedirs(path, exist_ok=True)

    def _goal_page(self, title):
        with open(os.path.join(self.goals, title + ".md"), "w", encoding="utf-8") as handle:
            handle.write("---\npage_type: goal\n---\n\n# Success Criteria\n")
        return title

    def _topic_page(self, title, *declared):
        body = "---\npage_type: topic\n---\n\n## Goals\n\n" + "".join(
            "- [[%s]]\n" % goal for goal in declared
        )
        with open(os.path.join(self.topics, title + ".md"), "w", encoding="utf-8") as handle:
            handle.write(body)
        return title

    def _manager_for(self, goals, manager_name, managed_by=None):
        fb = ans.fleet_board()
        index = fb.vault_index([self.root])
        registry = {"sid-1": {"status": "running", "name": manager_name, "cwd": ""}}
        return ans.manager_for(goals, managed_by, index, registry, {}, set())

    def test_exact_goal_title_match(self):
        self._goal_page("Manager Layer")
        self.assertEqual(
            self._manager_for(["[[Manager Layer]]"], "Manager Layer"), "Manager Layer"
        )

    def test_manager_suffix_allowed(self):
        self._goal_page("Manager Layer")
        self.assertEqual(
            self._manager_for(["[[Manager Layer]]"], "Manager Layer Manager"),
            "Manager Layer Manager",
        )

    def test_topic_manager_owns_the_goal_it_declares(self):
        """The 2026-11-28 fix: a topic-managed goal must not read `unmanaged` here."""
        self._goal_page("Goal A")
        self._topic_page("Topic T", "Goal A")
        self.assertEqual(self._manager_for(["[[Goal A]]"], "Topic T"), "Topic T")

    def test_a_bare_session_name_with_no_page_is_not_a_manager(self):
        """Negative control for the one-rule change — the old matcher matched this."""
        self.assertIsNone(self._manager_for(["[[Goal A]]"], "Goal A"))
        self.assertIsNone(self._manager_for([], "Goal A"))

    def test_no_live_manager_is_none(self):
        self._goal_page("Manager Layer")
        self.assertIsNone(self._manager_for(["[[Manager Layer]]"], "Somebody Else"))

    def test_no_goals_is_none(self):
        self._goal_page("Manager Layer")
        self.assertIsNone(self._manager_for([], "Manager Layer"))

    def test_managed_by_beats_the_goals_order(self):
        """The doc's tier 1 — the row's own `managed_by` subject wins over its `goals:`."""
        self._goal_page("Goal A")
        self._goal_page("Goal B")
        fb = ans.fleet_board()
        index = fb.vault_index([self.root])
        registry = {
            "sid-a": {"status": "running", "name": "Goal A Manager", "cwd": ""},
            "sid-b": {"status": "running", "name": "Goal B Manager", "cwd": ""},
        }
        self.assertEqual(
            ans.manager_for(["[[Goal A]]"], "[[Goal B]]", index, registry, {}, set()),
            "Goal B Manager",
        )

    def test_absent_managed_by_falls_through_to_goals(self):
        self._goal_page("Goal A")
        self.assertEqual(self._manager_for(["[[Goal A]]"], "Goal A Manager"), "Goal A Manager")
        self.assertEqual(
            self._manager_for(["[[Goal A]]"], "Goal A Manager", None), "Goal A Manager"
        )

    def test_unresolvable_managed_by_falls_through_to_goals(self):
        self._goal_page("Goal A")
        self.assertEqual(
            self._manager_for(["[[Goal A]]"], "Goal A Manager", "[[Nobody]]"),
            "Goal A Manager",
        )


class Collect(unittest.TestCase):
    def setUp(self):
        # `collect` derives the vault root from the tasks dir's parent, because the
        # ownership rule resolves a subject to a PAGE. The fixture must therefore look
        # like a vault, not like a bare directory of task files.
        self.root = tempfile.mkdtemp()
        self.dir = os.path.join(self.root, "25 Tasks")
        self.goals = os.path.join(self.root, "24 Goals")
        self.topics = os.path.join(self.root, "23 Topics")
        for path in (self.dir, self.goals, self.topics):
            os.makedirs(path, exist_ok=True)

    def _goal_page(self, title):
        with open(os.path.join(self.goals, title + ".md"), "w", encoding="utf-8") as handle:
            handle.write("---\npage_type: goal\n---\n\n# Success Criteria\n")

    def _collect(self, live):
        return ans.collect(self.dir, live, NOW)

    def test_approved_without_a_session_is_included(self):
        task_file(
            self.dir,
            "Build claude-interactive",
            "approved_at: 2026-10-01T14:06:25.41417+02:00\nstatus: next\nphase: planning",
        )
        rows = self._collect([])
        self.assertEqual([r["name"] for r in rows], ["Build claude-interactive"])

    def test_an_operator_flag_is_the_approval(self):
        """Ruling 2026-11-15: a flagged row is approved — no `approved_at` is written."""
        task_file(
            self.dir,
            "Flagged",
            "status: in_progress\nphase: todo\nflag: true\nflag_set_by: operator\n"
            "flag_set_at: 2026-11-15T09:00:00+01:00",
        )
        rows = self._collect([])
        self.assertEqual([r["name"] for r in rows], ["Flagged"])
        self.assertEqual(rows[0]["approved_at"], "2026-11-15T09:00:00+01:00")

    def test_a_flag_dead_worker_row_is_orphaned(self):
        task_file(
            self.dir,
            "Flagged-died",
            "status: in_progress\nphase: execution\nflag: true\nflag_set_by: operator\n"
            "claude_session_id: dead-1",
        )
        rows = self._collect([])
        self.assertEqual([(r["name"], r["class"]) for r in rows], [("Flagged-died", "orphaned")])

    def test_an_agent_set_flag_is_not_an_approval(self):
        task_file(
            self.dir,
            "Agent-flagged",
            "status: in_progress\nphase: todo\nflag: true\nflag_set_by: claude-session-1",
        )
        task_file(self.dir, "Bare-flag", "status: in_progress\nphase: todo\nflag: true")
        self.assertEqual(self._collect([]), [])

    def test_approved_with_a_live_session_is_excluded(self):
        """A recorded id is not an owner -- it must be probed, not trusted."""
        task_file(
            self.dir,
            "Started",
            "approved_at: 2026-10-01T21:00:00+00:00\nstatus: in_progress\n"
            "claude_session_id: abc-123",
        )
        rows = self._collect([{"sessionId": "abc-123", "name": "Started", "alive": True}])
        self.assertEqual(rows, [])

    def test_approved_with_a_dead_session_is_included(self):
        task_file(
            self.dir,
            "Died",
            "approved_at: 2026-10-01T21:00:00+00:00\nstatus: in_progress\n"
            "claude_session_id: dead-456",
        )
        rows = self._collect([{"sessionId": "live-789", "name": "Other", "alive": True}])
        self.assertEqual([r["name"] for r in rows], ["Died"])

    def test_terminal_statuses_are_excluded(self):
        for i, status in enumerate(("completed", "aborted", "hold", "backlog")):
            task_file(
                self.dir,
                "Terminal %d" % i,
                "approved_at: 2026-09-01T00:00:00Z\nstatus: %s" % status,
            )
        self.assertEqual(self._collect([]), [])

    def test_no_approved_at_is_excluded(self):
        task_file(self.dir, "Unapproved", "status: next\nphase: todo")
        self.assertEqual(self._collect([]), [])

    def test_unparseable_approved_at_is_excluded(self):
        task_file(self.dir, "Bad date", "approved_at: someday\nstatus: next")
        self.assertEqual(self._collect([]), [])

    def test_no_frontmatter_is_excluded(self):
        with open(os.path.join(self.dir, "Bare.md"), "w", encoding="utf-8") as handle:
            handle.write("just a body\n")
        self.assertEqual(self._collect([]), [])

    def test_body_prose_naming_approved_at_does_not_approve(self):
        task_file(
            self.dir,
            "Prose only",
            "status: next",
            body="This row mentions approved_at but carries none.",
        )
        self.assertEqual(self._collect([]), [])

    def test_oldest_first(self):
        task_file(self.dir, "Newer", "approved_at: 2026-10-01T21:00:00Z\nstatus: next")
        task_file(self.dir, "Older", "approved_at: 2026-09-01T00:00:00Z\nstatus: next")
        self.assertEqual([r["name"] for r in self._collect([])], ["Older", "Newer"])

    def test_manager_joined_from_goals(self):
        self._goal_page("Manager Layer")
        task_file(
            self.dir,
            "Owned",
            "approved_at: 2026-10-01T21:00:00Z\nstatus: next\n"
            "goals:\n    - '[[Manager Layer]]'",
        )
        rows = self._collect([{"sessionId": "sid", "name": "Manager Layer", "alive": True}])
        self.assertEqual(rows[0]["manager"], "Manager Layer")

    def test_topic_managed_goal_is_joined_not_null(self):
        """The 2026-11-28 defect, at the column: the gate accepted this goal while the
        row read `manager: null`, so the two reads disagreed. Now both use one rule."""
        self._goal_page("Goal A")
        with open(os.path.join(self.topics, "Topic T.md"), "w", encoding="utf-8") as handle:
            handle.write("---\npage_type: topic\n---\n\n## Goals\n\n- [[Goal A]]\n")
        task_file(
            self.dir,
            "Topic managed",
            "approved_at: 2026-10-01T21:00:00Z\nstatus: next\n"
            "goals:\n    - '[[Goal A]]'",
        )
        rows = self._collect([{"sessionId": "sid", "name": "Topic T", "alive": True}])
        self.assertEqual(rows[0]["manager"], "Topic T")

    def test_a_dead_manager_does_not_fill_the_column(self):
        """Liveness gates the column exactly as it gates the approval."""
        self._goal_page("Manager Layer")
        task_file(
            self.dir,
            "Owned",
            "approved_at: 2026-10-01T21:00:00Z\nstatus: next\n"
            "goals:\n    - '[[Manager Layer]]'",
        )
        rows = self._collect([{"sessionId": "sid", "name": "Manager Layer", "alive": False}])
        self.assertIsNone(rows[0]["manager"])


class Render(unittest.TestCase):
    def test_empty_is_a_zero_line(self):
        self.assertEqual(
            ans.render([], ans.TICK_MINUTES),
            "approved, not started: 0\n  never started: 0 → open · orphaned: 0 → reopen",
        )

    def test_head_line_shape(self):
        """The head is the first line — the row is also over the tick, so it repeats below."""
        line = ans.render([row("Build claude-interactive", 7 * 60 + 35)], ans.TICK_MINUTES)
        self.assertEqual(
            line.splitlines()[0],
            "approved, not started: 1 · oldest 7h35m (Build claude-interactive)",
        )

    def test_row_over_the_tick_is_listed(self):
        line = ans.render([row("Slow", 31)], ans.TICK_MINUTES)
        self.assertIn("Slow", line)
        self.assertIn("over one tick (30m)", line)

    def test_row_under_the_tick_is_not_listed(self):
        """The other half of the fixture -- a one-sided test passes on a list-everything bug."""
        line = ans.render([row("Fresh", 29)], ans.TICK_MINUTES)
        self.assertIn("Fresh", line)  # it is the oldest, so it heads the line
        self.assertNotIn("over one tick", line)

    def test_both_sides_in_one_render(self):
        line = ans.render([row("Old", 31), row("Fresh", 29)], ans.TICK_MINUTES)
        self.assertIn("Old", line)
        self.assertNotIn("Fresh", line)

    def test_unmanaged_is_named_not_hidden(self):
        line = ans.render([row("Orphan", 45)], ans.TICK_MINUTES)
        self.assertIn("manager unmanaged", line)

    def test_tick_is_thirty_minutes(self):
        self.assertEqual(ans.TICK_MINUTES, 30)


class Split(unittest.TestCase):
    """The class split — never started vs orphaned, each counted on its own predicate.

    The fixture holds one row per state the split must separate: never started (no id),
    orphaned (an id the live set does not hold), running (an id it does hold), and a
    terminal row. Only the first two may be counted, once each, and they must sum to the
    total the head line prints — the running row is the negative control, because a split
    that reclassified running work would still sum if it also inflated the total.
    """

    LIVE = [{"sessionId": "live-1", "name": "Running", "alive": True}]

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        task_file(self.dir, "Never started", "approved_at: 2026-10-01T20:00:00Z\nstatus: next")
        task_file(
            self.dir,
            "Orphaned",
            "approved_at: 2026-10-01T19:00:00Z\nstatus: in_progress\nclaude_session_id: dead-1",
        )
        task_file(
            self.dir,
            "Running",
            "approved_at: 2026-10-01T18:00:00Z\nstatus: in_progress\nclaude_session_id: live-1",
        )
        task_file(
            self.dir,
            "Done",
            "approved_at: 2026-10-01T17:00:00Z\nstatus: completed\nclaude_session_id: dead-2",
        )

    def test_each_row_carries_its_class(self):
        rows = ans.collect(self.dir, self.LIVE, NOW)
        self.assertEqual(
            {r["name"]: r["class"] for r in rows},
            {"Never started": "never_started", "Orphaned": "orphaned"},
        )

    def test_split_counts_one_of_each_and_sums_to_the_total(self):
        rows = ans.collect(self.dir, self.LIVE, NOW)
        never, orphaned = ans.split(rows)
        self.assertEqual((never, orphaned), (1, 1))
        self.assertEqual(never + orphaned, len(rows))
        self.assertEqual(len(rows), 2)

    def test_a_live_id_counts_in_neither(self):
        """Negative control: the running row must not reach either class."""
        rows = ans.collect(self.dir, self.LIVE, NOW)
        self.assertNotIn("Running", [r["name"] for r in rows])
        # And the same row, once its session is gone, IS orphaned — the control can fire.
        rows = ans.collect(self.dir, [], NOW)
        self.assertEqual(
            {r["name"]: r["class"] for r in rows}["Running"], "orphaned"
        )
        self.assertEqual(ans.split(rows), (1, 2))

    def test_a_row_without_a_class_is_counted_in_neither(self):
        """No remainder arithmetic — an unclassified row breaks the sum instead of hiding."""
        rows = [row("A", 10), row("B", 10, cls="orphaned"), row("C", 10, cls=None)]
        never, orphaned = ans.split(rows)
        self.assertEqual((never, orphaned), (1, 1))
        self.assertNotEqual(never + orphaned, len(rows))

    def test_an_unclassified_over_tick_row_is_labelled_not_dropped(self):
        text = ans.render([row("Odd", 45, cls=None)], ans.TICK_MINUTES)
        self.assertIn("· Odd — 45m — unclassified — manager unmanaged", text)
        self.assertIn("never started: 0 → open · orphaned: 0 → reopen", text)

    def test_render_prints_both_numbers_with_their_levers(self):
        rows = ans.collect(self.dir, self.LIVE, NOW)
        lines = ans.render(rows, ans.TICK_MINUTES).splitlines()
        self.assertTrue(lines[0].startswith("approved, not started: 2 · oldest "))
        self.assertEqual(lines[1], "  never started: 1 → open · orphaned: 1 → reopen")

    def test_over_tick_rows_name_their_class(self):
        rows = ans.collect(self.dir, self.LIVE, NOW)
        text = ans.render(rows, ans.TICK_MINUTES)
        self.assertIn("· Orphaned — ", text)
        self.assertIn(" — orphaned — manager ", text)
        self.assertIn(" — never started — manager ", text)

    def test_json_carries_both_counts(self):
        stdout = io.StringIO()
        with mock.patch.object(ans, "read_live", return_value=self.LIVE), \
                contextlib.redirect_stdout(stdout):
            code = ans.main(["--tasks-dir", self.dir, "--json", "--now", NOW.isoformat()])
        self.assertEqual(code, 0)
        payload = json.loads(stdout.getvalue())
        self.assertEqual(payload["count"], 2)
        self.assertEqual(payload["never_started"], 1)
        self.assertEqual(payload["orphaned"], 1)


class UnreadableRegistry(unittest.TestCase):
    """SC3 -- the `None`-not-`0` rule, probed by pointing the registry at nothing."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        task_file(self.dir, "Waiting", "approved_at: 2026-10-01T21:00:00Z\nstatus: next")
        # A readable identity registry holding one session, plus a fixture endpoint holding one
        # LIVE row — `session-liveness.py --list` reports a list only when BOTH the endpoint
        # (liveness) and the registry (names) were read. ⚠️ **The endpoint row is not decoration:
        # an EMPTY endpoint no longer requires the registry** — `session-liveness.py` decides the
        # empty case before it reads the registry, so a readable-but-empty store returns a clean
        # `[]` whatever the registry does. The registry-unreadable path this class probes is only
        # reachable while the endpoint actually holds a live row, which is why the fixture carries
        # one. The endpoint is a fixture on an ephemeral port pointed at through
        # `$ATTENTION_STORE_URL`, so the real store on this machine cannot turn the clean-run
        # assertion below into a failure when the store is down.
        self.registry = tempfile.mkdtemp()
        with open(os.path.join(self.registry, "%d.json" % os.getpid()), "w", encoding="utf-8") as handle:
            json.dump({"pid": os.getpid(), "sessionId": "live-session-1", "name": "Live"}, handle)
        self.heartbeat = tempfile.mkdtemp()
        self._endpoint = FixtureEndpoint([heartbeat_row("live-session-1")])
        self._endpoint.__enter__()
        self._prior_url = os.environ.get("ATTENTION_STORE_URL")
        os.environ["ATTENTION_STORE_URL"] = self._endpoint.url

    def tearDown(self):
        if self._prior_url is None:
            os.environ.pop("ATTENTION_STORE_URL", None)
        else:
            os.environ["ATTENTION_STORE_URL"] = self._prior_url
        self._endpoint.__exit__(None, None, None)

    def test_read_live_returns_none_not_an_empty_list(self):
        self.assertIsNone(ans.read_live("/nonexistent-registry-dir-xyz"))

    def test_main_prints_unknown_and_exits_non_zero(self):
        stdout, stderr = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            code = ans.main(["--tasks-dir", self.dir, "--registry-dir", "/nonexistent-registry-dir-xyz"])
        self.assertNotEqual(code, 0)
        # The line reaches stdout so a caller that captured only stdout renders a failed
        # read rather than a clean round; the explanation lands on stderr. It is never a count.
        self.assertEqual(
            stdout.getvalue().strip().splitlines(),
            [
                "approved, not started: unknown",
                "  never started: unknown → open · orphaned: unknown → reopen",
            ],
        )
        self.assertIn("unreadable", stderr.getvalue())
        self.assertNotIn("approved, not started: 0", stdout.getvalue() + stderr.getvalue())

    def test_a_clean_run_still_prints_the_count_on_stdout(self):
        """The negative control — the stdout line must not be `unknown` when the read worked."""
        stdout = io.StringIO()
        with contextlib.redirect_stdout(stdout):
            code = ans.main(
                [
                    "--tasks-dir", self.dir,
                    "--registry-dir", self.registry,
                    "--heartbeat-dir", self.heartbeat,
                ]
            )
        self.assertEqual(code, 0)
        self.assertNotIn("unknown", stdout.getvalue())
        # The headline is the FIRST line, not the whole stream: `render` appends the per-row
        # delta section beneath it, so anchoring on the full output fails on a render that is
        # working exactly as intended. Measured 2026-10-01 → 2026-10-03: this assertion was
        # red on master for two days, because `0e8b9ec` added that section and only this test
        # still expected one line.
        #
        # Shape, not an exact age: this run reads the real clock, so pinning the duration
        # would make the test fail the moment the fixture date passes.
        headline = stdout.getvalue().strip().splitlines()[0]
        self.assertRegex(
            headline,
            r"^approved, not started: 1 · oldest \d+[mhd]+\d*[mh]? \(Waiting\)$",
        )
        # And the section beneath it actually renders the row, so this stays a positive
        # control: a headline-only assertion passes on a render that dropped every row.
        self.assertIn("manager unmanaged", stdout.getvalue())

    def test_missing_tasks_dir_is_a_usage_error(self):
        stderr = io.StringIO()
        with contextlib.redirect_stderr(stderr):
            code = ans.main(["--tasks-dir", "/nonexistent-tasks-dir-xyz"])
        self.assertEqual(code, 1)


class ClaimJoin(unittest.TestCase):
    """`collect` joins the claim ledger and reports the assignee/role columns (Task C)."""

    def setUp(self):
        self.root = tempfile.mkdtemp()
        self.dir = os.path.join(self.root, "25 Tasks")
        for path in (self.dir, os.path.join(self.root, "24 Goals"), os.path.join(self.root, "23 Topics")):
            os.makedirs(path, exist_ok=True)
        self.ledger = os.path.join(self.root, "task-claims.json")

    def _ledger(self, entries):
        with open(self.ledger, "w", encoding="utf-8") as handle:
            json.dump({"version": 1, "claims": entries}, handle)

    def _collect(self):
        with mock.patch.object(ans, "TASK_CLAIMS", self.ledger):
            return ans.collect(self.dir, [], NOW)

    def test_assignee_role_and_claim_are_joined(self):
        task_file(
            self.dir,
            "Claimed",
            "approved_at: 2026-10-01T21:00:00+00:00\nstatus: in_progress\nphase: planning\n"
            "assignee: Some Manager\nrole: agent\ntask_identifier: id-1",
        )
        self._ledger(
            {
                "whatever/Claimed": {
                    "vault": self.root,
                    "task": "Claimed",
                    "manager": "Some Manager",
                    "worker_session_id": None,
                }
            }
        )
        rows = self._collect()
        self.assertEqual(len(rows), 1)
        self.assertEqual(rows[0]["assignee"], "Some Manager")
        self.assertEqual(rows[0]["role"], "agent")
        self.assertEqual(rows[0]["task_identifier"], "id-1")
        self.assertEqual(rows[0]["claim"]["manager"], "Some Manager")

    def test_another_vaults_claim_does_not_answer(self):
        """A same-titled task in another vault's ledger must not answer for this one."""
        task_file(
            self.dir,
            "Same",
            "approved_at: 2026-10-01T21:00:00+00:00\nstatus: in_progress\nphase: planning\n"
            "assignee: bborbe",
        )
        self._ledger(
            {"other/Same": {"vault": "/elsewhere/other", "task": "Same", "manager": "Other"}}
        )
        rows = self._collect()
        self.assertIsNone(rows[0]["claim"])

    def test_unreadable_ledger_is_unknown_not_empty(self):
        """A ledger that will not parse is UNKNOWN, never 'no claims'."""
        task_file(
            self.dir,
            "Row",
            "approved_at: 2026-10-01T21:00:00+00:00\nstatus: in_progress\nphase: planning\n"
            "assignee: bborbe",
        )
        with open(self.ledger, "w", encoding="utf-8") as handle:
            handle.write("{not json")
        rows = self._collect()
        self.assertEqual(rows[0]["claim"], "unknown")


class CohortRead(unittest.TestCase):
    """SC3's cohort read — the four buckets are disjoint (Task C)."""

    def _cohort(self, ids):
        path = os.path.join(tempfile.mkdtemp(), "cohort.json")
        with open(path, "w", encoding="utf-8") as handle:
            json.dump({"count": len(ids), "rows": [{"task_identifier": i} for i in ids]}, handle)
        return path

    def _rows(self):
        return [
            {"task_identifier": "r1", "assignee": "bborbe", "claim": None},
            {"task_identifier": "r2", "assignee": "Mgr", "claim": {"worker_session_id": "s2"}},
            {"task_identifier": "r3", "assignee": "Mgr", "claim": {"worker_session_id": None}},
            {"task_identifier": "r4", "assignee": "bborbe", "claim": None},
        ]

    def test_buckets_are_disjoint(self):
        result, error = ans.cohort_read(
            self._rows(), self._cohort(["r1", "r2", "r3", "r4", "gone"])
        )
        self.assertIsNone(error)
        self.assertEqual(result["cohort"], 5)
        self.assertEqual(result["remaining"], 2)  # r1, r4
        self.assertEqual(result["moved"], 1)  # r2
        self.assertEqual(result["claimed_not_started"], 1)  # r3
        self.assertEqual(result["unclaimed_moved"], 1)  # gone

    def test_unknown_claim_is_never_moved(self):
        rows = [{"task_identifier": "r1", "assignee": "bborbe", "claim": "unknown"}]
        result, error = ans.cohort_read(rows, self._cohort(["r1"]))
        self.assertIsNone(error)
        self.assertEqual(result["moved"], 0)
        self.assertEqual(result["unclaimed_moved"], 1)

    def test_an_absent_row_with_a_claim_is_moved_not_bypassed(self):
        """A row that started leaves the live set; its claim still makes it moved."""
        rows = [{"task_identifier": "r1", "assignee": "bborbe", "claim": None}]
        path = os.path.join(tempfile.mkdtemp(), "cohort.json")
        with open(path, "w", encoding="utf-8") as handle:
            json.dump(
                {
                    "rows": [
                        {"task_identifier": "r1", "name": "Row One"},
                        {"task_identifier": "r2", "name": "Row Two"},
                    ]
                },
                handle,
            )
        result, error = ans.cohort_read(rows, path, {"Row Two": {"worker_session_id": "s2"}})
        self.assertIsNone(error)
        self.assertEqual(result["moved"], 1)
        self.assertEqual(result["unclaimed_moved"], 0)

    def test_an_absent_row_without_a_claim_is_unclaimed_moved(self):
        rows = [{"task_identifier": "r1", "assignee": "bborbe", "claim": None}]
        path = os.path.join(tempfile.mkdtemp(), "cohort.json")
        with open(path, "w", encoding="utf-8") as handle:
            json.dump({"rows": [{"task_identifier": "r2", "name": "Row Two"}]}, handle)
        result, error = ans.cohort_read(rows, path, {})
        self.assertIsNone(error)
        self.assertEqual(result["unclaimed_moved"], 1)

    def test_duplicates_and_malformed_members_are_reported(self):
        path = os.path.join(tempfile.mkdtemp(), "cohort.json")
        with open(path, "w", encoding="utf-8") as handle:
            json.dump(
                {
                    "rows": [
                        {"task_identifier": "r1"},
                        {"task_identifier": "r1"},
                        {"no_identifier": True},
                    ]
                },
                handle,
            )
        result, error = ans.cohort_read([], path, {})
        self.assertIsNone(error)
        self.assertEqual(result["cohort"], 1)
        self.assertEqual(result["malformed"], 1)

    def test_an_absent_row_is_joined_by_its_task_file(self):
        """The documented cohort carries only `task_identifier`; the join is the file."""
        root = tempfile.mkdtemp()
        tasks = os.path.join(root, "25 Tasks")
        os.makedirs(tasks)
        task_file(
            tasks,
            "Started Row",
            "approved_at: 2026-10-01T21:00:00+00:00\nstatus: in_progress\n"
            "phase: execution\ntask_identifier: id-9",
        )
        path = os.path.join(root, "cohort.json")
        with open(path, "w", encoding="utf-8") as handle:
            json.dump({"rows": [{"task_identifier": "id-9"}]}, handle)
        result, error = ans.cohort_read(
            [], path, {"Started Row": {"worker_session_id": "s9"}}, tasks
        )
        self.assertIsNone(error)
        self.assertEqual(result["moved"], 1)
        self.assertEqual(result["unclaimed_moved"], 0)

    def test_unreadable_cohort_is_an_error(self):
        result, error = ans.cohort_read([], "/nonexistent-cohort.json")
        self.assertIsNone(result)
        self.assertIn("cannot read cohort file", error)


class CohortCli(unittest.TestCase):
    """`--cohort` through `main` — the CLI path, not only the helper."""

    def setUp(self):
        self.root = tempfile.mkdtemp()
        self.dir = os.path.join(self.root, "25 Tasks")
        for path in (
            self.dir,
            os.path.join(self.root, "24 Goals"),
            os.path.join(self.root, "23 Topics"),
        ):
            os.makedirs(path, exist_ok=True)
        task_file(
            self.dir,
            "Waiting",
            "approved_at: 2026-10-01T21:00:00+00:00\nstatus: in_progress\n"
            "phase: planning\nassignee: bborbe\ntask_identifier: id-1",
        )
        self.cohort = os.path.join(self.root, "cohort.json")
        with open(self.cohort, "w", encoding="utf-8") as handle:
            json.dump({"count": 1, "rows": [{"task_identifier": "id-1"}]}, handle)

    def test_cohort_cli_emits_the_buckets(self):
        stdout = io.StringIO()
        with mock.patch.object(ans, "read_live", return_value=[]), \
                mock.patch.object(ans, "TASK_CLAIMS", os.path.join(self.root, "none.json")), \
                contextlib.redirect_stdout(stdout):
            code = ans.main(
                ["--tasks-dir", self.dir, "--cohort", self.cohort, "--now", NOW.isoformat()]
            )
        self.assertEqual(code, 0)
        payload = json.loads(stdout.getvalue())
        self.assertEqual(payload["cohort"], 1)
        self.assertEqual(payload["remaining"], 1)
        self.assertEqual(payload["claimed_not_started"], 0)


if __name__ == "__main__":
    unittest.main()
