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
        self.plan = plan_of(("Alpha", "approve"), ("Bad", "approve"), ("Beta", "open"), ("Gam", "decide"))
        self.plan["blockers"][0]["assignee"] = "agent-x"
        self.json = json
        self.calls = []

    def card(self, stem, item_id):
        with open(os.path.join(self.dir, stem + ".item"), "w") as fh:
            fh.write(item_id + "\n")
        with open(os.path.join(self.dir, stem + ".plan.json"), "w") as fh:
            self.json.dump(self.plan, fh)

    def run_act(self, polls):
        import io, types

        def run(cmd):
            self.calls.append(cmd)
            if "poll" in cmd:
                return types.SimpleNamespace(stdout=polls.get(cmd[-1], "OPEN"), returncode=0)
            return types.SimpleNamespace(stdout="", returncode=1 if "Bad" in cmd else 0)
        out = io.StringIO()
        fb.act(self.dir, "aa.py", run=run, out=out)
        return out.getvalue()

    def exists(self, name):
        return os.path.exists(os.path.join(self.dir, name))

    def to_open(self):
        p = os.path.join(self.dir, "to-open.txt")
        if not os.path.exists(p):
            return []
        with open(p, encoding="utf-8") as fh:
            return fh.read().splitlines()

    def test_yes_approves_hands_back_and_acts_once(self):
        self.card("s1", "a" * 32)
        polls = {"a" * 32: "ANSWERED: text: y\nANSWERED_BY: operator"}
        out = self.run_act(polls)
        self.assertIn("approved 1, handed 2", out)
        self.assertIn("approve failed: Bad", out)
        self.assertEqual(self.to_open(), ["v|Alpha", "v|Beta"])
        approves = [c for c in self.calls if "approve" in c]
        self.assertIn(["vault-cli", "--vault", V, "task", "approve", "Alpha", "--by", "operator"], approves)
        self.assertFalse(any("--assignee" in c for c in approves))
        self.assertTrue(self.exists("s1.acted"))
        self.calls.clear()
        self.run_act(polls)
        self.assertEqual(self.calls, [])
        self.assertEqual(self.to_open(), ["v|Alpha", "v|Beta"])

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
        self.run_act({"g" * 32: "ANSWERED: text: no, not now"})
        self.assertTrue(self.exists("s1.acted"))
        self.assertEqual(self.to_open(), [])


if __name__ == "__main__":
    unittest.main()
