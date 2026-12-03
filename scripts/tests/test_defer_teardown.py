#!/usr/bin/env python3
"""Tests for scripts/defer-teardown.py — the reads `/supervisor:defer` adds beyond the cascade.

Properties pinned, each one a plausible implementation gets wrong:

  * **A bare time in the past refuses.** Rolling `09:00` at 10:00 to tomorrow is the silent
    move the runbook forbids.
  * **A bare time becomes a full instant with offset.** `park-event.py register --recheck`
    refuses a date-only value, so `18:00` must not come back as `2026-12-03`.
  * **Every other form passes through untouched** — vault-cli owns their parsing.
  * **Bottom-up order with the block rule.** A goal manager whose worker stayed up is not
    closed (it would orphan the worker), and the topic manager is not closed while anything
    beneath it stayed up.
  * **The caller and non-live rows are never in the plan.** The caller closes itself last
    through session-close; a row with no live session is untouched (2026-11-30 ruling).

Run: python3 -m unittest discover -s scripts/tests -v
"""

import datetime as dt
import importlib.util
import json
import os
import pathlib
import tempfile
import unittest

_SCRIPTS = pathlib.Path(__file__).resolve().parent.parent
_spec = importlib.util.spec_from_file_location("defer_teardown", _SCRIPTS / "defer-teardown.py")
dtd = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(dtd)

NOW = dt.datetime.fromisoformat("2026-12-03T10:00:00+01:00")


class ResolveTime(unittest.TestCase):
    def test_bare_future_time_is_full_instant_with_offset(self):
        v, err = dtd.resolve_time("18:00", NOW)
        self.assertIsNone(err)
        self.assertEqual(v, "2026-12-03T18:00:00+01:00")

    def test_bare_past_time_refuses(self):
        v, err = dtd.resolve_time("09:00", NOW)
        self.assertIsNone(v)
        self.assertIn("already passed", err)

    def test_now_exactly_refuses(self):
        v, err = dtd.resolve_time("10:00", NOW)
        self.assertIsNone(v)

    def test_other_forms_pass_through(self):
        for form in ("2026-12-04", "2026-12-04T08:00:00+01:00", "+2d", "monday"):
            v, err = dtd.resolve_time(form, NOW)
            self.assertEqual((v, err), (form, None), form)

    def test_invalid_clock_is_not_rewritten(self):
        v, err = dtd.resolve_time("25:00", NOW)
        self.assertEqual((v, err), ("25:00", None))


def page(root, folder, name, fm, body=""):
    d = os.path.join(root, folder)
    os.makedirs(d, exist_ok=True)
    lines = "".join(f"{k}: {v}\n" for k, v in fm.items())
    with open(os.path.join(d, name + ".md"), "w", encoding="utf-8") as fh:
        fh.write(f"---\n{lines}---\n{body}")


class Tree(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        r = self.root = self.tmp.name
        page(r, "23 Topics", "T", {"status": "in_progress", "claude_session_id": "top"},
             "\n## Goals\n\n- [[G1]]\n- [[G2]]\n- [[Direct]]\n\n## Other\n- [[Nope]]\n")
        page(r, "24 Goals", "G1", {"status": "in_progress", "claude_session_id": "g1"},
             "\n# Tasks\n- [[A]]\n- [[B]]\n- [[Done]]\n# Notes\n- [[C]]\n")
        page(r, "24 Goals", "G2", {"status": "in_progress", "claude_session_id": "g2"},
             "\n# Tasks\n- [[C]]\n")
        page(r, "25 Tasks", "A", {"status": "in_progress", "claude_session_id": "wa"})
        page(r, "25 Tasks", "B", {"status": "in_progress", "claude_session_id": "wb"})
        page(r, "25 Tasks", "C", {"status": "in_progress", "claude_session_id": "wc"})
        page(r, "25 Tasks", "Done", {"status": "completed", "claude_session_id": "wd"})
        page(r, "25 Tasks", "Direct", {"status": "in_progress", "claude_session_id": "wx"})

    def tearDown(self):
        self.tmp.cleanup()

    def test_topic_tree_collects_real_non_terminal_pages(self):
        rows = dtd.build_tree(self.root, "topic", "T")
        sids = {r[2] for r in rows}
        self.assertEqual(sids, {"top", "g1", "g2", "wa", "wb", "wc", "wx"})
        self.assertNotIn("wd", sids)  # completed task

    def test_plan_is_bottom_up_and_skips_caller_and_idle(self):
        rows = dtd.build_tree(self.root, "topic", "T")
        live = {r[2]: True for r in rows}
        live["wb"] = False
        order = [r[2] for r in dtd.plan(rows, live, caller="top")]
        self.assertNotIn("top", order)
        self.assertNotIn("wb", order)
        tiers = [dtd.ORDER[r[0]] for r in dtd.plan(rows, live, caller="top")]
        self.assertEqual(tiers, sorted(tiers))

    def test_stuck_worker_blocks_its_goal_manager_and_the_topic(self):
        rows = dtd.build_tree(self.root, "topic", "T")
        live = {r[2]: True for r in rows}
        calls = []

        def closer(sid, dry):
            calls.append(sid)
            return ("gate-held", "gate-held ...") if sid == "wa" else ("closed", "ok")

        res = {r[0]: r[3] for r in dtd.teardown(rows, live, "caller", False, closer)}
        self.assertEqual(res["wa"], "gate-held")
        self.assertEqual(res["g1"], "blocked-below")
        self.assertEqual(res["g2"], "closed")
        self.assertEqual(res["top"], "blocked-below")
        self.assertNotIn("g1", calls)
        self.assertNotIn("top", calls)

    def test_all_close_when_nothing_refuses(self):
        rows = dtd.build_tree(self.root, "topic", "T")
        live = {r[2]: True for r in rows}
        res = dtd.teardown(rows, live, "top", True, lambda s, d: ("would-close", "ok"))
        self.assertTrue(all(r[3] == "would-close" for r in res))
        self.assertEqual(len(res), 6)


class ReviewFixes(unittest.TestCase):
    """PR #1173 review: heading prefix, shared-task parents, unreadable liveness."""

    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        r = self.root = self.tmp.name
        page(r, "23 Topics", "T", {"status": "in_progress", "claude_session_id": "top"},
             "\n## Goals\n- [[G1]]\n- [[G2]]\n")
        page(r, "24 Goals", "G1", {"status": "in_progress", "claude_session_id": "g1"},
             "\n# Tasks (open)\n- [[Shared]]\n")
        page(r, "24 Goals", "G2", {"status": "in_progress", "claude_session_id": "g2"},
             "\n# Tasks\n- [[Shared]]\n")
        page(r, "25 Tasks", "Shared", {"status": "in_progress", "claude_session_id": "ws"})

    def tearDown(self):
        self.tmp.cleanup()

    def test_heading_matches_by_prefix_like_the_awk_in_step_4(self):
        rows = dtd.build_tree(self.root, "goal", "G1")
        self.assertIn("ws", {r[2] for r in rows})

    def test_shared_task_blocks_every_goal_manager_above_it(self):
        rows = dtd.build_tree(self.root, "topic", "T")
        worker = [r for r in rows if r[2] == "ws"][0]
        self.assertEqual(worker[3], frozenset({"G1", "G2"}))
        live = {r[2]: True for r in rows}
        res = {r[0]: r[3] for r in dtd.teardown(
            rows, live, "caller", False,
            lambda s, d: ("gate-held", "x") if s == "ws" else ("closed", "ok"))}
        self.assertEqual(res["g1"], "blocked-below")
        self.assertEqual(res["g2"], "blocked-below")
        self.assertEqual(res["top"], "blocked-below")

    def test_unreadable_liveness_is_never_skipped_as_idle(self):
        rows = dtd.build_tree(self.root, "topic", "T")
        live = {r[2]: True for r in rows}
        live["ws"] = None
        calls = []
        res = {r[0]: r[3] for r in dtd.teardown(
            rows, live, "caller", False, lambda s, d: (calls.append(s), ("closed", "ok"))[1])}
        self.assertEqual(res["ws"], "liveness-unknown")
        self.assertNotIn("ws", calls)
        self.assertEqual(res["g1"], "blocked-below")
        self.assertEqual(res["g2"], "blocked-below")

    def test_liveness_word_reads_stderr_where_the_probe_writes_absent(self):
        self.assertIs(dtd.liveness_word("LIVE — x  heartbeat age 3s", ""), True)
        self.assertIs(dtd.liveness_word("", "ABSENT — no session id matches abc\n"), False)
        self.assertIsNone(dtd.liveness_word("", "UNKNOWN — endpoint down"))
        self.assertIsNone(dtd.liveness_word("", "AMBIGUOUS — two rows"))
        self.assertIsNone(dtd.liveness_word("", ""))

    def test_main_close_exits_1_when_a_row_stays_up(self):
        orig_live, orig_close = dtd.is_live, dtd.close_one
        dtd.is_live = lambda sid: True
        dtd.close_one = lambda sid, dry: ("gate-held", "x") if sid == "ws" else ("closed", "ok")
        try:
            import contextlib, io
            with contextlib.redirect_stdout(io.StringIO()) as out:
                rc = dtd.main(["close", "--subject", "T", "--branch", "topic",
                               "--vault-root", self.root, "--caller", "top"])
        finally:
            dtd.is_live, dtd.close_one = orig_live, orig_close
        self.assertEqual(rc, 1)
        self.assertIn("blocking: 3", out.getvalue())


class Subject(unittest.TestCase):
    def test_registration_wins_then_anchored_task(self):
        with tempfile.TemporaryDirectory() as root, tempfile.TemporaryDirectory() as mdir:
            page(root, "25 Tasks", "Mine", {"status": "in_progress", "claude_session_id": "s1"})
            self.assertEqual(dtd.resolve_subject("s1", root, mdir), ("task", "Mine", "anchored task"))
            with open(os.path.join(mdir, "s1.json"), "w") as fh:
                json.dump({"subject": "Echo", "branch": "topic"}, fh)
            self.assertEqual(dtd.resolve_subject("s1", root, mdir),
                             ("topic", "Echo", "manager registration"))

    def test_nothing_resolves(self):
        with tempfile.TemporaryDirectory() as root, tempfile.TemporaryDirectory() as mdir:
            page(root, "25 Tasks", "Old", {"status": "completed", "claude_session_id": "s2"})
            self.assertIsNone(dtd.resolve_subject("s2", root, mdir))


if __name__ == "__main__":
    unittest.main()
