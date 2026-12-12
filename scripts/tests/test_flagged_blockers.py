#!/usr/bin/env python3
"""Tests for `scripts/flagged-blockers.py` and the `post-batch --intro` body.

Every case is a fixture — none reads the live census, vault-api or the liveness endpoint.
"""

import importlib.util
import os
import re
import unittest

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPTS = os.path.dirname(HERE)


def load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(SCRIPTS, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


fb = load("flagged_blockers", "flagged-blockers.py")
aa = load("attention_ask", "attention-ask.py")

V = "v"


def task(title, status="in_progress", phase="execution", flag=False, blocked_by=(), session="", tid=None,
         goals=(), defer_date=None):
    page = {
        "id": tid or title,
        "title": title,
        "vault": V,
        "status": status,
        "phase": phase,
        "flag": flag,
        "blocked_by": [f"[[{b}]]" for b in blocked_by],
        "claude_session_id": session,
        "goals": [f"[[{g}]]" for g in goals],
    }
    if defer_date is not None:
        page["defer_date"] = defer_date
    return page


def goal(title):
    return {"id": title, "title": title, "vault": V, "status": "in_progress", "phase": "execution"}


class FakeAPI:
    """Serves vault-api's list and per-task endpoints from fixtures, and counts the calls."""

    def __init__(self, tasks, goals=(), frontmatter=None):
        self.tasks = list(tasks)
        self.goals = list(goals)
        self.frontmatter = frontmatter or {}
        self.calls = []

    def __call__(self, url):
        self.calls.append(url)
        path = url.split("9091", 1)[-1]
        if path.startswith("/api/v1/tasks?status="):
            status = path.split("=", 1)[1]
            return {"items": [t for t in self.tasks if t["status"] == status]}
        if path == "/api/v1/goals":
            return {"items": list(self.goals)}
        if path.startswith("/api/v1/tasks/"):
            tid = path.rsplit("/", 1)[1]
            return {"frontmatter": self.frontmatter.get(tid, {})}
        raise AssertionError(f"unexpected url {url}")


def census(*rows):
    return {"rows": list(rows)}


def blocked(name, *blockers):
    return {"vault": V, "kind": "task", "name": name, "reason": "blocked",
            "waiting_on": {"blockers": [f"[[{b}]]" for b in blockers]}}


def held(name, reason):
    return {"vault": V, "kind": "task", "name": name, "reason": reason}


def run(cen, tasks, goals=(), live=(), frontmatter=None, manager_of=None, now=None):
    """Classify one fixture. `manager_of` defaults to "every subject has a live manager", so a
    test that does not model the fleet keeps the pre-`needs manager` behaviour; pass a resolver
    returning None to exercise that split."""
    api = FakeAPI(tasks, goals, frontmatter)
    index = fb.Index(fetch=api, base="http://localhost:9091")
    if manager_of is None:
        manager_of = lambda vault, subject: "some-manager"
    return fb.classify(cen, index, set(live), manager_of=manager_of, now=now), api


def actions(plan):
    return {b["name"]: b["action"] for b in plan["blockers"]}


class ActionPerPageState(unittest.TestCase):
    def test_each_action_from_its_page_state(self):
        plan, _ = run(
            census(
                blocked("F", "Todo", "Approved", "FlaggedTodo", "Stalled", "Aborted", "Held", "Next", "G", "Ghost"),
                held("FlaggedTodo", "awaiting-approval"),
                held("Stalled", "progress-stalled"),
            ),
            [
                task("F", flag=True),
                task("Todo", phase="todo"),
                task("Approved", phase="planning"),
                task("FlaggedTodo", phase="todo", flag=True),
                task("Stalled", flag=True, session="s-stalled"),
                task("Aborted", status="aborted"),
                task("Held", status="hold"),
                task("Next", status="next", phase="todo"),
            ],
            goals=[goal("G")],
        )
        self.assertEqual(actions(plan), {
            "Todo": "approve",
            "Approved": "open",
            "FlaggedTodo": "approval card",
            "Stalled": "stalled",
            "Aborted": "drop blocker",
            "Held": "decide",
            "Next": "decide",
            "G": "goal",
            "Ghost": "check",
        })

    def test_stalled_needs_the_census_reason(self):
        # Unflagged rows have no census reason, so an unflagged execution row is `open`.
        plan, _ = run(census(blocked("F", "B")), [task("F", flag=True), task("B")])
        self.assertEqual(actions(plan), {"B": "open"})

    def test_live_session_is_claimed_not_carded(self):
        plan, _ = run(census(blocked("F", "B")), [task("F", flag=True), task("B", session="s1")], live={"s1"})
        self.assertEqual(plan["blockers"], [])
        self.assertEqual(plan["claimed"], 1)

    def test_census_not_absent_is_claimed(self):
        plan, _ = run(census(blocked("F", "B"), held("B", "not-absent")), [task("F", flag=True), task("B")])
        self.assertEqual(plan["blockers"], [])
        self.assertEqual(plan["raw_blockers"], 0)

    def test_approve_requires_no_approved_at(self):
        plan, _ = run(census(blocked("F", "B")), [task("F", flag=True), task("B", phase="todo", tid="b1")],
                      frontmatter={"b1": {"approved_at": "2026-12-01T00:00:00Z"}})
        self.assertEqual(actions(plan), {"B": "check"})

    def test_aborted_list_read_only_on_a_miss(self):
        _, api = run(census(blocked("F", "B")), [task("F", flag=True), task("B")])
        self.assertFalse(any("status=aborted" in c for c in api.calls))
        _, api = run(census(blocked("F", "X")), [task("F", flag=True), task("X", status="aborted")])
        self.assertTrue(any("status=aborted" in c for c in api.calls))

    def test_counts_and_frees(self):
        plan, _ = run(census(blocked("F1", "B"), blocked("F2", "B")),
                      [task("F1", flag=True), task("F2", flag=True), task("B")])
        self.assertEqual((plan["blocked_rows"], plan["raw_blockers"], plan["end_blockers"]), (2, 1, 1))
        self.assertEqual(plan["blockers"][0]["frees"], ["F1", "F2"])


class Chains(unittest.TestCase):
    def test_chain_lists_its_end(self):
        # A -> B -> C: the flagged row F is blocked by A; the card lists C, not A or B.
        plan, _ = run(census(blocked("F", "A")), [
            task("F", flag=True),
            task("A", blocked_by=["B"]),
            task("B", blocked_by=["C"]),
            task("C", phase="todo"),
        ])
        self.assertEqual(actions(plan), {"C": "approve"})
        self.assertEqual((plan["raw_blockers"], plan["end_blockers"]), (1, 1))
        self.assertEqual(plan["blockers"][0]["frees"], ["F"])

    def test_completed_link_ends_the_chain(self):
        # `completed` pages are never loaded, so a link to one is unresolved — and must read as
        # closed, or it would become the chain's end and hide the real blocker (review, 2026-12-02).
        plan, _ = run(census(blocked("F", "A")), [task("F", flag=True), task("A", phase="todo", blocked_by=["Done"])])
        self.assertEqual(actions(plan), {"A": "approve"})

    def test_unresolved_direct_blocker_is_check(self):
        plan, _ = run(census(blocked("F", "Gone")), [task("F", flag=True)])
        self.assertEqual(actions(plan), {"Gone": "check"})

    def test_review_phases_are_not_opened(self):
        plan, _ = run(census(blocked("F", "R", "H", "D")), [
            task("F", flag=True), task("R", phase="ai_review"), task("H", phase="human_review"), task("D", phase="done")])
        self.assertEqual(actions(plan), {"R": "decide", "H": "decide", "D": "check"})

    def test_aborted_link_ends_the_chain_as_drop_blocker(self):
        # The wrapper still reads an aborted link as open, so A is not free: the card names the
        # aborted link, never A as `open` (review round 2, 2026-12-02).
        plan, _ = run(census(blocked("F", "A")), [
            task("F", flag=True), task("A", blocked_by=["Gone"]), task("Gone", status="aborted")])
        self.assertEqual(actions(plan), {"Gone": "drop blocker"})

    def test_cycle_is_named_with_no_action(self):
        plan, _ = run(census(blocked("F", "A")), [
            task("F", flag=True), task("A", blocked_by=["B"]), task("B", blocked_by=["A"])])
        self.assertEqual(plan["blockers"], [])
        self.assertEqual(len(plan["cycles"]), 1)
        self.assertEqual(set(plan["cycles"][0]["loop"]), {"A", "B"})
        lines = [ln for ln in fb.render_lines(plan) if ln.startswith("  cycle, no action:")]
        self.assertEqual(len(lines), 1)
        self.assertIn("A", lines[0])
        self.assertIn("B", lines[0])
        self.assertEqual(fb.confirm(plan, "y"), [])


class NeedsManager(unittest.TestCase):
    """SC1/SC2 — an unapproved row the vault's gate would refuse is never offered for approval.

    `vault-cli task approve` refuses a row whose subjects all resolve no live manager
    (`require_manager_on_approve`), so an `approve and open` card for such a row spends the
    operator's answer on nothing. The row is `needs manager` instead — escalated, never carded.
    """

    def test_a_goal_that_resolves_no_manager_is_needs_manager(self):
        plan, _ = run(
            census(blocked("F", "Todo")),
            [task("F", flag=True), task("Todo", phase="todo", goals=["A Goal"])],
            manager_of=lambda vault, subject: None,
        )
        self.assertEqual(actions(plan), {"Todo": "needs manager"})
        self.assertIn("A Goal", plan["blockers"][0]["why"])
        self.assertEqual(fb.row_cards(plan), [])

    def test_a_goalless_row_probes_the_literal_no_goal(self):
        """The gate probes `(no goal)` for a row with neither `managed_by` nor `goals:`."""
        seen = []

        def manager_of(vault, subject):
            seen.append(subject)
            return None

        plan, _ = run(census(blocked("F", "Todo")), [task("F", flag=True), task("Todo", phase="todo")],
                      manager_of=manager_of)
        self.assertEqual(actions(plan), {"Todo": "needs manager"})
        self.assertEqual(seen, ["(no goal)"])
        self.assertEqual(fb.row_cards(plan), [])

    def test_a_needs_manager_row_is_escalated_never_carded(self):
        plan, _ = run(census(blocked("F", "Todo")),
                      [task("F", flag=True), task("Todo", phase="todo", goals=["A Goal"])],
                      manager_of=lambda vault, subject: None)
        r = fb.routing(plan)
        self.assertEqual([b["name"] for b in r["fallback"]], ["Todo"])
        self.assertEqual(r["open"], [])
        self.assertEqual(r["render_only"], [])
        self.assertIn("escalate to the Fleet Manager",
                      [ln for ln in fb.render_lines(plan) if ln.startswith("  no manager:")][0])

    def test_a_live_goal_manager_keeps_approve(self):
        plan, _ = run(census(blocked("F", "Todo")),
                      [task("F", flag=True), task("Todo", phase="todo", goals=["A Goal"])],
                      manager_of=lambda vault, subject: "m-1" if subject == "A Goal" else None)
        self.assertEqual(actions(plan), {"Todo": "approve"})

    def test_a_live_managed_by_keeps_approve_over_a_manageless_goal(self):
        """`managed_by` is read from the frontmatter and wins — the gate's own precedence."""
        plan, _ = run(census(blocked("F", "Todo")),
                      [task("F", flag=True), task("Todo", phase="todo", tid="t1", goals=["A Goal"])],
                      frontmatter={"t1": {"managed_by": "[[Some Manager]]"}},
                      manager_of=lambda vault, subject: "m-1" if subject == "Some Manager" else None)
        self.assertEqual(actions(plan), {"Todo": "approve"})

    def test_managed_by_wins_even_when_its_goal_is_managerless(self):
        """The gate returns the FIRST live subject; `managed_by` precedes `goals:`."""
        plan, _ = run(census(blocked("F", "Todo")),
                      [task("F", flag=True), task("Todo", phase="todo", tid="t1", goals=["A Goal"])],
                      frontmatter={"t1": {"managed_by": "[[Some Manager]]"}},
                      manager_of=lambda vault, subject: None if subject == "A Goal" else "m-1")
        self.assertEqual(actions(plan), {"Todo": "approve"})

    def test_the_first_live_subject_short_circuits_the_read(self):
        """A live `managed_by` means the goal is never resolved — the gate's own order."""
        seen = []

        def manager_of(vault, subject):
            seen.append(subject)
            return "m-1"

        plan, _ = run(census(blocked("F", "Todo")),
                      [task("F", flag=True), task("Todo", phase="todo", tid="t1", goals=["A Goal"])],
                      frontmatter={"t1": {"managed_by": "[[Some Manager]]"}},
                      manager_of=manager_of)
        self.assertEqual(actions(plan), {"Todo": "approve"})
        self.assertEqual(seen, ["Some Manager"])


class Parked(unittest.TestCase):
    """SC4 — a row whose `defer_date` is still in the future is never offered or opened."""

    NOW = "2026-12-04T12:00:00+00:00"

    def test_future_defer_parks_an_otherwise_open_row(self):
        plan, _ = run(census(blocked("F", "B")),
                      [task("F", flag=True), task("B", phase="planning", defer_date="2026-12-10")],
                      now=self.NOW)
        self.assertEqual(actions(plan), {"B": "parked"})
        self.assertIn("2026-12-10", plan["blockers"][0]["why"])
        self.assertEqual(fb.row_cards(plan), [])
        r = fb.routing(plan)
        self.assertEqual(r["open"], [])
        self.assertEqual(r["render_only"], [])
        self.assertEqual([b["name"] for b in r["silent"]], ["B"])

    def test_future_defer_parks_an_otherwise_approve_row(self):
        plan, _ = run(census(blocked("F", "Todo")),
                      [task("F", flag=True), task("Todo", phase="todo", defer_date="2026-12-10")],
                      now=self.NOW)
        self.assertEqual(actions(plan), {"Todo": "parked"})
        self.assertEqual(fb.row_cards(plan), [])

    def test_past_defer_keeps_the_row_open(self):
        plan, _ = run(census(blocked("F", "B")),
                      [task("F", flag=True), task("B", phase="planning", defer_date="2026-12-01")],
                      now=self.NOW)
        self.assertEqual(actions(plan), {"B": "open"})

    def test_absent_defer_keeps_the_row_approve(self):
        plan, _ = run(census(blocked("F", "Todo")), [task("F", flag=True), task("Todo", phase="todo")],
                      now=self.NOW)
        self.assertEqual(actions(plan), {"Todo": "approve"})

    def test_render_names_the_parked_row_and_its_recheck_time(self):
        plan, _ = run(census(blocked("F", "B")),
                      [task("F", flag=True), task("B", phase="planning", defer_date="2026-12-10")],
                      now=self.NOW)
        parked = [ln for ln in fb.render_lines(plan) if ln.startswith("  parked:")]
        self.assertEqual(len(parked), 1)
        self.assertIn("B", parked[0])
        self.assertIn("2026-12-10", parked[0])

    def test_a_deferred_decide_row_is_not_parked(self):
        """The defer read only changes a row that would otherwise be `open` or `approve`."""
        plan, _ = run(census(blocked("F", "H")),
                      [task("F", flag=True), task("H", status="hold", phase="todo",
                                                  defer_date="2026-12-10")],
                      now=self.NOW)
        self.assertEqual(actions(plan), {"H": "decide"})

    def test_an_unreadable_defer_date_withholds_the_row(self):
        """`defer-date.py` says an unparseable value is never "available now"."""
        plan, _ = run(census(blocked("F", "B")),
                      [task("F", flag=True), task("B", phase="planning", defer_date="someday")],
                      now=self.NOW)
        self.assertEqual(actions(plan), {"B": "parked"})
        self.assertIn("unreadable", plan["blockers"][0]["why"])
        self.assertEqual(fb.routing(plan)["open"], [])


class ApprovalSubjects(unittest.TestCase):
    """The subjects must be the gate's subjects — `normaliseGoalLink` ported, not re-derived."""

    def test_managed_by_comes_first_then_each_goal(self):
        page = {"goals": ["[[A Goal]]", "[[B Goal]]"]}
        self.assertEqual(fb.approval_subjects(page, {"managed_by": "[[M]]"}),
                         ["M", "A Goal", "B Goal"])

    def test_a_goalless_row_probes_no_goal(self):
        self.assertEqual(fb.approval_subjects({"goals": []}, {}), ["(no goal)"])
        self.assertEqual(fb.approval_subjects({}, {}), ["(no goal)"])

    def test_links_normalise_as_vault_cli_normalises_them(self):
        """`[[24 Goals/Foo#H|alias]]` is `Foo` — a raw link matches no goal and reads as
        `needs manager` while the gate would have found the manager."""
        page = {"goals": ["[[24 Goals/Foo#Section|shown]]", "[[23 Topics/Bar]]", "[[Baz]]"]}
        self.assertEqual(fb.approval_subjects(page, {}), ["Foo", "Bar", "Baz"])

    def test_an_empty_managed_by_does_not_become_a_subject(self):
        self.assertEqual(fb.approval_subjects({"goals": ["[[A Goal]]"]}, {"managed_by": "  "}),
                         ["A Goal"])

    def test_the_frontmatter_managed_by_wins_over_the_list_item(self):
        self.assertEqual(fb.approval_subjects({"goals": [], "managed_by": "[[Listed]]"},
                                              {"managed_by": "[[Frontmatter]]"}),
                         ["Frontmatter"])


class ManagerResolver(unittest.TestCase):
    """`manager-for.py`'s exit codes are a contract: only exit 0 with a name is a manager."""

    @staticmethod
    def result(rc=0, stdout='{"manager": "m-1"}', stderr=""):
        import types
        return types.SimpleNamespace(returncode=rc, stdout=stdout, stderr=stderr)

    def with_fake(self, results):
        import unittest.mock as mock
        calls = []
        queue = list(results)

        def fake(cmd, timeout=30):
            calls.append(cmd)
            return queue.pop(0)

        patcher = mock.patch.object(fb, "_run_bounded", side_effect=fake)
        patcher.start()
        self.addCleanup(patcher.stop)
        return calls

    def test_a_name_is_returned_and_cached(self):
        calls = self.with_fake([self.result()])
        resolve = fb.manager_resolver({"v": "/tmp/v"})
        self.assertEqual(resolve("v", "A Goal"), "m-1")
        self.assertEqual(resolve("v", "A Goal"), "m-1")
        self.assertEqual(len(calls), 1)

    def test_exit_2_raises_rather_than_reading_as_no_manager(self):
        self.with_fake([self.result(rc=2, stdout="", stderr="live session read failed")])
        resolve = fb.manager_resolver({"v": "/tmp/v"})
        with self.assertRaises(RuntimeError):
            resolve("v", "A Goal")

    def test_a_null_manager_is_no_manager(self):
        self.with_fake([self.result(stdout='{"manager": null}')])
        self.assertIsNone(fb.manager_resolver({"v": "/tmp/v"})("v", "A Goal"))

    def test_unparseable_output_raises(self):
        self.with_fake([self.result(stdout="not json")])
        with self.assertRaises(RuntimeError):
            fb.manager_resolver({"v": "/tmp/v"})("v", "A Goal")

    def test_an_unknown_vault_raises(self):
        calls = self.with_fake([])
        with self.assertRaises(RuntimeError):
            fb.manager_resolver({"other": "/tmp/o"})("v", "A Goal")
        self.assertEqual(calls, [])

    def test_vault_paths_are_read_lazily(self):
        """No manager read is needed for an `open` / `decide` row, so no config read either."""
        calls = self.with_fake([self.result(stdout='[{"name": "v", "path": "/tmp/v"}]'),
                                self.result()])
        resolve = fb.manager_resolver()
        self.assertEqual(calls, [])
        self.assertEqual(resolve("v", "A Goal"), "m-1")
        self.assertEqual(calls[0], ["vault-cli", "--output", "json", "config", "list"])

    def test_vault_paths_parses_the_config(self):
        self.with_fake([self.result(stdout='[{"name": "v", "path": "/tmp/v"}, {"name": "x"}]')])
        self.assertEqual(fb.vault_paths(), {"v": "/tmp/v"})

    def test_vault_paths_refuses_an_unreadable_config(self):
        self.with_fake([self.result(rc=1, stdout="")])
        with self.assertRaises(RuntimeError):
            fb.vault_paths()
        self.with_fake([self.result(stdout="{}")])
        with self.assertRaises(RuntimeError):
            fb.vault_paths()


class ClassifyRefusal(unittest.TestCase):
    def test_an_unreadable_fleet_refuses_the_whole_plan(self):
        """Never `needs manager`, never `approve` — `main`'s unreadable-source branch."""
        def boom(vault, subject):
            raise RuntimeError("fleet unreadable")

        with self.assertRaises(RuntimeError):
            run(census(blocked("F", "Todo")), [task("F", flag=True), task("Todo", phase="todo")],
                manager_of=boom)


def plan_of(*pairs):
    return {"blocked_rows": 3, "raw_blockers": len(pairs), "end_blockers": len(pairs), "claimed": 0,
            "cycles": [],
            "blockers": [{"vault": V, "name": n, "action": a, "why": "", "frees": ["F"],
                          "status": "hold", "phase": "todo" if a == "approve" else "",
                          "assignee": "", "own_manager": "",
                          "freed_managers": []} for n, a in pairs]}


def row_plan(name, action, status="hold", phase="", frees=("F",), freed_managers=()):
    """One row card's stored plan — the shape `act` reads back."""
    return {"row_card": True, "blockers": [{
        "vault": V, "name": name, "action": action, "why": "", "status": status,
        "phase": phase, "assignee": "", "own_manager": "",
        "freed_managers": list(freed_managers), "frees": list(frees)}]}


class Answers(unittest.TestCase):
    PLAN = plan_of(("Alpha", "approve"), ("Beta", "open"), ("Gamma", "approval card"),
                   ("Delta", "decide"), ("Eps", "drop blocker"))

    def names(self, answer):
        return [r["name"] for r in fb.confirm(self.PLAN, answer)]

    def test_yes_confirms_every_acted_row_and_nothing_else(self):
        for answer in ("y", "Y", "yes", "ok", "all", "approve all", "y."):
            self.assertEqual(self.names(answer), ["Alpha", "Beta"], answer)

    def test_numbers_and_names_confirm_only_those(self):
        self.assertEqual(self.names("2"), ["Beta"])
        self.assertEqual(self.names("approve alpha please"), ["Alpha"])

    def test_non_acted_rows_never_confirmed(self):
        self.assertEqual(self.names("3, 4 and 5"), [])
        self.assertEqual(self.names("Gamma Delta Eps"), [])

    def test_negative_half_confirms_nothing(self):
        for answer in ("", "   ", "no", "skip", "not now"):
            self.assertEqual(self.names(answer), [], answer)

    def test_poll_shaped_answers(self):
        # `poll` prints `ANSWERED: <kind>: <value>`; the step passes `<kind>: <value>` on.
        self.assertEqual(self.names("text: y"), ["Alpha", "Beta"])
        self.assertEqual(self.names("text: 2"), ["Beta"])
        self.assertEqual(self.names("skip"), [])
        self.assertEqual(self.names("skip: later"), [])

    def test_negation_confirms_nothing(self):
        self.assertEqual(self.names("text: no, not Alpha"), [])
        self.assertEqual(self.names("text: don't open Beta"), [])

    def test_digits_inside_words_and_dates_are_not_numbers(self):
        self.assertEqual(self.names("text: as of 2026-12-02 approve Alpha"), ["Alpha"])
        plan = plan_of(("Fix 2 Things", "approve"), ("Other", "open"))
        self.assertEqual([r["name"] for r in fb.confirm(plan, "text: Fix 2 Things")], ["Fix 2 Things"])

    def test_longer_name_does_not_confirm_its_prefix(self):
        plan = plan_of(("Fix Foo", "approve"), ("Fix Foo Bar", "open"))
        self.assertEqual([r["name"] for r in fb.confirm(plan, "text: Fix Foo Bar")], ["Fix Foo Bar"])

    def test_confirm_keeps_action(self):
        self.assertEqual([(r["name"], r["action"]) for r in fb.confirm(self.PLAN, "y")],
                         [("Alpha", "approve"), ("Beta", "open")])

    def test_name_matches_whole_words_only(self):
        plan = plan_of(("API", "approve"), ("Other", "open"))
        self.assertEqual(fb.confirm(plan, "text: rapid please"), [])
        self.assertEqual([r["name"] for r in fb.confirm(plan, "text: API")], ["API"])

    def test_negation_inside_a_name_is_not_a_negation(self):
        plan = plan_of(("Do not merge drafts", "approve"), ("No-op cleanup", "open"), ("Notify X", "open"))
        self.assertEqual([r["name"] for r in fb.confirm(plan, "text: Do not merge drafts")], ["Do not merge drafts"])
        self.assertEqual([r["name"] for r in fb.confirm(plan, "text: No-op cleanup")], ["No-op cleanup"])
        self.assertEqual([r["name"] for r in fb.confirm(plan, "text: Notify X")], ["Notify X"])

    def test_verdicts(self):
        self.assertEqual(fb.interpret(self.PLAN, "text: y")[0], "confirmed")
        self.assertEqual(fb.interpret(self.PLAN, "skip")[0], "declined")
        self.assertEqual(fb.interpret(self.PLAN, "text: no")[0], "declined")
        self.assertEqual(fb.interpret(self.PLAN, "text: yes please")[0], "unmatched")
        self.assertEqual(fb.interpret(self.PLAN, "text: 3")[0], "unmatched")

    def test_card_with_nothing_to_act_on_is_acknowledged(self):
        plan = plan_of(("Gam", "decide"), ("Eps", "drop blocker"))
        for answer in ("text: y", "text: ok, noted"):
            self.assertEqual(fb.interpret(plan, answer), ("declined", []), answer)

    def test_multi_line_answer(self):
        self.assertEqual(self.names("text: 1\n2"), ["Alpha", "Beta"])


class CardBodies(unittest.TestCase):
    def test_default_body_is_unchanged(self):
        body = aa.build_batch_payload(["One", "Two"])
        self.assertEqual(body, (
            "2 task(s) are ready but unapproved — each sits at `phase: todo`, so "
            "nothing has been opened and no worker is on them. Reply naming the ones to "
            "approve; each is approved, then verified and planned, before any session opens."
            "\n\n1. One\n2. Two"
        ))

    def test_empty_intro_refused(self):
        with self.assertRaises(ValueError):
            aa.build_batch_payload(["One"], "  ")


class RowCards(unittest.TestCase):
    """SC1 — one card per operator row, ranked, with its own key and options."""

    PLAN = plan_of(("Alpha", "approve"), ("Beta", "open"), ("Gamma", "approval card"),
                   ("Delta", "decide"), ("Eps", "drop blocker"), ("Zeta", "stalled"))

    def test_one_card_per_operator_row_only(self):
        cards = fb.row_cards(self.PLAN)
        self.assertEqual([c["name"] for c in cards], ["Alpha", "Delta"])
        self.assertFalse(any(c["name"] in ("Beta", "Gamma", "Eps", "Zeta") for c in cards))

    def test_each_card_names_exactly_one_row(self):
        for card in fb.row_cards(self.PLAN):
            # The headline names this card's own row and nothing else; the per-row split is what
            # keeps one row's title from labelling another's card.
            self.assertIn(card["name"], card["payload"].split("\n")[0])
            self.assertNotIn("Beta", card["payload"])
            self.assertNotIn("Delta" if card["name"] == "Alpha" else "Alpha", card["payload"])

    def test_options_are_the_design_pair_per_kind(self):
        plan = dict(self.PLAN, slot={"count": 1, "target": 10})
        by = {c["name"]: c for c in fb.row_cards(plan)}
        self.assertEqual(by["Alpha"]["options"], ["approve and open", "not now"])
        self.assertEqual(by["Alpha"]["recommend"], "approve and open")
        self.assertEqual(by["Delta"]["options"], ["start now", "leave as hold"])
        self.assertEqual(by["Delta"]["recommend"], "start now")

    def test_decide_option_names_the_rows_own_status(self):
        plan = plan_of(("Back", "decide"), ("Nxt", "decide"))
        plan["blockers"][0]["status"] = "backlog"
        plan["blockers"][1]["status"] = "next"
        by = {c["name"]: c for c in fb.row_cards(plan)}
        self.assertEqual(by["Back"]["options"][1], "leave as backlog")
        self.assertEqual(by["Nxt"]["options"][1], "leave as next")

    def test_key_is_per_row_and_stable(self):
        a = fb.row_cards(plan_of(("Alpha", "approve")))[0]["dedup_key"]
        b = fb.row_cards(plan_of(("Alpha", "approve")))[0]["dedup_key"]
        c = fb.row_cards(plan_of(("Alpha", "decide")))[0]["dedup_key"]
        d = fb.row_cards(plan_of(("Other", "approve")))[0]["dedup_key"]
        self.assertEqual(a, b)
        self.assertNotEqual(a, c)
        self.assertNotEqual(a, d)
        self.assertTrue(a.startswith("flagged-row-card:"))

    def test_ranked_rows_freed_first(self):
        plan = plan_of(("Small", "approve"), ("Big", "approve"))
        plan["blockers"][0]["frees"] = ["A"]
        plan["blockers"][1]["frees"] = ["A", "B", "C"]
        self.assertEqual([c["name"] for c in fb.row_cards(plan)], ["Big", "Small"])

    def test_liveness_ref_names_the_blocked_rows_session(self):
        plan = plan_of(("Alpha", "approve"))
        plan["blockers"][0]["freed_managers"] = ["s-owner"]
        self.assertEqual(fb.row_cards(plan)[0]["liveness_ref"], "owner:s-owner")
        plan["blockers"][0]["freed_managers"] = []
        self.assertEqual(fb.row_cards(plan)[0]["liveness_ref"], "")


class Recommendation(unittest.TestCase):
    """A card recommends opening a session only when a slot is free, and says why to start.

    Every case goes through `row_cards(plan)` — the function whose output the round posts — so a
    predicate tested on its own cannot pass while the card still recommends unconditionally.
    """

    def plan(self, slot, frees=("Run", "Wait"), frees_live=("Run",), action="decide"):
        p = plan_of(("Blocker", action))
        p["blockers"][0]["frees"] = list(frees)
        p["blockers"][0]["frees_live"] = list(frees_live)
        if slot is not None:
            p["slot"] = slot
        return p

    def card(self, slot, **kw):
        return fb.row_cards(self.plan(slot, **kw))[0]

    def test_a_free_slot_recommends_start_now(self):
        c = self.card({"count": 18, "target": 90})
        self.assertEqual(c["recommend"], "start now")
        self.assertIn("A session slot is free (18 of 90 workers)", c["payload"])

    def test_a_full_fleet_recommends_nothing(self):
        for count in (90, 95):
            c = self.card({"count": count, "target": 90})
            self.assertEqual(c["recommend"], "", count)
            self.assertIn(f"No session slot is free ({count} of 90 workers)", c["payload"])

    def test_an_unknown_read_recommends_nothing(self):
        for slot in (None, {"count": None, "target": 90}, {"count": 3, "target": None}, {}):
            c = self.card(slot)
            self.assertEqual(c["recommend"], "", slot)
            self.assertIn("could not be read", c["payload"])

    def test_an_unlimited_target_has_room(self):
        self.assertEqual(self.card({"count": 500, "target": "unlimited"})["recommend"], "start now")

    def test_the_approve_option_follows_the_same_gate(self):
        self.assertEqual(self.card({"count": 1, "target": 2}, action="approve")["recommend"],
                         "approve and open")
        self.assertEqual(self.card({"count": 2, "target": 2}, action="approve")["recommend"], "")

    def test_the_options_never_change_with_the_slot(self):
        full = self.card({"count": 9, "target": 9})
        free = self.card({"count": 1, "target": 9})
        self.assertEqual(full["options"], free["options"])

    def test_payload_names_each_freed_rows_state_running_first(self):
        payload = self.card({"count": 1, "target": 9}, frees=("Alpha", "Zulu"),
                            frees_live=("Zulu",))["payload"]
        self.assertIn(
            "Start Blocker to unblock 2 rows: Zulu (running, cannot continue without it), "
            "Alpha (flagged, waiting).", payload)

    def test_the_first_line_states_the_unblock_not_the_status(self):
        """SC1/SC2 — the headline is the consequence; the scheduling clause is gone."""
        p = self.plan({"count": 1, "target": 9}, frees=("Run", "Wait"), frees_live=("Run",))
        p["blockers"][0]["why"] = "status next; nothing is running it"
        payload = fb.row_cards(p)[0]["payload"]
        self.assertEqual(
            payload.split("\n")[0],
            "Start Blocker to unblock 2 rows: Run (running, cannot continue without it), "
            "Wait (flagged, waiting).")
        self.assertNotIn("scheduling it is yours", payload)
        self.assertIn("`start now` sets it in_progress and opens it — "
                      "status next; nothing is running it.", payload)

    def test_an_approve_card_leads_with_the_unblock_too(self):
        p = self.plan({"count": 1, "target": 9}, frees=("Run",), frees_live=(), action="approve")
        p["blockers"][0]["why"] = "unapproved at phase todo"
        payload = fb.row_cards(p)[0]["payload"]
        self.assertEqual(payload.split("\n")[0], "Start Blocker to unblock 1 row: Run (flagged, waiting).")
        self.assertIn("`approve and open` approves it and opens it — unapproved at phase todo.", payload)

    def test_the_decide_reason_no_longer_offers_scheduling(self):
        action, why = fb.action_for({"status": "next", "phase": ""}, None, set(), lambda p: {})
        self.assertEqual(action, "decide")
        self.assertNotIn("scheduling it is yours", why)

    def test_classify_marks_a_freed_row_live_from_its_own_session(self):
        api = FakeAPI([
            task("Blocker", status="next", phase="todo"),
            task("Run", flag=True, blocked_by=["Blocker"], session="s-run"),
            task("Wait", flag=True, blocked_by=["Blocker"]),
        ])
        index = fb.Index(fetch=api, base="http://localhost:9091")
        plan = fb.classify(census(blocked("Run", "Blocker"), blocked("Wait", "Blocker")), index,
                           {"s-run"}, manager_of=lambda vault, subject: "m",
                           slot={"count": 1, "target": 5})
        b = plan["blockers"][0]
        self.assertEqual(b["frees_live"], ["Run"])
        self.assertEqual(plan["slot"], {"count": 1, "target": 5})
        self.assertEqual(fb.row_cards(plan)[0]["recommend"], "start now")


class ReadSlot(unittest.TestCase):
    """The slot read reports what the two owning scripts print, and `None` on any failure."""

    class R:
        def __init__(self, out, rc=0):
            self.stdout, self.returncode = out, rc

    def runner(self, count, target):
        def run(cmd):
            return count if "worker-sessions" in cmd[1] else target
        return run

    def test_both_reads_parse(self):
        self.assertEqual(fb.read_slot(self.runner(self.R("18\n"), self.R("90\n"))),
                         {"count": 18, "target": 90})

    def test_unlimited_target_is_kept(self):
        self.assertEqual(fb.read_slot(self.runner(self.R("3"), self.R("unlimited")))["target"],
                         "unlimited")

    def test_a_failed_or_garbled_read_is_none(self):
        slot = fb.read_slot(self.runner(self.R("", 2), self.R("UNKNOWN: config unreadable", 0)))
        self.assertEqual(slot, {"count": None, "target": None})
        self.assertFalse(fb.slot_free(slot))

    def test_a_raising_runner_is_none(self):
        def boom(cmd):
            raise OSError("timeout")
        self.assertEqual(fb.read_slot(boom), {"count": None, "target": None})


class BlastRadius(unittest.TestCase):
    """SC4 — one title can only label its own card.

    The board derives "irreversible infrastructure change" by matching the card's TEXT
    (`attention-controller` `pkg/consequence.go` § `irreversibleInfraPatterns`), not a stored
    field. So the probe runs that pattern over each card's stored payload — the exact text the
    board receives — and separately asserts neither payload names the other row. A test that
    only read a stored field would pass with the classifier untouched and the packing back.
    """

    INFRA = re.compile(
        r"(?i)\b(?:migrat|mov|relocat|transfer)\w*\b[^.\n]{0,100}"
        r"\b(?:vm|vms|virtual machine|virtual machines|cluster|clusters|host|hosts"
        r"|node|nodes|k3s|kubernetes|k8s|workload|workloads)\b")

    A = "Migrate Kafka to Per-Env Clusters"
    B = "Seven Approvals Bypassed the Manager Gate in Its First Week"

    def payloads(self):
        plan = plan_of((self.A, "approve"), (self.B, "approve"))
        return {c["name"]: c["payload"] for c in fb.row_cards(plan)}

    def test_the_infra_title_matches_and_the_other_does_not(self):
        p = self.payloads()
        self.assertTrue(self.INFRA.search(p[self.A]), "the Kafka title must trip the classifier")
        self.assertFalse(self.INFRA.search(p[self.B]), "the approvals title must not")

    def test_neither_payload_names_the_other_row(self):
        p = self.payloads()
        self.assertNotIn(self.B, p[self.A])
        self.assertNotIn(self.A, p[self.B])

    def test_the_split_is_what_removes_the_shared_label(self):
        """The pre-split card named both rows in one body, so the infra title labelled both."""
        p = self.payloads()
        combined = "\n".join(p.values())
        self.assertTrue(self.INFRA.search(combined))
        self.assertEqual(sum(1 for t in p.values() if self.INFRA.search(t)), 1)


class Routing(unittest.TestCase):
    """SC2 — non-operator rows are routed, never carded."""

    def test_open_rows_go_to_the_tail_with_no_card(self):
        r = fb.routing(plan_of(("Beta", "open")))
        self.assertEqual(r["open"], [{"vault": V, "name": "Beta"}])
        self.assertEqual(fb.row_cards(plan_of(("Beta", "open"))), [])

    def test_stalled_and_approval_card_are_silent(self):
        r = fb.routing(plan_of(("Gamma", "approval card"), ("Zeta", "stalled")))
        self.assertEqual([b["name"] for b in r["silent"]], ["Gamma", "Zeta"])
        self.assertEqual(r["fallback"], [])

    def test_goal_goes_to_its_own_manager(self):
        plan = plan_of(("G", "goal"))
        plan["blockers"][0]["own_manager"] = "s-goal"
        r = fb.routing(plan)
        self.assertEqual(r["message"][0]["to"], ["s-goal"])
        self.assertEqual(r["fallback"], [])

    def test_drop_blocker_goes_to_the_blocked_rows_managers(self):
        plan = plan_of(("Eps", "drop blocker"))
        plan["blockers"][0]["freed_managers"] = ["s-b", "s-a"]
        r = fb.routing(plan)
        self.assertEqual(r["message"][0]["to"], ["s-a", "s-b"])

    def test_no_manager_falls_back_to_one_operator_card(self):
        r = fb.routing(plan_of(("G", "goal"), ("Eps", "drop blocker")))
        self.assertEqual(r["message"], [])
        self.assertEqual([b["name"] for b in r["fallback"]], ["G", "Eps"])

    def test_check_rows_are_render_only(self):
        r = fb.routing(plan_of(("Ghost", "check")))
        self.assertEqual([b["name"] for b in r["render_only"]], ["Ghost"])
        self.assertEqual(r["fallback"], [])

    def test_operator_rows_are_never_routed(self):
        """An `approve` / `decide` row is carded, not routed — it must not leak into `check`."""
        r = fb.routing(plan_of(("Alpha", "approve"), ("Delta", "decide"), ("Ghost", "check")))
        routed = {b["name"] for kind in r.values() for b in kind}
        self.assertEqual(routed, {"Ghost"})
        self.assertEqual([b["name"] for b in r["render_only"]], ["Ghost"])

    def test_render_is_one_line_plus_its_notes(self):
        plan = plan_of(("Alpha", "approve"), ("Beta", "open"), ("Ghost", "check"))
        lines = fb.render_lines(plan)
        self.assertTrue(lines[0].startswith("flagged drive: 1 operator card(s), 1 open request(s)"))
        self.assertTrue(any("check: Ghost" in ln for ln in lines[1:]))

    def test_render_names_cycles(self):
        plan = plan_of(("Alpha", "approve"))
        plan["cycles"] = [{"vault": V, "loop": ["A", "B", "A"]}]
        self.assertTrue(any("cycle, no action: A -> B -> A" in ln for ln in fb.render_lines(plan)))

    def test_render_fallback_line_escalates_rather_than_cards(self):
        """A manager-less goal row is escalated; the render must never say it needs an operator."""
        lines = fb.render_lines(plan_of(("G", "goal")))
        fallback = [ln for ln in lines if ln.startswith("  no manager:")]
        self.assertEqual(len(fallback), 1)
        self.assertIn("escalate to the Fleet Manager", fallback[0])
        self.assertNotIn("operator card", fallback[0])

    def test_check_lines_are_pipe_separated_and_survive_spaces(self):
        """The step reads these with IFS='|'; a space-separated form would tear a name apart."""
        name = "A Task With Spaces In Its Name"
        lines = fb.check_lines(plan_of((name, "check")))
        self.assertEqual(lines, [f"{V}|{name}|"])

    def test_check_lines_are_empty_when_nothing_is_a_check_row(self):
        self.assertEqual(fb.check_lines(plan_of(("Alpha", "approve"))), [])

    def test_check_lines_carry_no_pipe_inside_a_field(self):
        plan = plan_of(("Ghost", "check"))
        plan["blockers"][0]["why"] = "no page"
        vault, name, why = fb.check_lines(plan)[0].split("|")
        self.assertEqual((vault, name, why), (V, "Ghost", "no page"))


class RowCardAnswers(unittest.TestCase):
    """SC1/SC3 — a per-row card is read by its own option pair."""

    def test_yes_option_confirms(self):
        verdict, rows = fb.interpret(row_plan("Alpha", "approve"), "option: approve and open")
        self.assertEqual(verdict, "confirmed")
        self.assertEqual([(r["vault"], r["name"], r["action"]) for r in rows],
                         [(V, "Alpha", "approve")])
        # The snapshot fields survive, so `stale_reason` can compare them after the answer.
        self.assertEqual(rows[0]["phase"], "")

    def test_no_option_declines(self):
        self.assertEqual(fb.interpret(row_plan("Alpha", "approve"), "option: not now"), ("declined", []))

    def test_decide_options_read_the_same_way(self):
        plan = row_plan("Delta", "decide")
        self.assertEqual(fb.interpret(plan, "option: start now")[0], "confirmed")
        self.assertEqual(fb.interpret(plan, "option: leave as hold"), ("declined", []))

    def test_free_text_still_answers(self):
        plan = row_plan("Alpha", "approve")
        self.assertEqual(fb.interpret(plan, "text: y")[0], "confirmed")
        self.assertEqual(fb.interpret(plan, "text: Alpha")[0], "confirmed")
        self.assertEqual(fb.interpret(plan, "text: no")[0], "declined")
        self.assertEqual(fb.interpret(plan, "text: maybe later")[0], "unmatched")

    def test_a_row_card_never_confirms_another_row(self):
        plan = row_plan("Alpha", "approve")
        self.assertEqual(fb.interpret(plan, "text: Beta"), ("unmatched", []))

    def test_the_stored_plan_round_trips_through_act(self):
        """The one-row plan `act` reads back is the rowcards JSON itself, so it must carry
        everything `interpret` re-derives — `status` included, or a `decide` card raises."""
        emitted = fb.row_cards(plan_of(("Held", "decide")))
        stored = {"row_card": True, "blockers": emitted}
        self.assertEqual(fb.interpret(stored, "option: start now")[0], "confirmed")
        self.assertEqual(fb.interpret(stored, "option: leave as hold"), ("declined", []))
        self.assertEqual(emitted[0]["status"], "hold")


class Poll(unittest.TestCase):
    def test_shapes(self):
        self.assertEqual(fb.parse_poll("ANSWERED: text: 1\n2\nANSWERED_BY: operator\nANSWERED_AT: x"),
                         ("answered", "text: 1\n2"))
        self.assertEqual(fb.parse_poll("HIDDEN"), ("declined", ""))
        self.assertEqual(fb.parse_poll("DECLINED: by operator"), ("declined", ""))
        self.assertEqual(fb.parse_poll("FAILED: no such item abc"), ("gone", ""))
        self.assertEqual(fb.parse_poll("OPEN"), ("open", ""))
        self.assertEqual(fb.parse_poll("NOT_OPERATOR_ANSWERED: x"), ("open", ""))
        self.assertEqual(fb.parse_poll(""), ("unreadable", ""))


class Act(unittest.TestCase):
    def setUp(self):
        import json, tempfile
        self.dir = tempfile.mkdtemp()
        self.json = json
        self.calls = []
        self.rows = {}

    def card(self, stem, item_id, name="Alpha", action="approve", status="hold", phase=None):
        if phase is None:
            phase = "todo" if action == "approve" else ""
        self.rows[name] = {"status": status, "phase": phase}
        with open(os.path.join(self.dir, stem + ".item"), "w") as fh:
            fh.write(item_id + "\n")
        with open(os.path.join(self.dir, stem + ".plan.json"), "w") as fh:
            self.json.dump(row_plan(name, action, status=status, phase=phase), fh)

    def run_act(self, polls, pages=None, live=()):
        import io, types

        def run(cmd):
            self.calls.append(cmd)
            if "poll" in cmd:
                return types.SimpleNamespace(stdout=polls.get(cmd[-1], "OPEN"), returncode=0)
            return types.SimpleNamespace(stdout="", returncode=1 if "Bad" in cmd else 0)

        # The row as it stands when the answer is read. Defaults to exactly the state the card was
        # posted from, so the stale check passes; a test overrides `pages` to prove SC3 drops it.
        pages = pages or {}

        def read_row(vault, name):
            if name in pages:
                return pages[name]
            return dict(self.rows.get(name, {}), flag=False, claude_session_id="")

        out = io.StringIO()
        fb.act(self.dir, "aa.py", run=run, out=out, read_row=read_row, live_of=lambda: set(live))
        return out.getvalue()

    def exists(self, name):
        return os.path.exists(os.path.join(self.dir, name))

    def to_open(self):
        p = os.path.join(self.dir, "to-open.txt")
        if not os.path.exists(p):
            return []
        with open(p, encoding="utf-8") as fh:
            return fh.read().splitlines()

    def test_yes_option_approves_and_hands_back_once(self):
        self.card("s1", "a" * 32)
        polls = {"a" * 32: "ANSWERED: option: approve and open\nANSWERED_BY: operator"}
        out = self.run_act(polls)
        self.assertIn("approved 1, started 0, handed 1", out)
        self.assertEqual(self.to_open(), ["v|Alpha"])
        approves = [c for c in self.calls if "approve" in c]
        self.assertIn(["vault-cli", "--vault", V, "task", "approve", "Alpha", "--by", "operator"], approves)
        self.assertFalse(any("--assignee" in c for c in approves))
        self.assertTrue(self.exists("s1.acted"))
        self.calls.clear()
        self.run_act(polls)
        self.assertEqual(self.calls, [])
        self.assertEqual(self.to_open(), ["v|Alpha"])

    def test_start_now_promotes_the_decide_row_and_hands_it_back(self):
        self.card("s1", "a" * 32, name="Held", action="decide", status="hold")
        out = self.run_act({"a" * 32: "ANSWERED: option: start now"})
        self.assertIn("approved 0, started 1, handed 1", out)
        self.assertIn(["vault-cli", "--vault", V, "task", "set", "Held", "status", "in_progress"],
                      self.calls)
        self.assertEqual(self.to_open(), ["v|Held"])

    def test_leave_as_status_writes_nothing(self):
        self.card("s1", "a" * 32, name="Held", action="decide", status="hold")
        self.run_act({"a" * 32: "ANSWERED: option: leave as hold"})
        self.assertTrue(self.exists("s1.acted"))
        self.assertEqual(self.to_open(), [])
        self.assertFalse(any("set" in c for c in self.calls))

    def test_failed_approval_is_never_handed_to_the_tail(self):
        self.card("s1", "a" * 32, name="Bad", action="approve")
        out = self.run_act({"a" * 32: "ANSWERED: option: approve and open"})
        self.assertIn("approve failed: Bad", out)
        self.assertEqual(self.to_open(), [])

    def test_open_and_not_operator_write_nothing(self):
        self.card("s1", "b" * 32)
        self.card("s2", "c" * 32)
        self.run_act({"b" * 32: "OPEN", "c" * 32: "NOT_OPERATOR_ANSWERED: x"})
        self.assertEqual(self.to_open(), [])
        self.assertFalse(self.exists("s1.acted") or self.exists("s2.acted"))
        self.assertFalse(any("approve" in c for c in self.calls))

    def test_hidden_and_declined_are_recorded_not_acted(self):
        self.card("s1", "d" * 32)
        self.card("s2", "e" * 32)
        self.run_act({"d" * 32: "HIDDEN", "e" * 32: "DECLINED: x"})
        self.assertTrue(self.exists("s1.acted") and self.exists("s2.acted"))
        self.assertEqual(self.to_open(), [])

    def test_unmatched_answer_re_asks(self):
        self.card("s1", "f" * 32)
        out = self.run_act({"f" * 32: "ANSWERED: text: yes please"})
        self.assertIn("will be asked again", out)
        self.assertFalse(self.exists("s1.item") or self.exists("s1.acted"))
        self.assertEqual(self.to_open(), [])

    def test_negated_answer_is_declined(self):
        self.card("s1", "g" * 32)
        self.run_act({"g" * 32: "ANSWERED: text: no"})
        self.assertTrue(self.exists("s1.acted"))
        self.assertEqual(self.to_open(), [])

    # --- SC3: an answer to a row that moved is dropped, not applied -------------------------

    def test_answer_to_an_already_approved_row_writes_nothing(self):
        self.card("s1", "a" * 32, name="Alpha", action="approve")
        out = self.run_act({"a" * 32: "ANSWERED: option: approve and open"},
                           pages={"Alpha": {"phase": "execution", "status": "in_progress",
                                            "flag": False, "claude_session_id": ""}})
        self.assertIn("changed since it was posted", out)
        self.assertIn("phase is now execution", out)
        self.assertEqual(self.to_open(), [])
        self.assertFalse(any("approve" in c for c in self.calls))
        self.assertTrue(self.exists("s1.acted"))

    def test_answer_to_a_row_that_went_live_writes_nothing(self):
        self.card("s1", "a" * 32, name="Alpha", action="approve")
        self.run_act({"a" * 32: "ANSWERED: option: approve and open"},
                     pages={"Alpha": {"phase": "todo", "status": "in_progress",
                                      "flag": False, "claude_session_id": "s-live"}},
                     live=("s-live",))
        self.assertEqual(self.to_open(), [])
        self.assertFalse(any("approve" in c for c in self.calls))

    def test_a_dead_session_id_does_not_block_the_answer(self):
        """A recorded session that is NOT live is still an answerable row — the repo measures
        ~23% of rows carrying a dead id, and treating presence as liveness would strand them."""
        self.card("s1", "a" * 32, name="Alpha", action="approve")
        self.run_act({"a" * 32: "ANSWERED: option: approve and open"},
                     pages={"Alpha": {"phase": "todo", "status": "in_progress",
                                      "flag": False, "claude_session_id": "s-dead"}},
                     live=())
        self.assertEqual(self.to_open(), ["v|Alpha"])

    def test_a_decide_row_at_review_phase_can_be_started(self):
        """`action_for` gives `decide` to an `ai_review` / `human_review` row; the stale check
        must not reject it for not being hold/backlog/next."""
        self.card("s1", "a" * 32, name="Reviewing", action="decide",
                  status="in_progress", phase="ai_review")
        out = self.run_act({"a" * 32: "ANSWERED: option: start now"})
        self.assertIn("started 1", out)
        self.assertEqual(self.to_open(), ["v|Reviewing"])

    def test_the_review_phase_decide_option_names_the_phase(self):
        plan = plan_of(("Reviewing", "decide"))
        plan["blockers"][0].update(status="in_progress", phase="ai_review")
        self.assertEqual(fb.row_cards(plan)[0]["options"], ["start now", "leave as ai_review"])

    def test_an_approval_since_the_card_is_stale(self):
        """`task approve` moves the row `todo → planning` in the same write, so the phase is the
        signal. The list projection carries no `approved_at`, which is why the guard reads phase."""
        self.card("s1", "a" * 32, name="Alpha", action="approve")
        out = self.run_act({"a" * 32: "ANSWERED: option: approve and open"},
                           pages={"Alpha": {"phase": "planning", "status": "in_progress",
                                            "flag": False, "claude_session_id": ""}})
        self.assertIn("phase is now planning", out)
        self.assertEqual(self.to_open(), [])
        self.assertFalse(any("approve" in c for c in self.calls))

    def test_answer_to_a_row_that_became_flagged_writes_nothing(self):
        self.card("s1", "a" * 32, name="Alpha", action="approve")
        self.run_act({"a" * 32: "ANSWERED: option: approve and open"},
                     pages={"Alpha": {"phase": "todo", "status": "in_progress",
                                      "flag": True, "claude_session_id": ""}})
        self.assertEqual(self.to_open(), [])
        self.assertFalse(any("approve" in c for c in self.calls))

    def test_answer_to_a_started_decide_row_writes_nothing(self):
        self.card("s1", "a" * 32, name="Held", action="decide", status="hold")
        self.run_act({"a" * 32: "ANSWERED: option: start now"},
                     pages={"Held": {"phase": "execution", "status": "in_progress",
                                     "flag": False, "claude_session_id": ""}})
        self.assertEqual(self.to_open(), [])
        self.assertFalse(any("set" in c for c in self.calls))

    def test_a_row_that_no_longer_resolves_is_stale(self):
        self.card("s1", "a" * 32, name="Gone", action="approve")
        self.run_act({"a" * 32: "ANSWERED: option: approve and open"}, pages={"Gone": None})
        self.assertEqual(self.to_open(), [])
        self.assertTrue(self.exists("s1.acted"))

    def test_an_unreadable_row_writes_nothing_and_stays_for_a_retry(self):
        self.card("s1", "a" * 32, name="Alpha", action="approve")
        import io, types

        def boom(vault, name):
            raise OSError("vault-api down")

        out = io.StringIO()

        def run(cmd):
            self.calls.append(cmd)
            return types.SimpleNamespace(stdout="ANSWERED: option: approve and open", returncode=0)

        fb.act(self.dir, "aa.py", run=run, out=out, read_row=boom, live_of=lambda: set())
        self.assertIn("could not be re-read", out.getvalue())
        self.assertFalse(self.exists("s1.acted"))
        self.assertEqual(self.to_open(), [])


if __name__ == "__main__":
    unittest.main()
