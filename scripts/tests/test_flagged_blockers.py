#!/usr/bin/env python3
"""Tests for `scripts/flagged-blockers.py` and the `post-batch --intro` body.

Every case is a fixture — none reads the live census, vault-api or the liveness endpoint.
"""

import importlib.util
import os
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


def task(title, status="in_progress", phase="execution", flag=False, blocked_by=(), session="", tid=None):
    return {
        "id": tid or title,
        "title": title,
        "vault": V,
        "status": status,
        "phase": phase,
        "flag": flag,
        "blocked_by": [f"[[{b}]]" for b in blocked_by],
        "claude_session_id": session,
    }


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


def run(cen, tasks, goals=(), live=(), frontmatter=None):
    api = FakeAPI(tasks, goals, frontmatter)
    index = fb.Index(fetch=api, base="http://localhost:9091")
    return fb.classify(cen, index, set(live)), api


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

    def test_closed_link_ends_the_chain(self):
        plan, _ = run(census(blocked("F", "A")), [
            task("F", flag=True), task("A", blocked_by=["Done"]), task("Done", status="aborted")])
        self.assertEqual(actions(plan), {"A": "open"})

    def test_cycle_is_named_with_no_action(self):
        plan, _ = run(census(blocked("F", "A")), [
            task("F", flag=True), task("A", blocked_by=["B"]), task("B", blocked_by=["A"])])
        self.assertEqual(plan["blockers"], [])
        self.assertEqual(len(plan["cycles"]), 1)
        self.assertEqual(set(plan["cycles"][0]["loop"]), {"A", "B"})
        lines = fb.card_tasks(plan)
        self.assertEqual(len(lines), 1)
        self.assertTrue(lines[0].startswith("cycle, no action:"))
        self.assertEqual(fb.confirm(plan, "y"), [])


def plan_of(*pairs):
    return {"blocked_rows": 3, "raw_blockers": len(pairs), "end_blockers": len(pairs), "claimed": 0,
            "cycles": [],
            "blockers": [{"vault": V, "name": n, "action": a, "why": "", "frees": ["F"]} for n, a in pairs]}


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
        self.assertEqual(fb.confirm(self.PLAN, "y"),
                         [{"vault": V, "name": "Alpha", "action": "approve"},
                          {"vault": V, "name": "Beta", "action": "open"}])


class CardBodies(unittest.TestCase):
    def test_blocker_card_body_drops_the_unapproved_claim(self):
        plan = plan_of(("Alpha", "approve"), ("Beta", "open"))
        body = aa.build_batch_payload(fb.card_tasks(plan), fb.card_intro(plan))
        self.assertNotIn("ready but unapproved", body)
        self.assertNotIn("each sits at `phase: todo`", body)
        self.assertIn("Reply `y`", body)
        self.assertIn("1. Alpha — approve", body)
        self.assertIn("2. Beta — open", body)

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

    def test_set_lines_change_with_action(self):
        a = fb.set_lines(plan_of(("Alpha", "approve")))
        b = fb.set_lines(plan_of(("Alpha", "open")))
        self.assertNotEqual(a, b)
        self.assertEqual(a, fb.set_lines(plan_of(("Alpha", "approve"))))


if __name__ == "__main__":
    unittest.main()
