#!/usr/bin/env python3
"""Tests for scripts/who-needs-me.py.

Covers the logic that decides which sessions land in `Needs you`. The feed
answers "was a gate raised", never "is a gate open", and it is triaged
oldest-first -- so a false positive is not merely noise, it is the first thing a
manager reaches. Measured 2026-09-19: 19 listed, roughly 7 real.

Four false-positive classes, each reproduced against the frozen corpus in
`fixtures/attention-feed-baseline.json`:

  * Class 1 -- HTML-entity padding. A closer written `👤 You: &nbsp;&nbsp;nothing`
    is six literal characters, not whitespace, so `startswith("nothing")` is
    False and the parked session is reclassified as an open question.
  * Class 2 -- `later (on <trigger>):` is a parked wait, not a gate. It does not
    begin with `nothing`, so it enters the feed and stays there for hours.
  * Class 3 -- peer-gate restatement. A closer naming another pane while
    describing that pane's gate is not a second INDEPENDENT gate.
  * Class 4 -- a close gate (`approve: /vault-cli:session-close`) whose anchored
    task already reads `status: completed` is reapable, not an operator decision.

The corpus is load-bearing and its provenance is recorded per case: `live` means
copied verbatim from a real `*.needs.json`, `constructed` means hand-written
because no live instance survived. A constructed case is a parser unit case and
carries no claim about the live fleet -- see the fixture's `provenance_legend`.

The no-regression bar is the `genuine` cases: a real, currently-open gate must
still appear. A fix that suppresses everything passes every defect assertion and
fails these.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
import time
import unittest
from unittest import mock

# Side effect only: points the start-time cache at an isolated per-run store, in one shared
# home so five suites cannot each assign the same key and leave only the last standing.
import start_cache_isolation  # noqa: E402,F401

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "who-needs-me.py")
_FIXTURE = os.path.join(_HERE, "fixtures", "attention-feed-baseline.json")

_spec = importlib.util.spec_from_file_location("who_needs_me", _SCRIPT)
wnm = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(wnm)

_dtach_spec = importlib.util.spec_from_file_location(
    "dtach_sessions", os.path.join(os.path.dirname(_HERE), "dtach_sessions.py"))
dtach_sessions = importlib.util.module_from_spec(_dtach_spec)
_dtach_spec.loader.exec_module(dtach_sessions)

#: The real reader, captured before any test can stub it. Several classes in this
#: module swap `wnm.last_assistant_text` for a fixed string and restore whatever they
#: found — so once one leaks, every later class inherits the stub and a test that
#: means to exercise the real file read silently measures someone else's constant.
_REAL_LAST_ASSISTANT_TEXT = wnm.last_assistant_text

with open(_FIXTURE, encoding="utf-8") as _handle:
    CORPUS = json.load(_handle)

CASES = CORPUS["cases"]


def classify(case):
    """Run one corpus case through the parser and report how it classifies.

    Mirrors main(): reclassify_idle() re-derives an `idle` record from the
    transcript, then is_open_gate() decides `Needs you` membership and
    is_reapable() decides `Reapable` membership. Both are reported and both are
    asserted, because a record leaves `Needs you` *by becoming* reapable — a fix
    that dropped it from the feed without landing it in `Reapable` would hide a
    decision the operator owns, and an `in_feed`-only corpus cannot tell that apart
    from a correct fix. Idle cases carry their transcript tail inline, so the
    transcript read is stubbed rather than reaching for a real file.
    """
    record = dict(case["record"])
    wnm.last_assistant_text = lambda _rec, _t=case.get("last_assistant_text"): _t or ""
    record = wnm.reclassify_idle(record)

    extra = {}
    if "peer_pane" in case:
        extra["open_panes"] = {case["peer_pane"]}
    if "anchored_task" in case:
        extra["task_status"] = lambda _rec, _c=case: _c["anchored_task"]["status"]

    try:
        return {"in_feed": wnm.is_open_gate(record, **extra),
                "reapable": wnm.is_reapable(record, extra.get("task_status")),
                # The third surface: a rendered closer panel is listed but never
                # counted as a block. Asserting only `in_feed` would let a fix that
                # dropped panels entirely pass -- which is the regression SC2 forbids.
                "is_panel": wnm.is_rendered_panel(record)}
    except TypeError as exc:
        raise AssertionError(
            f"is_open_gate() has no seam for {case['class']} "
            f"(needs {sorted(extra)}): {exc}"
        ) from exc


class ParserNormalization(unittest.TestCase):
    """Classes 1 and 2 -- pure parser defects, no extra context needed."""

    def closer(self, text):
        return {"session_id": "unit", "pane": "1", "cwd": "/tmp", "kind": "idle",
                "detail": "OK", "ts": 0, "state": "open"}

    def feed(self, closer_line, kind="idle"):
        wnm.last_assistant_text = lambda _rec, _t=closer_line: _t
        return wnm.is_open_gate(wnm.reclassify_idle(self.closer(closer_line)))

    def test_plain_nothing_is_not_a_gate(self):
        """The control: already correct today, and must stay correct."""
        self.assertFalse(self.feed("👤 You: nothing"))

    def test_nbsp_padded_nothing_is_not_a_gate(self):
        """Class 1. `&nbsp;` is not whitespace, so strip() does not remove it."""
        self.assertFalse(self.feed("👤 You: &nbsp;&nbsp;&nbsp;&nbsp;nothing"))

    def test_nbsp_without_space_is_not_a_gate(self):
        """Class 1, second shape: no space between the colon and the entity."""
        self.assertFalse(self.feed("👤 You:&nbsp;nothing"))

    def test_later_on_trigger_is_not_a_gate(self):
        """Class 2. A parked wait is not an unanswered gate."""
        self.assertFalse(self.feed("👤 You: later (on flying it): refresh head/module stock"))

    def test_later_on_trigger_with_leading_space_is_not_a_gate(self):
        self.assertFalse(self.feed("👤 You:  later (on the next live Discord call): ask a question"))

    def test_pick_is_a_gate(self):
        self.assertTrue(self.feed("👤 You: pick — 1. do the thing (recommended) · 2. skip"))

    def test_you_run_is_a_gate(self):
        self.assertTrue(self.feed("👤 You: you run: reopen the broker console"))

    def test_approve_is_a_gate(self):
        self.assertTrue(self.feed("👤 You: approve: apply to prod"))


class ContextDependentClasses(unittest.TestCase):
    """Classes 3 and 4, plus the Class 3 over-suppression guard.

    Neither class is decidable from the record alone: one needs to know which
    panes hold an open gate, the other whether the anchored task is finished.
    """

    def rec(self, detail, pane="1"):
        return {"session_id": "unit", "pane": pane, "cwd": "/tmp", "kind": "question",
                "detail": detail, "ts": 0, "state": "open"}

    def test_peer_restatement_is_not_a_gate(self):
        """Class 3 — pane 285 carries this gate; the restater is a duplicate."""
        self.assertFalse(wnm.is_open_gate(
            self.rec("The dev-promotion approval in pane 285 — yours alone"),
            open_panes={"285"}))

    def test_mentioning_a_pane_that_holds_no_gate_is_still_a_gate(self):
        """Class 3 guard — a mere mention must never be suppressed."""
        self.assertTrue(wnm.is_open_gate(
            self.rec("The dev-promotion approval in pane 285 — yours alone"),
            open_panes=set()))

    def test_referencing_your_own_pane_is_not_a_peer(self):
        self.assertTrue(wnm.is_open_gate(
            self.rec("pane 285 needs you", pane="285"), open_panes={"285"}))

    def test_close_gate_on_a_finished_task_is_not_a_gate(self):
        """Class 4 — reapable, so it is not counted under Needs you."""
        self.assertFalse(wnm.is_open_gate(
            self.rec("approve: /vault-cli:session-close"),
            task_status=lambda _rec: "completed"))

    def test_close_gate_on_an_open_task_is_still_a_gate(self):
        self.assertTrue(wnm.is_open_gate(
            self.rec("approve: /vault-cli:session-close"),
            task_status=lambda _rec: "in_progress"))

    def test_close_gate_without_a_resolver_is_still_a_gate(self):
        """Fails safe — no evidence, no suppression."""
        self.assertTrue(wnm.is_open_gate(
            self.rec("approve: /vault-cli:session-close"), task_status=None))

    def test_only_the_close_gate_is_reapable(self):
        """A production approval is not made reapable by a finished task."""
        self.assertTrue(wnm.is_open_gate(
            self.rec("approve: apply the merged template to prod"),
            task_status=lambda _rec: "completed"))


class CloseGateForms(unittest.TestCase):
    """Both sanctioned close forms count; neither trap does.

    `vault-cli:sync-progress` Phase 6 emits the `approve:` form, while the
    operator's global DONE rule prescribes the `pick` form. Matching only the first
    left `Reapable (0)` while a finished session using the second sat in
    `Needs you` in the same run (measured 2026-09-19, pane 17).
    """

    def test_approve_form_is_a_close_gate(self):
        self.assertTrue(wnm.is_close_gate_closer("approve: /vault-cli:session-close"))

    def test_pick_form_is_a_close_gate(self):
        self.assertTrue(wnm.is_close_gate_closer(
            "pick — 1. /vault-cli:sync-progress, then /vault-cli:session-close "
            "(recommended) · 2. /vault-cli:session-close directly"))

    def test_pick_leading_with_session_close_is_a_close_gate(self):
        self.assertTrue(wnm.is_close_gate_closer(
            "pick — 1. /vault-cli:session-close (recommended) · 2. keep working"))

    def test_pick_offering_other_work_is_not_a_close_gate(self):
        """First disposition is other work, so the operator is not being asked to close."""
        self.assertFalse(wnm.is_close_gate_closer(
            "pick — 1. keep SC3 as designed; label when you can · 2. rewrite SC3"))

    def test_later_mentioning_session_close_is_not_a_close_gate(self):
        """The widening trap -- a deferral that merely mentions session-close.

        Widening a prefix test into a containment test is exactly how a
        false-negative fix becomes a false positive.
        """
        self.assertFalse(wnm.is_close_gate_closer(
            "later (on the next live call): run /vault-cli:session-close"))

    def test_production_approval_is_not_a_close_gate(self):
        self.assertFalse(wnm.is_close_gate_closer("approve: apply the merged template to prod"))


class StaleDetailIsNotTheLiveCloser(unittest.TestCase):
    """`detail` is hook-written once and never refreshed.

    A hook-written `question` record goes stale the moment its session clears one
    gate and raises another. Measured 2026-09-19: panes 338 and 254 carried a
    cleared `you run:` push gate in `detail` while their live closer was the close
    gate, and both were rejected before their task file was ever opened.
    """

    def rec(self, detail):
        return {"session_id": "unit", "pane": "1", "cwd": "/tmp", "kind": "question",
                "detail": detail, "ts": 0, "state": "open"}

    def stale(self, transcript_closer,
              detail="you run: ! cd ~/.claude && git push origin master"):
        wnm.last_assistant_text = lambda _rec, _t=transcript_closer: f"👤 You: {_t}"
        return self.rec(detail)

    def test_stale_detail_with_a_live_close_gate_is_reapable(self):
        self.assertTrue(wnm.is_reapable(
            self.stale("approve: /vault-cli:session-close"),
            task_status=lambda _rec: "completed"))

    def test_stale_detail_with_a_live_close_gate_leaves_the_feed(self):
        self.assertFalse(wnm.is_open_gate(
            self.stale("approve: /vault-cli:session-close"),
            task_status=lambda _rec: "completed"))

    def test_stale_detail_with_a_live_pick_close_gate_is_reapable(self):
        self.assertTrue(wnm.is_reapable(
            self.stale("pick — 1. /vault-cli:session-close (recommended) · 2. keep working"),
            task_status=lambda _rec: "completed"))

    def test_cleared_gate_alone_is_not_reapable(self):
        """The cached text is a cleared gate, not a close gate -- no evidence."""
        self.assertFalse(wnm.is_reapable(
            self.rec("you run: ! cd ~/.claude && git push origin master"),
            task_status=lambda _rec: "completed"))

    def test_missing_transcript_falls_back_to_detail(self):
        """A record whose session file is gone is classified on what was recorded."""
        wnm.last_assistant_text = lambda _rec: ""
        self.assertTrue(wnm.is_reapable(
            self.rec("approve: /vault-cli:session-close"),
            task_status=lambda _rec: "completed"))


class SiblingRegressionBar(unittest.TestCase):
    """The opposite defect — a real gate omitted.

    [[a separate task]] fixed file-existence as
    the gate test: the hook deleted the record on ANY later event, so a background
    task completing erased an open gate and the pane vanished with nothing left to
    classify. `state: answered` is now the only clearing signal, and this pins both
    halves of it — a fix that over-suppresses must fail here.
    """

    def rec(self, state):
        r = {"session_id": "unit", "pane": "1", "cwd": "/tmp", "kind": "question",
             "detail": "pick — 1. do the thing (recommended) · 2. skip", "ts": 0}
        if state is not None:
            r["state"] = state
        return r

    def test_answered_record_is_not_a_gate(self):
        self.assertFalse(wnm.is_open_gate(self.rec("answered")))

    def test_open_record_is_a_gate(self):
        self.assertTrue(wnm.is_open_gate(self.rec("open")))

    def test_record_without_state_is_still_a_gate(self):
        """Fail-open: a missing clearing signal is not a clearing signal."""
        self.assertTrue(wnm.is_open_gate(self.rec(None)))


class BaselineCorpus(unittest.TestCase):
    """Every case in the frozen 2026-09-19 corpus, one test each."""


def _corpus_test(case):
    def test(self):
        got = classify(case)
        for surface in ("in_feed", "reapable", "is_panel"):
            self.assertEqual(
                got[surface],
                case["expect"][surface],
                f"{case['id']} [{case['class']}/{case['provenance']}] {surface}: {case['why']}",
            )
    test.__name__ = "test_" + case["id"].replace("-", "_")
    test.__doc__ = f"[{case['class']}/{case['provenance']}] {case['why']}"
    return test


for _case in CASES:
    setattr(BaselineCorpus, _corpus_test(_case).__name__, _corpus_test(_case))


class CorpusIntegrity(unittest.TestCase):
    """The corpus must stay able to discriminate -- a corpus that cannot fail
    is not evidence."""

    def test_every_defect_class_is_represented(self):
        classes = {c["class"] for c in CASES}
        self.assertEqual(classes, {"class1", "class2", "class3", "class4", "class5", "genuine"})

    def test_both_outcomes_are_represented(self):
        outcomes = {c["expect"]["in_feed"] for c in CASES}
        self.assertEqual(outcomes, {True, False})

    def test_provenance_is_recorded_for_every_case(self):
        for case in CASES:
            self.assertIn(case["provenance"], ("live", "constructed"), case["id"])

    def test_constructed_cases_are_flagged_in_their_rationale(self):
        """A constructed case must never read as live evidence."""
        for case in CASES:
            if case["provenance"] == "constructed":
                self.assertIn("CONSTRUCTED", case["why"], case["id"])

    def test_genuine_controls_exist_for_multiple_closer_verbs(self):
        """No-regression coverage: a fix that suppresses everything must fail."""
        genuine = [c for c in CASES if c["class"] == "genuine" and c["expect"]["in_feed"]]
        self.assertGreaterEqual(len(genuine), 5, "too few genuine controls to catch over-suppression")

    def test_both_reapable_outcomes_are_represented(self):
        """A corpus that cannot tell reapable from not is not evidence for this fix."""
        outcomes = {c["expect"]["reapable"] for c in CASES}
        self.assertEqual(outcomes, {True, False})

    def test_reapable_and_in_feed_are_mutually_exclusive(self):
        """A record is either the operator's to close or in the queue -- never both."""
        for case in CASES:
            if case["expect"]["reapable"]:
                self.assertFalse(case["expect"]["in_feed"], case["id"])

    def test_panel_and_elicitation_are_both_represented(self):
        """Class 5's whole point. Both sides must be in the corpus, or it cannot
        tell the correct fix from either wrong one: a fix that counts panels as
        blocks (over-reporting) and a fix that drops them entirely (hiding panes)
        each need a case that goes red."""
        panels = [c for c in CASES if c["expect"]["is_panel"]]
        real_gates = [c for c in CASES if c["class"] == "class5" and c["expect"]["in_feed"]]
        self.assertGreaterEqual(
            len(panels), 2, "no panel cases -- a fix that drops panels entirely would pass")
        self.assertGreaterEqual(
            len(real_gates), 1,
            "no class5 no-regression bar -- a fix that suppresses every question would pass")

    def test_both_defects_and_both_traps_are_represented(self):
        """A fix for one half must not be able to pass on the others."""
        ids = {c["id"] for c in CASES}
        for required in ("class4-constructed-stale-detail",
                         "class4-constructed-pick-close-form",
                         "class4-guard-later-mentions-session-close",
                         "class4-guard-pick-offering-other-work"):
            self.assertIn(required, ids)


class OrphanLiveness(unittest.TestCase):
    """Class 5 -- an item whose session is gone, rendered because its pane outlived it.

    The feed's render filter was `str(rec["pane"]) in pmap`: pane existence standing
    in for session liveness. A pane id is a lease, not an identifier -- WezTerm
    renumbers and reuses them -- and a session killed without emitting `SessionEnd`
    leaves its item open forever on a pane that still exists.

    The fix applies the liveness rule's `quiet` verdict, which is **both** signals:
    absent from the session registry AND a stale transcript. Either one alone is
    wrong, and each has its own case below -- registry absence alone drops live
    headless workers, and transcript staleness alone drops a live-but-idle session.

    `is_live()` stays a pure predicate (records, pane map, quiet set); the two
    machine-reading halves are `live_session_ids()` and `quiet_session_ids()`.
    """

    LIVE = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"   # registered, interactive
    HEADLESS = "cccccccc-3333-4333-8333-cccccccccccc"  # live worker, NO registry entry
    DEAD = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"   # no registry entry, stale transcript

    def setUp(self):
        self._age = wnm.session_transcript_age
        wnm._AGE_CACHE.clear()
        self.addCleanup(self._restore)

    def _restore(self):
        wnm.session_transcript_age = self._age
        wnm._AGE_CACHE.clear()

    def ages(self, mapping):
        """Stub the transcript read: sid -> age in seconds (absent => inf)."""
        wnm.session_transcript_age = lambda sid: mapping.get(sid, float("inf"))

    def rec(self, sid, pane="7"):
        return {"session_id": sid, "pane": pane, "cwd": "/tmp",
                "kind": "question", "detail": "pick — 1. do the thing"}

    def registry(self, ids):
        """A temp registry dir holding one `<pid>.json` per id, in the real shape."""
        d = tempfile.mkdtemp(prefix="attn-registry-")
        for i, sid in enumerate(ids):
            with open(os.path.join(d, f"{1000 + i}.json"), "w", encoding="utf-8") as f:
                json.dump({"pid": 1000 + i, "sessionId": sid, "cwd": "/tmp",
                           "status": "idle"}, f)
        return d

    def quiet(self, records, registry_ids, ages):
        self.ages(ages)
        return wnm.quiet_session_ids(records, wnm.live_session_ids(self.registry(registry_ids)))

    # --- SC1: the orphan is not rendered -------------------------------------

    def test_dead_session_with_live_pane_is_not_rendered(self):
        """The whole defect: pane present, session gone (absent + stale) -> no row."""
        rec = self.rec(self.DEAD)
        q = self.quiet([rec], [], {self.DEAD: 10 * 3600})
        self.assertEqual(q, {self.DEAD})
        self.assertFalse(wnm.is_live(rec, {"7": {}}, q))

    def test_store_vouched_session_is_never_quiet(self):
        """The correction: a row the STORE vouched for is not re-judged here.

        The store resolves producer liveness server-side and drops dead askers as a
        side effect of the read, so a row that came back from it has ALREADY had its
        liveness decided -- by the component that owns that question, with a better
        signal than this reader has. Re-deciding it on transcript staleness is a
        *worse* opinion, and it is wrong for exactly the class this feed protects: a
        session blocked on a gate writes nothing, so its transcript ages past
        LIVE_WINDOW, so the reader called it `provably finished` and dropped the row
        the operator was being waited on -- the ask vanishing BECAUSE nobody answered
        it. Measured 2026-09-28 on pane 2555: row present 09:46:48, absent 09:51:48,
        back 10:01:49, while the store held its open item throughout.
        """
        rec = self.rec(self.DEAD)
        rec["store_vouched"] = True
        q = self.quiet([rec], [], {self.DEAD: 10 * 3600})
        self.assertEqual(q, set())
        self.assertTrue(wnm.is_live(rec, {"7": {}}, q))

    def test_unvouched_row_keeps_the_orphan_rule(self):
        """The protection the correction must NOT break -- same shape, no voucher.

        A log-fallback row was never liveness-filtered by anything, so registry
        absence plus staleness is still the best signal available and the orphan must
        still be dropped. ⚠️ Widening the correction to "a session holding an open
        gate is never quiet" fails this test and the one above it -- that was the
        first attempt, and blocked-live and dead are indistinguishable under these
        two signals alone. Only the store's own verdict separates them.
        """
        rec = self.rec(self.DEAD)
        q = self.quiet([rec], [], {self.DEAD: 10 * 3600})
        self.assertEqual(q, {self.DEAD})
        self.assertFalse(wnm.is_live(rec, {"7": {}}, q))

    def test_live_session_with_live_pane_is_rendered(self):
        """SC2, the asymmetry: a fix that drops every unmatched open fails here."""
        rec = self.rec(self.LIVE)
        q = self.quiet([rec], [self.LIVE], {self.LIVE: 10 * 3600})
        self.assertEqual(q, set())
        self.assertTrue(wnm.is_live(rec, {"7": {}}, q))

    def test_pane_check_stays_necessary(self):
        """SC1 third clause: a live session with no live pane -> not rendered.

        The jump line is this feed's payload; a row the operator cannot jump to is
        not actionable.
        """
        rec = self.rec(self.LIVE)
        q = self.quiet([rec], [self.LIVE], {self.LIVE: 0})
        self.assertFalse(wnm.is_live(rec, {}, q))

    # --- the pane-less class: a headless worker's open gate -------------------

    def test_pane_less_store_vouched_gate_is_rendered(self):
        """SC1: a headless worker owns no pane, and its open gate must still render.

        The pane clause is `str(rec["pane"]) not in pmap`, and `""` is never a pane
        key -- so a headless worker's open, answerable gate was dropped one filter
        before `row()`, which ALREADY renders the actionable handover
        (`answer_handover`, `:1412-1424`). Measured 2026-10-06: three reader runs
        inside the item's open window rendered no row for it in any section.

        ⚠️ Pre-fix this fails ON THE ASSERTION, not by failing to import and not on a
        symbol-existence check -- that distinction is the criterion, because a
        vacuous pre-fix failure would certify nothing.
        """
        rec = self.rec(self.HEADLESS, pane="")
        rec.update({"ts": 0, "store_vouched": True, "kind": "permission",
                    "store_item_id": "2f13c7ba2755d73553333eb6611069b8"})
        q = self.quiet([rec], [], {self.HEADLESS: 30})
        self.assertTrue(wnm.is_live(rec, {"7": {}}, q),
                        "a pane-less store-vouched gate must render")
        line = wnm.row(rec, {"7": {}}, "permission", None)
        self.assertIn("answer:", line, "the handover must name the answering command")
        self.assertIn("2f13c7ba2755d73553333eb6611069b8", line,
                      "the handover must name the STORE's item id, not the log's")

    def test_pane_less_unvouched_row_is_still_dropped(self):
        """The protection the exemption must NOT break -- same shape, no voucher.

        A pane-less log-fallback row was never liveness-filtered by the store, so
        absence from the registry plus staleness is still the best signal available
        and the orphan must still be dropped. Widening the exemption to "a pane-less
        open gate is never dropped" fails this test.
        """
        rec = self.rec(self.DEAD, pane="")
        q = self.quiet([rec], [], {self.DEAD: 10 * 3600})
        self.assertFalse(wnm.is_live(rec, {"7": {}}, q))

    def test_pane_backed_row_still_carries_its_own_jump(self):
        """SC3: the pane-backed control -- the exemption must not touch it.

        A tab worker's row keeps its own pane id and a working jump, so the fix
        cannot have been "render everything".
        """
        rec = self.rec(self.LIVE)
        rec["ts"] = 0
        q = self.quiet([rec], [self.LIVE], {self.LIVE: 0})
        self.assertTrue(wnm.is_live(rec, {"7": {}}, q))
        self.assertIn("/api/1.0/panes/7/activate",
                      wnm.row(rec, {"7": {}}, "question", None))

    def test_store_vouched_row_with_a_dead_pane_is_still_dropped(self):
        """The exemption's pane half, pinned on the shape that can actually occur.

        `test_pane_backed_row_still_carries_its_own_jump` uses `self.rec(self.LIVE)`,
        which carries no `store_vouched`, and its pane `"7"` IS a key of `{"7": {}}` --
        so the pane clause is never reached in the failing direction. Without this
        case, rewriting the exemption as `if not rec.get("store_vouched"): return False`
        would pass every other test while admitting pane-backed store-vouched rows
        whose pane is gone, which is the widening the fix deliberately avoids.
        """
        rec = self.rec(self.LIVE, pane="479")
        rec.update({"ts": 0, "store_vouched": True, "kind": "permission",
                    "store_item_id": "75264206"})
        q = self.quiet([rec], [self.LIVE], {self.LIVE: 0})
        self.assertFalse(wnm.is_live(rec, {"7": {}}, q),
                         "a pane the map does not hold still drops a vouched row")

    # --- the two halves of `quiet`, each of which alone is wrong --------------

    def test_live_headless_worker_is_not_quiet_despite_no_registry_entry(self):
        """THE REGRESSION CASE -- registry absence alone is not death.

        A headless worker is an in-process SDK `query()` in the supervisor server: it
        holds no socket, so Claude Code writes it no registry entry at all. Measured
        2026-09-21: of 21 workers the ledger called `running`, 0 were in the registry.
        A filter keyed on registry absence alone therefore drops every gate a headless
        worker raises -- including ones it is asking right now. The fresh transcript is
        what separates it from a finished session.
        """
        rec = self.rec(self.HEADLESS)
        q = self.quiet([rec], [], {self.HEADLESS: 30})   # absent from registry, fresh
        self.assertEqual(q, set(), "a live headless worker must not read as quiet")
        self.assertTrue(wnm.is_live(rec, {"7": {}}, q))

    def test_live_but_idle_session_is_not_quiet_despite_stale_transcript(self):
        """The mirror case -- transcript staleness alone is not death either.

        A registered session with an idle transcript is `live` per the rule's
        `stale + alive` row. This is why transcript recency alone was rejected as the
        source: it would drop a genuinely parked gate.
        """
        rec = self.rec(self.LIVE)
        q = self.quiet([rec], [self.LIVE], {self.LIVE: 10 * 3600})   # stale, registered
        self.assertEqual(q, set())
        self.assertTrue(wnm.is_live(rec, {"7": {}}, q))

    def test_fresh_transcript_absent_from_registry_is_indeterminate_not_quiet(self):
        """The rule's `fresh + none` row is `indeterminate`, and cannot prove death."""
        rec = self.rec(self.HEADLESS)
        q = self.quiet([rec], [], {self.HEADLESS: 1})
        self.assertNotIn(self.HEADLESS, q)

    # --- SC3: the registry is read, and its absence is not death --------------

    def test_unreadable_registry_reads_as_live_and_drops_nothing(self):
        """The degradation clause -- and the trap that made it necessary.

        `glob` on a missing directory returns `[]` rather than raising, so an absent
        registry reads as "no session is live" and sweeps the entire feed. Absence is
        not evidence of death; it is evidence the probe cannot run. Mirrors
        `session-liveness-checker.go:59-77` (a failed read returns live, not gone).
        """
        self.assertIsNone(wnm.live_session_ids("/nonexistent/registry/path"),
                          "unreadable registry must be None, not an empty set")
        rec = self.rec(self.DEAD)
        q = wnm.quiet_session_ids([rec], None)   # None => nothing provably quiet
        self.assertEqual(q, set())
        self.assertTrue(wnm.is_live(rec, {"7": {}}, q),
                        "an unreadable registry must drop nothing")

    def test_empty_registry_is_not_none(self):
        """A real but empty registry IS evidence -- distinct from an unreadable one."""
        self.assertEqual(wnm.live_session_ids(self.registry([])), set())

    def test_registry_reader_uses_the_documented_field(self):
        """`sessionId` is the registry's key; a renamed field must not read as dead."""
        self.assertEqual(wnm.live_session_ids(self.registry([self.LIVE])), {self.LIVE})


    def test_reader_delegates_to_the_registry_rather_than_reimplementing_it(self):
        """SC3's evidence is the CALL, not verdict agreement.

        A hand-duplicated check that happens to match on fixtures passes a
        verdict-agreement reading and is exactly the drift the criterion exists to
        prevent. This asserts the seam: `quiet_session_ids()` consults the registry
        set it is handed, and `main()` sources that set from the registry reader.

        The seam moved from `live_session_ids()` to `read_registry()` on 2026-09-21,
        when the ownership check needed the registry's *names* and not only its ids.
        One read now answers both questions, so `main()` takes the map and derives
        the set from it — the call is still a delegation, not a reimplementation.
        """
        rec = self.rec(self.DEAD)
        q = self.quiet([rec], [], {self.DEAD: 10 * 3600})
        self.assertIn(self.DEAD, q)
        with open(_SCRIPT, encoding="utf-8") as handle:
            src = handle.read()
        self.assertIn("read_registry()", src,
                      "main() must source liveness from the registry reader")


class PaneResolutionWithoutALogLine(unittest.TestCase):
    """A store row whose pane the event log cannot locate must still be rendered.

    ⚠️ **The defect, and why the pane is absent rather than wrong.** A store row takes
    its pane from the hook's own event log, joined on `dedup_key`
    (`normalize_store_item`). When no line exists under that key the row carries no
    pane at all, and `is_live()`'s pane clause -- `str(rec.get("pane")) not in pmap` --
    then drops the row before any classifier sees it. The operator is never told the
    session is parked, so it waits indefinitely: the ask disappears *because* nobody
    answered it. Measured 2026-10-01 on a parked pane 479 (session `29d4464c`), whose
    store item was open and whose modal footer was on screen, while the feed rendered
    the pane `absent`.

    Two live producers write no line under their own `dedup_key`, so the row has no
    pane to record: `attention-push.py` (a `session:`-marked declaration, not a hook
    event) and, after `owned_pane()` began refusing an unprovable pane, any session
    that **inherits** `WEZTERM_PANE` from its spawner -- a headless worker does this by
    construction, and its item now carries an empty pane by design.

    **The fix is the join the board already uses.** `attention-controller` resolved
    this same class with a second resolution source beside the log: the item's session
    is named from its registry entry, and that name is matched against the live panes'
    glyph-stripped titles. The feed has the identical join already -- `is_routable()`
    proves a *recorded* pane by exactly that test -- so this is the same predicate
    reached from the other side, not a new one.

    **Why a name-keyed join is the right instrument here.** The registry carries
    `sessionId` and `name`; a pane carries `pane_id` and `title`. The glyph-stripped
    title-vs-name comparison is the only session->pane join either side can observe,
    and it makes no claim when the session cannot be named -- which is what keeps a
    nameless row from being routed to a plausible-looking wrong pane.
    """

    SID = "dddddddd-4444-4444-8444-dddddddddddd"
    NAME = "Parked Worker"

    def setUp(self):
        self._age = wnm.session_transcript_age
        wnm._AGE_CACHE.clear()
        self.addCleanup(self._restore)

    def _restore(self):
        wnm.session_transcript_age = self._age
        wnm._AGE_CACHE.clear()

    def pane_map(self, title=None, pane_id=479):
        """The live panes as `wezterm cli list --format json` reports them."""
        return {str(pane_id): {"pane_id": pane_id, "title": title or f"◐ {self.NAME}"}}

    #: Distinguishes "caller passed nothing" from "caller passed an empty string",
    #: which the unnamed-session case needs to express.
    _UNSET = object()

    def registry(self, name=_UNSET, sid=_UNSET):
        """A registry map in the real shape; the no-arg call is the EMPTY one.

        `{}` and `None` are different answers and the tests below use both: an empty
        registry means no session is registered, while `None` is an *unreadable* one
        that proves nothing. Collapsing them is the `pane-reads.md` defect.
        """
        if name is self._UNSET and sid is self._UNSET:
            return {}
        return {(self.SID if sid is self._UNSET else sid):
                (self.NAME if name is self._UNSET else name)}

    def live_registry(self):
        """The registry holding this session under its real name."""
        return self.registry(sid=self.SID, name=self.NAME)

    def store_row(self, pane=None, sid=_UNSET):
        """A store row as `normalize_store_item` yields it when the join found no line.

        `store_vouched` is set, as `needs_source()` sets it on every store row: the
        store resolved the producer's liveness server-side, so this reader must not
        re-judge it -- the row's absence from the feed is the pane clause's doing, not
        the quiet set's, and the fixture must not be able to pass for the wrong reason.
        """
        return {"session_id": self.SID if sid is self._UNSET else sid, "pane": pane, "cwd": "/tmp",
                "kind": "permission", "detail": "Bash: make build -n",
                "state": "open", "ts": 0, "store_vouched": True,
                "store_item_id": "75264206"}

    # --- the defect: no pane -> dropped --------------------------------------

    def test_store_row_without_a_pane_renders_pane_less(self):
        """The fix: an unresolvable pane no longer drops a store-vouched gate.

        This test previously pinned the opposite, and its own docstring named it "the
        current, wrong behaviour the fix must change". The row is live by every other
        signal -- the session is registered, its transcript is fresh, and the pane its
        name resolves to is on screen -- and only the absent pane dropped it.
        `resolve_missing_panes()` closes the case where the name DOES match a pane
        title. A headless worker's name matches none, because it owns no pane at all,
        so its row reached the pane clause with `pane: ""` and was dropped one filter
        before `row()` -- which already renders the actionable handover for exactly
        this shape. Measured 2026-10-06: a parked headless worker's `open`,
        `permission`-class item rendered no row in any section, across three reader
        runs inside its open window.
        """
        rec = self.store_row()
        self.assertIsNone(rec["pane"], "the fixture must carry NO pane to be the case")
        self.assertTrue(wnm.is_live(rec, self.pane_map(), set()),
                        "a store-vouched pane-less gate must reach the feed")

    def test_resolving_the_pane_by_name_makes_the_row_live(self):
        """SC2: the resolved pane survives `is_live()`, so the row reaches the feed."""
        rec = wnm.resolve_missing_panes([self.store_row()], self.pane_map(),
                                        self.live_registry())[0]
        self.assertEqual(str(rec["pane"]), "479", "the pane is resolved by name")
        self.assertTrue(wnm.is_live(rec, self.pane_map(), set()))

    def test_resolved_pane_is_routable(self):
        """The jump line is this feed's payload -- a resolved pane must carry one.

        A pane filled in for liveness but refused by `is_routable()` would render the
        row with no way to reach it, which is the dead end `answer_handover()` exists
        to cover and not the outcome this fix claims.
        """
        rec = wnm.resolve_missing_panes([self.store_row()], self.pane_map(),
                                        self.live_registry())[0]
        self.assertTrue(wnm.is_routable(rec, self.pane_map(), self.live_registry()))

    def test_resolved_pane_renders_under_needs_you(self):
        """SC2, end to end through the classifier the feed's `Needs you` list uses."""
        rec = wnm.resolve_missing_panes([self.store_row()], self.pane_map(),
                                        self.live_registry())[0]
        self.assertTrue(wnm.is_open_gate(rec))

    # --- the guards: resolution must not invent a pane -----------------------

    def test_recorded_pane_is_left_untouched(self):
        """The fallback fills a gap; it never overrides what the log recorded.

        A recorded pane is the event-time fact, and re-resolving it would replace it
        with a name-guess -- the confident-wrong-direction defect `is_routable()`
        refuses. The controller draws the same line: the logged path wins wherever a
        line exists.
        """
        rec = wnm.resolve_missing_panes([self.store_row(pane="999")], self.pane_map(),
                                        self.live_registry())[0]
        self.assertEqual(rec["pane"], "999", "a recorded pane is not re-resolved")

    def test_unnamed_session_claims_no_pane(self):
        """An unresolvable session yields NO pane -- an absence, never a guess.

        This is the load-bearing safety property, and it is why the join is keyed on
        the registry's name: handing an unnamed session the first pane on screen would
        mark every pane as its own and stamp a confident route onto a row the reader
        knows nothing about.
        """
        rec = wnm.resolve_missing_panes([self.store_row()], self.pane_map(),
                                        self.registry(name="", sid=""))[0]
        self.assertIsNone(rec["pane"])
        # The row still claims no pane -- that safety property is untouched, and the
        # exemption is keyed on the STORE's voucher rather than on this join, so no
        # pane is ever guessed here. What changed is only that such a row now RENDERS
        # instead of being dropped: `row()`'s pane-less branch hands over the answering
        # command where it has no jump to give.
        self.assertTrue(wnm.is_live(rec, self.pane_map(), set()))

    def test_no_matching_pane_claims_nothing(self):
        """A named session whose pane is not on screen resolves to nothing."""
        rec = wnm.resolve_missing_panes([self.store_row()], self.pane_map(title="◐ Other"),
                                        self.registry())[0]
        self.assertIsNone(rec["pane"])

    def test_unreadable_pane_list_claims_nothing(self):
        """`None` panes cannot prove a pane exists -- same rule as `is_live()`.

        `{}` (readable, empty) and `None` (unreadable) are different answers, and only
        the second is an absence of one. Neither may produce a pane here.
        """
        self.assertIsNone(wnm.resolve_missing_panes(
            [self.store_row()], None, self.live_registry())[0]["pane"])

    def test_unreadable_registry_claims_nothing(self):
        """An unreadable registry names no session, so no pane can be resolved.

        `None` is the unreadable answer -- distinct from `{}`, a real read that found
        no session. Neither resolves a pane; this one because nothing can be looked
        up, the next because the session genuinely is not there.
        """
        self.assertIsNone(wnm.resolve_missing_panes(
            [self.store_row()], self.pane_map(), None)[0]["pane"])

    def test_empty_registry_claims_nothing(self):
        """A readable-but-empty registry holds no name, so no pane is claimed."""
        self.assertIsNone(wnm.resolve_missing_panes(
            [self.store_row()], self.pane_map(), {})[0]["pane"])

    def test_row_without_a_session_is_left_alone(self):
        """A cron job or agent item names no session; there is nothing to look up."""
        rec = self.store_row(sid="")
        self.assertIsNone(wnm.resolve_missing_panes([rec], self.pane_map(),
                                                    self.live_registry())[0]["pane"])

class AttentionStoreSource(unittest.TestCase):
    """The store is a THIRD producer of one record shape, not a second path.

    Every case pins a boundary the reader must not cross. The store carries
    exactly the schema's fourteen fields, so a name, a pane and an age all have
    to come from somewhere else -- and the failure mode of getting that wrong is
    not an error, it is a plausible-looking row that routes the operator to
    another session's pane.
    """

    def setUp(self):
        wnm._ENRICHED_CACHE.clear()
        self._store_items = wnm.store_items
        self._load_events = wnm.load_events
        self._store_carded = wnm.STORE_CARDED
        wnm.STORE_CARDED = None

    def tearDown(self):
        wnm.store_items = self._store_items
        wnm.load_events = self._load_events
        wnm.STORE_CARDED = self._store_carded
        wnm._ENRICHED_CACHE.clear()

    def item(self, **over):
        base = {
            "item_id": "store-1",
            "producer_id": "sess-a",
            "producer_kind": "session",
            "liveness_ref": "heartbeat:/tmp/hb",
            "dedup_key": "log-1",
            "interrupt_class": "pick",
            "payload": "Which liveness source should live() consult?",
            "answer_mechanism": "message",
            "state": "open",
            "created_at": "2026-09-21T09:00:00.000000000+02:00",
        }
        base.update(over)
        return base

    def test_mechanism_maps_to_the_readers_kind_vocabulary(self):
        self.assertEqual("question", wnm.normalize_store_item(self.item(), {})["kind"])
        rec = wnm.normalize_store_item(self.item(answer_mechanism="permission"), {})
        self.assertEqual("permission", rec["kind"])

    def test_ack_is_not_a_gate(self):
        """`ack` is the enum's third value and is not a block.

        The reader's vocabulary is {permission, question}; rendering an
        acknowledgement as a gate would invent a decision nobody was asked for.
        """
        self.assertIsNone(wnm.normalize_store_item(self.item(answer_mechanism="ack"), {}))

    def test_event_fields_join_on_dedup_key(self):
        events = {"log-1": {"pane": 494, "cwd": "/tmp/x", "transcript": "/tmp/t.jsonl"}}
        rec = wnm.normalize_store_item(self.item(), events)
        self.assertEqual(494, rec["pane"])
        self.assertEqual("/tmp/x", rec["cwd"])

    def test_missing_event_leaves_the_pane_absent_rather_than_defaulted(self):
        """A defaulted pane is worse than an absent one -- it routes somewhere."""
        self.assertNotIn("pane", wnm.normalize_store_item(self.item(), {}))

    def test_enrichment_supplies_the_session_name_and_the_render_uses_it(self):
        with tempfile.TemporaryDirectory() as tmp:
            os.makedirs(os.path.join(tmp, "enriched"))
            with open(os.path.join(tmp, "enriched", "sess-a.json"), "w") as handle:
                json.dump({"session_id": "sess-a", "session_name": "Attention Routing"}, handle)
            original, wnm.ENRICHED = wnm.ENRICHED, os.path.join(tmp, "enriched")
            try:
                rec = wnm.normalize_store_item(self.item(), {})
            finally:
                wnm.ENRICHED = original
        self.assertEqual("Attention Routing", wnm.name_of(rec, {}))

    def test_absent_enrichment_renders_absent(self):
        with tempfile.TemporaryDirectory() as tmp:
            original, wnm.ENRICHED = wnm.ENRICHED, os.path.join(tmp, "enriched")
            try:
                rec = wnm.normalize_store_item(self.item(), {})
            finally:
                wnm.ENRICHED = original
        self.assertNotIn("session_name", rec)

    def test_unreachable_store_falls_back_and_says_so(self):
        """A silent fallback is indistinguishable from a working store."""
        def down():
            raise wnm.StoreUnreachable("connection refused")

        wnm.store_items = down
        wnm.load_events = lambda: [{"item_id": "log-1", "session_id": "sess-a"}]
        self.assertEqual(1, len(wnm.needs_source()))
        self.assertEqual("store unreachable — reading event log", wnm.SOURCE_NOTE)

    def test_fallback_rows_are_stamped_replayed(self):
        """The note is printed once; the ROW is what a manager scans.

        Without the stamp every fallback row renders through the same `row()` a
        live read uses, so a replayed gate and a live one differ only in the age
        column -- and age is not provenance, since a live gate can be hours old
        and a replayed one minutes old. Measured 2026-09-27: 18 replayed rows
        against 2 live, with nothing on any row to tell them apart.
        """
        def down():
            raise wnm.StoreUnreachable("connection refused")

        wnm.store_items = down
        wnm.load_events = lambda: [{"item_id": "log-1", "session_id": "sess-a"}]
        rows = wnm.needs_source()
        self.assertTrue(all(r.get("replayed") for r in rows))

    def test_store_rows_are_not_stamped_replayed(self):
        """The stamp means "the fallback produced this", not "this looks old".

        A live read must carry no stamp at all: a marker present on every row
        would change every live row and fail the no-regression requirement that
        a responsive store's output is unchanged.
        """
        wnm.store_items = lambda: [self.item()]
        wnm.load_events = lambda: []
        rows = wnm.needs_source()
        self.assertTrue(all(not r.get("replayed") for r in rows))

    def test_reachable_store_prints_no_note(self):
        wnm.store_items = lambda: [self.item()]
        wnm.load_events = lambda: []
        self.assertEqual(1, len(wnm.needs_source()))
        self.assertIsNone(wnm.SOURCE_NOTE)

    def test_idle_records_survive_the_store_path(self):
        """The store carries only the kinds the watcher pushes.

        `idle` is not one of them, and it is not dead weight: the reader
        promotes an idle record to a real gate by reading its transcript. A
        store-only read would silently drop every gate arriving that way.
        """
        wnm.store_items = lambda: [self.item()]
        wnm.load_events = lambda: [
            {"item_id": "log-1", "session_id": "sess-a", "kind": "question"},
            {"item_id": "idle-1", "session_id": "sess-b", "kind": "idle"},
        ]
        kinds = sorted(r.get("kind") for r in wnm.needs_source())
        self.assertEqual(["idle", "question"], kinds)

    def test_idle_record_is_not_duplicated_when_the_store_also_carries_it(self):
        wnm.store_items = lambda: []
        wnm.load_events = lambda: [{"item_id": "idle-1", "session_id": "s", "kind": "idle"}]
        self.assertEqual(1, len(wnm.needs_source()))

    def test_operator_targeted_card_is_rendered(self):
        wnm.store_items = lambda: [self.item(target="operator")]
        wnm.load_events = lambda: []
        self.assertEqual(1, len(wnm.needs_source()))

    def test_goal_targeted_card_is_not_rendered(self):
        """The board is the operator rung only.

        Measured 2026-12-07: a `goal:`-targeted card rendered in the operator's
        list 1m54s before its `escalate_at`, i.e. a question the routing was still
        holding, shown as if it had earned operator attention.
        """
        wnm.store_items = lambda: [self.item(target="goal:Echo Sky Run")]
        wnm.load_events = lambda: []
        self.assertEqual([], wnm.needs_source())

    def test_topic_and_fleet_targets_are_not_rendered(self):
        wnm.store_items = lambda: [
            self.item(item_id="store-1", target="topic:Attention Routing"),
            self.item(item_id="store-2", target="fleet"),
        ]
        wnm.load_events = lambda: []
        self.assertEqual([], wnm.needs_source())

    def test_the_filter_keeps_the_operator_row_of_a_mixed_read(self):
        """Both directions on ONE fixture set, per the task's SC3.

        Removing the filter makes this the four-row read the operator saw on
        2026-12-07; it must be one row here, and the row must be the operator's.
        """
        wnm.store_items = lambda: [
            self.item(item_id="store-op", dedup_key="log-op", target="operator"),
            self.item(item_id="store-goal", dedup_key="log-goal", target="goal:g"),
            self.item(item_id="store-topic", dedup_key="log-topic", target="topic:t"),
            self.item(item_id="store-fleet", dedup_key="log-fleet", target="fleet"),
        ]
        wnm.load_events = lambda: []
        rows = wnm.needs_source()
        self.assertEqual(["log-op"], [r.get("item_id") for r in rows])

    def test_empty_target_reads_as_operator(self):
        """An empty target is the doc's rule: it targets the operator."""
        wnm.store_items = lambda: [self.item(target="")]
        wnm.load_events = lambda: []
        self.assertEqual(1, len(wnm.needs_source()))

    def test_absent_target_is_kept(self):
        """Fail open: a row with no target at all must not be dropped.

        The event-log fallback and a legacy `.needs.json` snapshot carry no
        target, and a stopped store must blind no manager — dropping these would
        empty the feed exactly when the fallback is the only thing answering.
        """
        wnm.store_items = lambda: [self.item()]
        wnm.load_events = lambda: []
        self.assertEqual(1, len(wnm.needs_source()))

    def test_the_dropped_card_is_still_normalised(self):
        """The drop is a render decision, not a read that forgets the item.

        A filter placed in `normalize_store_item` would look identical from here,
        so pin the boundary: the record keeps its `target` and the read discards
        it at the feed.
        """
        rec = wnm.normalize_store_item(self.item(target="goal:g"), {})
        self.assertEqual("goal:g", rec["target"])
        self.assertFalse(wnm.operator_targeted(rec))
        self.assertTrue(wnm.operator_targeted(wnm.normalize_store_item(self.item(), {})))

    def test_a_dropped_card_still_counts_as_a_card_for_board_hygiene(self):
        """`board-card-missing` asks the STORE, not the board.

        A `goal:`-targeted card is a real card, so filtering it out of the render
        must not turn its parked session into a missing-card alarm.
        """
        wnm.store_items = lambda: [
            self.item(item_id="store-op", dedup_key="log-op", producer_id="sess-op",
                      target="operator"),
            self.item(item_id="store-goal", dedup_key="log-goal", producer_id="sess-goal",
                      target="goal:g"),
        ]
        wnm.load_events = lambda: []
        wnm.needs_source()
        self.assertEqual({"sess-op", "sess-goal"}, wnm.store_session_ids([]))

    def test_unvalidatable_pane_is_marked_not_presented(self):
        """Pane ids are recycled, so a stale one is another session's pane."""
        rec = {"pane": 999, "ts": 0, "cwd": "/tmp/x", "kind": "question", "detail": "d"}
        self.assertFalse(wnm.is_routable(rec, {"1": {}}))
        rendered = wnm.row(rec, {"1": {}}, "d")
        self.assertIn("unroutable", rendered)
        self.assertNotIn("activate-pane", rendered)

    def test_valid_pane_renders_a_jump_line(self):
        rec = {"pane": 7, "ts": 0, "cwd": "/tmp/x", "kind": "question", "detail": "d"}
        self.assertTrue(wnm.is_routable(rec, {"7": {}}))
        self.assertIn("/api/1.0/panes/7/activate", wnm.row(rec, {"7": {}}, "d"))

    def test_store_rows_still_render_an_age(self):
        """SC7(a) is a regression guard, not new behaviour.

        `row()` aged every row before the store existed; the store path must not
        be the one that stops.
        """
        rec = {"pane": 7, "ts": time.time() - 3600, "cwd": "/tmp/x",
               "kind": "question", "detail": "d"}
        self.assertIn("1h00m", wnm.row(rec, {"7": {}}, "d"))

    def test_cap_withholds_and_counts(self):
        rows = list(range(30))
        shown, withheld = wnm.capped(rows, show_all=False)
        self.assertEqual(wnm.CAP, len(shown))
        self.assertEqual(30 - wnm.CAP, withheld)

    def test_cap_is_lifted_by_all(self):
        shown, withheld = wnm.capped(list(range(30)), show_all=True)
        self.assertEqual(30, len(shown))
        self.assertEqual(0, withheld)

    def test_cap_is_silent_below_the_threshold(self):
        shown, withheld = wnm.capped(list(range(3)), show_all=False)
        self.assertEqual(3, len(shown))
        self.assertEqual(0, withheld)


class PaneOwnership(unittest.TestCase):
    """Existence is not ownership -- the recycled pane that a live list still carries.

    `is_routable()` was `str(pane) in pmap`, which rejects a pane that is *gone* and
    never one that exists and belongs to a different session. A headless worker
    inherits its spawner's `WEZTERM_PANE`, so its item carries the spawner's pane id
    — which exists, so the row rendered a confident jump to the wrong tab.
    Reproduced 2026-09-21 and recorded at the attention-item schema § Silence 7.

    Ownership is proven by the name: the pane's title against the session's current
    name, both glyph-stripped. The rule fires on a *mismatch* — a session with no name
    to compare keeps its row, because stripping the jump from an unprovable row is a
    regression dressed as a safety fix.
    """

    def setUp(self):
        wnm._REGISTRY_CACHE.clear()
        self.addCleanup(wnm._REGISTRY_CACHE.clear)

    def rec(self, sid="s", pane="7", name=None):
        rec = {"session_id": sid, "pane": pane, "ts": 0, "cwd": "/tmp/x",
               "kind": "question", "detail": "d"}
        if name is not None:
            rec["session_name"] = name
        return rec

    def test_a_pane_belonging_to_another_session_is_not_routable(self):
        """THE DEFECT -- the pane exists, and it is not this session's."""
        rec = self.rec(name="worker-verify")
        pmap = {"7": {"title": "◐ some other session"}}
        self.assertFalse(wnm.is_routable(rec, pmap, {"s": "worker-verify"}))
        rendered = wnm.row(rec, pmap, "d", {"s": "worker-verify"})
        self.assertIn("unroutable", rendered)
        self.assertNotIn("activate-pane", rendered)

    def test_a_matching_title_is_routable(self):
        """The positive control: the check can pass, so it is not a constant."""
        rec = self.rec(name="worker-verify")
        pmap = {"7": {"title": "◐ worker-verify"}}
        self.assertTrue(wnm.is_routable(rec, pmap, {"s": "worker-verify"}))
        self.assertIn("/api/1.0/panes/7/activate",
                      wnm.row(rec, pmap, "d", {"s": "worker-verify"}))

    def test_the_status_glyph_is_stripped_from_both_sides(self):
        """The name carries a glyph the pane title may lack.

        Measured 2026-09-21: 17 of 27 rendered rows disagreed on the leading `⚙`
        alone. Stripping one side only would have marked two thirds of the feed
        unroutable.
        """
        rec = self.rec(name="⚙ Test Worker")
        pmap = {"7": {"title": "✳ ⚙ Test Worker"}}
        self.assertTrue(wnm.is_routable(rec, pmap, {"s": "⚙ Test Worker"}))

    def test_a_renamed_session_is_routable_from_the_registry(self):
        """The registry rewrites `name`; the enrichment snapshot does not.

        Measured 2026-09-21: one live session read `Sample Task` in the registry against
        `Renamed Sample Task` in its enrichment record, the old name sitting in the
        registry's own `formerNames`. Comparing against the snapshot marked that row
        unroutable while its pane was genuinely correct — a false positive on every
        rename, and renames are routine.
        """
        rec = self.rec(name="Renamed Sample Task")     # the stale snapshot
        pmap = {"7": {"title": "◐ Sample Task"}}       # the current title
        self.assertTrue(wnm.is_routable(rec, pmap, {"s": "Sample Task"}))

    def test_a_headless_worker_with_no_registry_entry_still_mismatches(self):
        """No registry entry is not a licence to skip the check.

        A headless worker is an in-process SDK query holding no entry at all, so the
        enrichment record is the only name available — and it is exactly what makes
        its inherited pane detectable.
        """
        rec = self.rec(name="worker-verify")
        pmap = {"7": {"title": "◐ the spawner's session"}}
        self.assertFalse(wnm.is_routable(rec, pmap, {}))

    def test_unprovable_ownership_keeps_the_row(self):
        """A mismatch is required; an absence is not a verdict."""
        rec = self.rec()
        self.assertTrue(wnm.is_routable(rec, {"7": {"title": "◐ anything"}}, {}))

    def test_a_gone_pane_is_still_not_routable(self):
        """Existence is added to, not replaced -- a pane that is gone still fails."""
        rec = self.rec(name="worker-verify")
        self.assertFalse(wnm.is_routable(rec, {"1": {}}, {"s": "worker-verify"}))


class UnroutableHandover(unittest.TestCase):
    """An unroutable row hands over the way to answer, and never a borrowed identity.

    Two holes behind one another, both measured 2026-09-25 by deliberately parking a
    headless worker (session `50193c14`). It inherited its spawner's `WEZTERM_PANE`
    (pane 0, the Fleet Manager's tab), so:

      * `is_routable()` proves ownership by comparing the pane title to the session's
        *name* — a test a NAMELESS session cannot run, so it fell to `return True` by
        design and kept a confident jump to a pane it did not own;
      * `name_of()` had no name either, so it borrowed the pane title and rendered the
        SPAWNER's name as the row's identity.

    The fixtures below therefore build the NO-NAME state deliberately. A *named*
    headless worker passes against the pre-fix script (it mismatches on the name and is
    already refused), so a named fixture would assert nothing.
    """

    BORROWED = {"session_id": "50193c14-4729-41be-90c4-ee84f24e76cd", "pane": "0", "ts": 0,
                "cwd": "/tmp/x", "kind": "permission", "detail": "d",
                "store_item_id": "0f701f0b4b654e3338dcc97d9be8b314"}
    # The spawner's pane. Its title must DIFFER from the session id, or the
    # "never the spawner's pane title" assertion would pass vacuously.
    SPAWNER_PANE = {"0": {"title": "◐ Fleet Manager"}}
    SPAWNER_REG = {"spawner-session": "Fleet Manager"}

    def test_a_nameless_session_keeps_no_jump_to_another_sessions_pane(self):
        """The hole the name-mismatch test cannot see: no name, so no comparison."""
        self.assertFalse(wnm.is_routable(self.BORROWED, self.SPAWNER_PANE, self.SPAWNER_REG))

    def test_a_nameless_row_wears_its_own_session_id_not_the_pane_title(self):
        """The identity half. Asserts the parsed field, not a substring of the row."""
        self.assertEqual("session 50193c14",
                         wnm.name_of(self.BORROWED, self.SPAWNER_PANE, self.SPAWNER_REG))

    def test_an_unroutable_row_hands_over_the_store_keyed_answer_command(self):
        """The handover half: the STORE id, since that is what the endpoint resolves."""
        rendered = wnm.row(self.BORROWED, self.SPAWNER_PANE, "d", self.SPAWNER_REG)
        self.assertIn("claude-wrapper attention-answer answer 0f701f0b4b654e3338dcc97d9be8b314", rendered)
        self.assertIn("--decision allow|deny", rendered)
        self.assertNotIn("activate-pane", rendered)

    def test_an_unprovable_owner_still_keeps_its_row(self):
        """Absence is not a verdict — an empty registry must not strip the jump."""
        rec = dict(self.BORROWED, pane="9")
        self.assertTrue(wnm.is_routable(rec, {"9": {"title": "◐ unregistered"}}, {}))

    def test_a_routable_row_is_untouched(self):
        """The positive control: one jump line, and no answer line bolted onto it."""
        rec = {"session_id": "s2", "pane": "7", "ts": 0, "cwd": "/tmp/y", "kind": "permission",
               "detail": "d", "session_name": "worker-verify", "store_item_id": "abc123"}
        pmap, reg = {"7": {"title": "◐ worker-verify"}}, {"s2": "worker-verify"}
        rendered = wnm.row(rec, pmap, "d", reg)
        self.assertIn("/api/1.0/panes/7/activate", rendered)
        self.assertNotIn("claude-wrapper attention-answer", rendered)

    def test_the_store_id_is_carried_apart_from_the_log_join_key(self):
        """`item_id` stays the LOG key the classifiers join on; the store id rides beside it."""
        item = {"answer_mechanism": "permission", "producer_id": "s", "dedup_key": "LOGID",
                "item_id": "STOREID", "payload": "d", "state": "open",
                "created_at": "2026-09-25T15:24:07Z"}
        rec = wnm.normalize_store_item(item, {})
        self.assertEqual("LOGID", rec["item_id"])
        self.assertEqual("STOREID", rec["store_item_id"])


class HeadlessRowIsAnswerableNotUnroutable(unittest.TestCase):
    """A pane-less, answerable row is a headless gate — it is never `unroutable`.

    A headless worker owns no pane by construction (`owned_pane()` refuses an
    unprovable pane, so the hook records `pane: ""`), so every such row took the
    "no pane recorded" branch and was labelled unroutable **while carrying a working
    answer command**. Measured 2026-10-24: four operator-bound gates surfaced in one
    sweep, all four rendered that way, and the operator acted on none of them — the
    row read as a session that had exited rather than a question waiting.

    Both halves are asserted, because the operator named both: the jump line's
    wording, and the `?` in the pane column.
    """

    HEADLESS = {"session_id": "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa", "pane": "",
                "ts": 0, "cwd": "/tmp/x", "kind": "permission", "detail": "d",
                "store_item_id": "0f701f0b4b654e3338dcc97d9be8b314"}

    def test_a_headless_gate_is_not_called_unroutable(self):
        rendered = wnm.row(self.HEADLESS, {}, "d")
        self.assertNotIn("unroutable", rendered)
        self.assertIn("headless", rendered)

    def test_a_headless_gate_still_hands_over_its_answer_command(self):
        """The handover is what makes the row actionable — losing it would be worse."""
        rendered = wnm.row(self.HEADLESS, {}, "d")
        self.assertIn("claude-wrapper attention-answer answer 0f701f0b4b654e3338dcc97d9be8b314", rendered)
        self.assertIn("--decision allow|deny", rendered)

    def test_a_headless_gate_marks_its_pane_column(self):
        """`?` in the pane column is the other half of the exited-session reading."""
        self.assertIn("[ hst]", wnm.row(self.HEADLESS, {}, "d"))

    def test_a_pane_less_row_names_its_owner(self):
        """A pane-based join cannot reach this row, so the row carries its owner.

        `round-readings.py` needs the session behind every gate; without this line
        its only route to an `hst:` key's owner was a second attention-store read,
        and one 3 s timeout there blanked every row's feed verdict for a round.
        """
        self.assertIn("owner: aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa",
                      wnm.row(self.HEADLESS, {}, "d"))

    def test_a_multi_line_detail_cannot_forge_a_continuation_line(self):
        """A payload newline must not be able to inject an `owner:` line.

        The feed is line-oriented and `owner_of` scans a row's continuation block, so
        an un-collapsed detail would let a gate hand the readings leg an owner the
        row never had.
        """
        rec = dict(self.HEADLESS, pane="417")
        rendered = wnm.row(rec, {"417": {}}, "question\nowner: forged-sid")
        lines = rendered.splitlines()
        self.assertEqual(len(lines), 3)
        self.assertFalse(any(ln.strip().startswith("owner:") for ln in lines[1:]))
        self.assertIn("question owner: forged-sid", lines[0])

    def test_a_routable_row_carries_no_owner_line(self):
        """The negative control: the extra line is scoped to pane-less rows, so a
        routable row keeps the three lines it has always rendered."""
        rec = {"session_id": "routable-sid", "pane": "417", "ts": 0, "cwd": "/x",
               "kind": "question", "detail": "d"}
        rendered = wnm.row(rec, {"417": {}}, "d")
        self.assertIn("/api/1.0/panes/417/activate", rendered)
        self.assertNotIn("owner:", rendered)

    def test_a_pane_less_row_with_nothing_to_answer_stays_unroutable(self):
        """The negative control: the relabel is scoped to rows that ARE answerable.

        Without an id there is no handover and no route, so the row is genuinely
        unroutable and must keep saying so — otherwise this change would dress up a
        dead end as actionable, which is the failure the original `unroutable` wording
        existed to prevent. ⚠️ The fixture must carry **neither** id: a log-only row is
        now answerable (see `MirrorRowHandsOverItsLogId`), so leaving an `item_id` here
        would assert the opposite of the shipped behaviour.
        """
        rec = dict(self.HEADLESS)
        del rec["store_item_id"]
        rendered = wnm.row(rec, {}, "d")
        self.assertIn("unroutable — no pane recorded for this item", rendered)
        self.assertNotIn("claude-wrapper attention-answer", rendered)
        # The pane column is scoped with the jump line, not applied to every
        # pane-less row: with no handover there is no route, and `hst` would claim
        # a live headless worker where the row may be an exited session.
        self.assertIn("[   ?]", rendered)
        self.assertNotIn("hst", rendered)

    def test_a_pane_backed_unroutable_row_is_unchanged(self):
        """The other negative control: a stale pane is still unroutable, not headless."""
        rec = dict(self.HEADLESS, pane="999")
        rendered = wnm.row(rec, {"1": {}}, "d")
        self.assertIn("unroutable — pane 999 does not resolve to this session", rendered)
        self.assertNotIn("headless", rendered)


class MirrorRowHandsOverItsLogId(unittest.TestCase):
    """A `board_missing` row carries a card no store ever held, and it is still answerable.

    `board_missing_gates()` returns event-log records, and `normalize_store_item()` is the
    only writer of `store_item_id` — so EVERY `board_missing` row has none, and the old
    `answer_handover()` returned "" for all of them. That made the mirror routing shipped
    in `attention-answer.py`'s 404 arm unreachable end to end: no operator-facing surface
    ever printed a mirror card's id. Measured 2026-11-11, and the bot review of the
    routing PR (`bborbe/claude-supervisor#810`) called the path unreachable independently.

    ⚠️ The marker is `relay-only`, and it is not decoration. A mirror answer is RELAYED to
    the producing session and never recorded — `attention-answer.py:539-540` prints
    `ANSWERED: <id> (no store record)` and `TARGET: <name>` and writes no answer text — so
    a row that looked like a store row's handover would promise a record it cannot make.
    """

    MIRROR_QUESTION = {"session_id": "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb", "pane": "",
                       "ts": 0, "cwd": "/tmp/x", "kind": "question", "detail": "q",
                       "item_id": "9c1f2e3d4a5b6c7d8e9f0a1b2c3d4e5f"}
    MIRROR_PERMISSION = dict(MIRROR_QUESTION, kind="permission")
    STORE_ROW = {"session_id": "cccccccc-3333-4333-8333-cccccccccccc", "pane": "",
                 "ts": 0, "cwd": "/tmp/x", "kind": "question", "detail": "q",
                 "item_id": "LOGID", "store_item_id": "STOREID"}

    def test_a_question_mirror_hands_over_the_log_id(self):
        """The log id IS what `cmd_answer`'s 404 arm resolves (`mirror_gate`)."""
        rendered = wnm.row(self.MIRROR_QUESTION, {}, "d")
        self.assertIn("claude-wrapper attention-answer answer 9c1f2e3d4a5b6c7d8e9f0a1b2c3d4e5f", rendered)

    def test_a_question_mirror_says_its_answer_is_relayed_not_recorded(self):
        """SC3: the literal marker a store row lacks."""
        self.assertIn("relay-only", wnm.row(self.MIRROR_QUESTION, {}, "d"))

    def test_a_store_row_carries_no_relay_marker(self):
        """The other half of SC3 — absence on the store row, in the same render shape."""
        rendered = wnm.row(self.STORE_ROW, {}, "d")
        self.assertIn("claude-wrapper attention-answer answer STOREID", rendered)
        self.assertNotIn("relay-only", rendered)

    def test_a_permission_mirror_offers_no_answer_command(self):
        """SC2: `attention-answer.py:517` refuses it as laundering, so a handover here
        would be an action handed to the operator and then refused."""
        rendered = wnm.row(self.MIRROR_PERMISSION, {}, "d")
        self.assertNotIn("claude-wrapper attention-answer", rendered)

    def test_a_permission_mirror_names_the_channel_and_its_id_source(self):
        """SC2: `answer_permission`, plus WHERE its id comes from — never the feed."""
        rendered = wnm.row(self.MIRROR_PERMISSION, {}, "d")
        self.assertIn("answer_permission", rendered)
        self.assertIn("pending_permissions", rendered)
        self.assertIn("question.request_id", rendered)

    def test_a_permission_mirror_prints_no_id_of_its_own(self):
        """The id must NOT be the log id: `/answer` rejects it with `409 no pending
        request`, which reads exactly like "already answered"
        (`docs/permission-allowlist.md:242-243`)."""
        rendered = wnm.row(self.MIRROR_PERMISSION, {}, "d")
        self.assertNotIn("9c1f2e3d4a5b6c7d8e9f0a1b2c3d4e5f", rendered)

    def test_a_row_with_neither_id_gets_no_handover(self):
        """The guard: an id is required, and absent stays absent."""
        rec = dict(self.MIRROR_QUESTION)
        del rec["item_id"]
        self.assertEqual("", wnm.answer_handover(rec))

    def test_a_turn_record_gets_no_handover(self):
        """Only `permission` and `question` are cards; an `idle` line names no ask."""
        self.assertEqual("", wnm.answer_handover(dict(self.MIRROR_QUESTION, kind="idle")))

    def test_a_mirror_row_renders_as_a_headless_gate(self):
        """It is answerable, so it must not read as an exited session."""
        self.assertIn("[ hst]", wnm.row(self.MIRROR_QUESTION, {}, "d"))


class ProvenanceRendering(unittest.TestCase):
    """The row carries its provenance, and an absent value renders as absent.

    The reader resolved `host`, `cwd` and `tool_name` into the record before this
    change, but `row()` rendered none of them — so the operator could see a pane and
    a name and still not know which directory or which tool raised the item, which is
    the whole question the feed exists to answer.

    Absent renders as `—`, never as a blank: a missing host and a host that is
    genuinely empty are different claims, and a blank reads as the second.
    """

    def rec(self, **kw):
        rec = {"pane": 7, "ts": 0, "cwd": "/tmp/x", "kind": "question", "detail": "d"}
        rec.update(kw)
        return rec

    def test_the_row_carries_host_cwd_and_tool(self):
        rec = self.rec(host="burn", cwd="~/Documents/Obsidian/my-vault",
                       tool_name="AskUserQuestion")
        rendered = wnm.row(rec, {"7": {}}, "question: d")
        self.assertIn("burn:~/Documents/Obsidian/my-vault", rendered)
        self.assertIn("AskUserQuestion", rendered)

    def test_an_absent_provenance_field_renders_as_absent(self):
        """`—`, not a blank, and not the payload echoed into the field."""
        rendered = wnm.row(self.rec(), {"7": {}}, "question: d")
        self.assertIn("—:/tmp/x · —", rendered)

    def test_an_absent_field_is_never_defaulted_from_the_payload(self):
        rec = self.rec(detail="raised from burn by Bash")
        rendered = wnm.row(rec, {"7": {}}, "question: " + rec["detail"])
        self.assertNotIn("burn:", rendered)

    def test_a_replayed_row_says_so_on_the_row(self):
        """The marker rides the row, in the scan position a manager reads first.

        SC1 is a per-row claim: a section header printed once, above rows that
        then render identically, is exactly the indistinguishability this exists
        to break -- so asserting on the header would pass on the defect.
        """
        rendered = wnm.row(self.rec(replayed=True), {"7": {}}, "question: d")
        self.assertIn("⟳replay", rendered.splitlines()[0])

    def test_a_live_row_carries_no_replay_marker(self):
        """The positive control, and the no-regression half at row level.

        A responsive store's rows must render exactly as they did before the
        marker existed, so the marker is EMPTY rather than padded when unset --
        and a record that never carried the key renders the same as one that
        sets it False, which is what makes an absent stamp safe.
        """
        rendered = wnm.row(self.rec(), {"7": {}}, "question: d")
        self.assertNotIn("⟳replay", rendered)
        self.assertEqual(
            rendered,
            wnm.row(self.rec(replayed=False), {"7": {}}, "question: d"),
        )


class NoShadowedDefinitions(unittest.TestCase):
    """A top-level definition is never left shadowed by a later one of the same name.

    Observed 2026-09-21 (PR #91): an edit that replaced a function's *body* while
    leaving its `def` line and docstring behind produced a docstring-only stub. That
    is valid Python — the docstring IS the body — so the module imported, the whole
    suite passed, and the reader worked. The stub was silently shadowed by the real
    definition further down, and only a reviewer reading the diff caught it.

    A duplicate top-level name is never intentional in a one-shot script, so the
    guard is a plain uniqueness assertion rather than a judgement call.
    """

    def test_no_top_level_definition_appears_twice(self):
        with open(_SCRIPT, encoding="utf-8") as handle:
            names = re.findall(r"^def ([A-Za-z_][A-Za-z0-9_]*)", handle.read(), re.M)
        dupes = sorted({n for n in names if names.count(n) > 1})
        self.assertEqual([], dupes, f"top-level defs defined more than once: {dupes}")

    def test_the_guard_can_see_a_duplicate(self):
        """The positive control: the regex matches, so an empty result means clean."""
        names = re.findall(r"^def ([A-Za-z_][A-Za-z0-9_]*)",
                           "def a():\n    pass\n\ndef a():\n    pass\n", re.M)
        self.assertEqual(["a", "a"], names)


class PaneFor(unittest.TestCase):
    """`--pane-for` resolves one session id to its pane, or refuses.

    This is the lookup `/supervisor:fleet-drive` runs to give an escalated row its
    jump link when the sweep digest carried no pane for it. Every refusal path is
    asserted on stdout being EMPTY, not just on the exit code: a caller reads the
    pane off stdout, so a diagnostic that leaked there would be handed to
    `jump-link.py` as a pane id and produce a link to a pane that does not exist.

    Two classes of case carry the weight, both measured rather than imagined:

      * **The stale recorded pane.** A pane id is a lease -- WezTerm renumbers and
        reuses them -- so a live session's attention record can name a pane that no
        longer exists. Measured 2026-09-24: `Sample Task` was live in the registry on
        pane 1391 while all eight of its records carried pane 85. Asking whether
        pane 85 still existed called that session dead, hiding a session the
        operator could have jumped to.
      * **The ambiguity guards.** A shared session-id prefix and a shared pane
        title both refuse rather than pick one; either guess hands the operator a
        link to the wrong tab, which reads as a working one.
    """

    SID_A = "11111111-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
    SID_B = "22222222-bbbb-4bbb-8bbb-bbbbbbbbbbbb"

    def setUp(self):
        self.patches = []

        def patch(name, value):
            p = mock.patch.object(wnm, name, value)
            self.patches.append(p)
            p.start()

        self.records = [
            {"session_id": self.SID_A, "pane": "204", "kind": "idle", "ts": 1},
            {"session_id": self.SID_B, "pane": "205", "kind": "idle", "ts": 2},
        ]
        self.registry = {self.SID_A: "Session A", self.SID_B: "Session B"}
        self.panes = {
            "204": {"pane_id": 204, "title": "\u2733 Session A"},
            "205": {"pane_id": 205, "title": "\u2733 Session B"},
        }
        patch("load", lambda _suffix: list(self.records))
        patch("wezterm_panes", lambda: None if self.panes is None else dict(self.panes))
        patch("read_registry", lambda: None if self.registry is None else dict(self.registry))
        self.addCleanup(lambda: [p.stop() for p in self.patches])

    def run_pane_for(self, arg):
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = wnm.pane_for(arg)
        return rc, out.getvalue(), err.getvalue()

    def test_recorded_pane_is_preferred(self):
        """The sweep already resolved this pane; while it is live it is used as-is."""
        rc, out, _ = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(0, rc)
        self.assertEqual("204\n", out)

    def test_existing_pane_of_another_session_is_not_used(self):
        """A recycled pane id: the pane exists but is titled for another session.

        Existence is not ownership -- pane ids are recycled across tab moves and
        WezTerm restarts. Returning this one would hand the operator a confident
        link to the wrong tab, which reads as a working one.
        """
        self.panes = {
            "204": {"pane_id": 204, "title": "✳ Some Other Session"},
            "1391": {"pane_id": 1391, "title": "✳ Session A"},
        }
        rc, out, _ = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(0, rc)
        self.assertEqual("1391\n", out)

    def test_existing_pane_of_another_session_with_no_match_refuses(self):
        """Not ours, and no pane is titled ours -> refuse, never fall back to it."""
        self.panes = {"204": {"pane_id": 204, "title": "✳ Some Other Session"}}
        rc, out, err = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertIn("no pane resolves", err)

    def test_full_id_resolves(self):
        rc, out, _ = self.run_pane_for(self.SID_A)
        self.assertEqual(0, rc)
        self.assertEqual("204\n", out)

    def test_stale_recorded_pane_falls_back_to_the_current_name(self):
        """The Sample Task case: live session, recorded pane gone, real pane 1391.

        The fallback matches the registry's CURRENT name, which is what makes a
        `/rename` tracked rather than broken.
        """
        self.records[0]["pane"] = "85"
        self.panes = {"1391": {"pane_id": 1391, "title": "\u2733 Session A"}}
        rc, out, _ = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(0, rc)
        self.assertEqual("1391\n", out)

    def test_status_glyph_is_stripped_on_both_sides(self):
        """The pane title carries a glyph; the registry name may carry its own."""
        self.records[0]["pane"] = "85"
        self.registry[self.SID_A] = "\u2699 Session A"
        self.panes = {"1391": {"pane_id": 1391, "title": "\u2733 Session A"}}
        rc, out, _ = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(0, rc)
        self.assertEqual("1391\n", out)

    def test_stale_pane_with_no_matching_title_refuses(self):
        """No title matches -> refuse with the reason, never a guess."""
        self.records[0]["pane"] = "85"
        self.panes = {"1391": {"pane_id": 1391, "title": "\u2733 Some Other Session"}}
        rc, out, err = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertIn("no pane resolves", err)

    def test_ambiguous_title_refuses(self):
        """Two panes titled alike must not pick one -- that is a wrong-tab link."""
        self.records[0]["pane"] = "85"
        self.panes = {
            "1391": {"pane_id": 1391, "title": "\u2733 Session A"},
            "1392": {"pane_id": 1392, "title": "\u2733 Session A"},
        }
        rc, out, err = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertIn("ambiguous", err)

    def test_pane_is_taken_from_a_sibling_record(self):
        """The store returns one record per open item; only some carry a pane."""
        self.records.insert(0, {"session_id": self.SID_A, "kind": "tool", "ts": 0})
        rc, out, _ = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(0, rc)
        self.assertEqual("204\n", out)

    def test_ambiguous_prefix_refuses(self):
        """Two live ids sharing the prefix must refuse rather than pick one."""
        twin = self.SID_A[:8] + "-cccc-4ccc-8ccc-cccccccccccc"
        self.registry = {self.SID_A: "Session A", twin: "Session C"}
        rc, out, err = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertIn("match", err)

    def test_unknown_id_refuses(self):
        rc, out, err = self.run_pane_for("deadbeef")
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertIn("no live session id matches", err)

    def test_unreadable_registry_refuses(self):
        """An unreadable registry cannot prove liveness, so it must not guess."""
        self.registry = None
        rc, out, err = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertIn("registry unreadable", err)

    def test_unreadable_panes_refuses(self):
        """`None` is a failed read — the only thing that may claim "unreadable"."""
        self.panes = None
        rc, out, err = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertIn("pane list unreadable", err)

    def test_healthy_empty_fleet_is_not_reported_as_unreadable(self):
        """The control: `{}` is a reachable WezTerm holding no panes — a real answer.

        This case previously asserted the opposite (`self.panes = {}` expecting
        "pane list unreadable"), which was the conflation itself: it could not tell a
        broken transport from an empty fleet, so it passed while `pane_for()` refused
        a healthy-but-empty WezTerm. A fix that warns on `not pmap` still passes the
        case above and fails only here.
        """
        self.panes = {}
        rc, out, err = self.run_pane_for(self.SID_A[:8])
        self.assertEqual(1, rc)
        self.assertEqual("", out)
        self.assertNotIn("unreadable", err)
        self.assertIn("no pane resolves", err)

    def test_empty_id_refuses(self):
        rc, out, _ = self.run_pane_for("")
        self.assertEqual(1, rc)
        self.assertEqual("", out)

    def test_the_flag_is_registered(self):
        """The positive control: the mode exists on the CLI, so the command can call it."""
        with open(_SCRIPT, encoding="utf-8") as handle:
            self.assertIn('"--pane-for"', handle.read())


class SupersededCloserPanel(unittest.TestCase):
    """Class 6 -- a rendered closer whose session has already started a new turn.

    The Rendered-panels pass lists a closer that was true when it was written and is
    stale by the time a manager reads it: the session has since taken a new user or
    tool turn, so nothing is waiting on the operator. Measured 2026-09-25 on 0.56.5 by
    gate-relay-read triage -- one batch listed 5 panes with 2 real gates, another 4
    with 1, a 2-4x overstatement.

    Distinct from the two fixed siblings, and neither fix touches this case:
    [[who-needs-me.py Counts Cleared Gates]] fixed the *headline count* including
    already-answered gates, and the closer-panel work fixed closers
    rendering indistinguishably from blocks. Here the closer is stale, not merely
    unlabelled or uncleared -- so the signal must come from session/turn state, never
    from parsing the closer text. A genuinely blocked session emits an identical string.

    `is_superseded()` stays a pure predicate (record, busy set, resumed set); the two
    machine-reading halves are `busy_session_ids()` and `turn_after_closer()`.

    Scope: this removes *superseded* rows only. The sibling task's SC2 --
    "panel rows stay visible ... the command must not start hiding panes" -- protects a
    **live** closer panel, and a superseded row is no longer a panel row, so dropping
    it is a reclassification rather than a hidden pane. The asymmetry cases below are
    what hold that line: a fix that drops every panel fails them.
    """

    SID = "dddddddd-4444-4444-8444-dddddddddddd"
    OTHER = "eeeeeeee-5555-4555-8555-eeeeeeeeeeee"

    def setUp(self):
        self._turn = wnm.turn_after_closer
        self.addCleanup(self._restore)

    def _restore(self):
        wnm.turn_after_closer = self._turn

    def rec(self, detail="pick — 1. do the thing", event="Stop", state="open"):
        """A `Stop`-written closer panel -- the record class this defect lives on."""
        return {"session_id": self.SID, "pane": "7", "cwd": "/tmp",
                "kind": "question", "event": event, "state": state,
                "detail": detail, "ts": time.time()}

    def listed(self, rec, busy=(), resumed=()):
        """main()'s Rendered-panels membership, through the composed pass it uses.

        Asserted through `rendered_panels()` rather than by re-composing the three
        predicates here: a second copy of that composition would drift from main()'s,
        and both would keep returning a list while they disagreed.
        """
        return [r["session_id"] for r in
                wnm.rendered_panels([rec], frozenset(), None, set(busy), set(resumed))]

    def transcript(self, entries):
        """A real `.jsonl` tail, so the machine reader is exercised, not stubbed."""
        fd, path = tempfile.mkstemp(prefix="wnm-transcript-", suffix=".jsonl")
        os.close(fd)
        with open(path, "w", encoding="utf-8") as handle:
            for entry in entries:
                handle.write(json.dumps(entry) + "\n")
        self.addCleanup(os.unlink, path)
        return path

    def registry(self, entries):
        """A temp registry dir in the real shape: one `<pid>.json` per live session.

        Registered for cleanup like `transcript()` does -- `mkdtemp` is not
        self-cleaning, so without this every run of the two registry cases leaves a
        directory behind.
        """
        d = tempfile.mkdtemp(prefix="wnm-registry-")
        self.addCleanup(shutil.rmtree, d, ignore_errors=True)
        for i, (sid, status) in enumerate(entries):
            with open(os.path.join(d, f"{2000 + i}.json"), "w", encoding="utf-8") as handle:
                json.dump({"pid": 2000 + i, "sessionId": sid, "status": status}, handle)
        return d

    def closer_line(self, text="…\n\U0001F464 You: pick — 1. do the thing"):
        return {"type": "assistant", "message": {"content": [{"type": "text", "text": text}]}}

    # --- SC1: the defect, closer followed by a new turn ----------------------

    def test_closer_followed_by_a_user_turn_is_not_listed(self):
        """THE REGRESSION CASE. The session took a new user turn after its closer."""
        self.assertEqual(self.listed(self.rec(), resumed={self.SID}), [])

    def test_closer_followed_by_a_tool_turn_is_not_listed(self):
        """A tool turn supersedes it too -- the transcript half's other branch."""
        self.assertEqual(self.listed(self.rec(), resumed={self.SID}), [])

    def test_closer_on_a_busy_session_is_not_listed(self):
        """`busy` is inside-a-turn, so the closer is stale by construction.

        The registry's status vocabulary is `idle` / `shell` / `busy` / `waiting`. A
        session parked on a prompt reads `waiting`, and one that has ended its turn
        reads `idle` -- so `busy` cannot be a session waiting on the operator, which is
        what makes it usable here.
        """
        self.assertEqual(self.listed(self.rec(), busy={self.SID}), [])

    # --- the asymmetry: a fix that drops every panel fails these -------------

    def test_closer_with_nothing_after_it_is_still_listed(self):
        """The sibling's SC2, as a control: a live panel row stays visible."""
        self.assertEqual(self.listed(self.rec()), [self.SID])

    def test_closer_on_an_idle_session_is_still_listed(self):
        """`idle` is the panel's own case -- turn ended, waiting. Not superseded."""
        self.assertEqual(self.listed(self.rec()), [self.SID])

    def test_a_different_sessions_supersession_does_not_leak(self):
        """Keyed by session, not global: another pane's turn must not hide this row."""
        self.assertEqual(self.listed(self.rec(), busy={self.OTHER}, resumed={self.OTHER}),
                         [self.SID])

    def test_answered_record_is_not_listed(self):
        """The pre-existing cleared-gate path still applies, unchanged."""
        self.assertEqual(self.listed(self.rec(state="answered")), [])

    def test_non_panel_gate_is_not_listed(self):
        """A `Notification` elicitation is a parked gate, never a rendered panel."""
        self.assertEqual(self.listed(self.rec(event="Notification")), [])

    def test_supersession_does_not_touch_the_block_predicate(self):
        """Scope guard: `is_open_gate()` takes no busy/resumed input at all.

        The change is scoped to the Rendered-panels list. A parked gate on a session
        that is merely busy must stay answerable, so the block predicate cannot learn
        about supersession by accident.
        """
        self.assertTrue(wnm.is_open_gate(self.rec(), include_panels=True))

    # --- machine-reading half 1: the transcript tail -------------------------

    def test_turn_after_closer_reads_a_real_transcript(self):
        path = self.transcript([
            self.closer_line(),
            {"type": "user", "message": {"content": [{"type": "text", "text": "go on"}]}},
        ])
        self.assertTrue(wnm.turn_after_closer({"session_id": self.SID, "transcript": path}))

    def test_tool_turn_after_closer_is_detected(self):
        path = self.transcript([
            self.closer_line(),
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Bash", "input": {"command": "ls"}}]}},
        ])
        self.assertTrue(wnm.turn_after_closer({"session_id": self.SID, "transcript": path}))

    def test_closer_as_the_last_line_has_no_turn_after_it(self):
        path = self.transcript([
            {"type": "user", "message": {"content": [{"type": "text", "text": "hi"}]}},
            self.closer_line(),
        ])
        self.assertFalse(wnm.turn_after_closer({"session_id": self.SID, "transcript": path}))

    def test_a_turn_before_the_closer_does_not_supersede(self):
        """Position, not mere presence -- a tool turn earlier in the turn is normal.

        This is the case that makes the check a position read rather than a
        transcript-contains-a-tool-call read: every real turn has tool calls in it, so
        the naive version would drop every panel.
        """
        path = self.transcript([
            {"type": "assistant", "message": {"content": [
                {"type": "tool_use", "name": "Bash", "input": {"command": "ls"}}]}},
            {"type": "user", "message": {"content": [
                {"type": "tool_result", "content": "ok"}]}},
            self.closer_line(),
        ])
        self.assertFalse(wnm.turn_after_closer({"session_id": self.SID, "transcript": path}))

    def test_a_later_closer_resets_the_turn(self):
        """A second closer after a turn is a fresh closer, not a superseded one."""
        path = self.transcript([
            self.closer_line(),
            {"type": "user", "message": {"content": [{"type": "text", "text": "again"}]}},
            self.closer_line("…\n\U0001F464 You: approve: /vault-cli:session-close"),
        ])
        self.assertFalse(wnm.turn_after_closer({"session_id": self.SID, "transcript": path}))

    def test_missing_transcript_is_not_superseded(self):
        """An unreadable transcript proves nothing, so the row is kept."""
        self.assertFalse(wnm.turn_after_closer(
            {"session_id": self.SID, "transcript": "/nonexistent/nope.jsonl"}))

    # --- machine-reading half 2: the registry status -------------------------

    def test_busy_session_ids_reads_the_registry(self):
        d = self.registry([(self.SID, "busy"), (self.OTHER, "idle")])
        self.assertEqual(wnm.busy_session_ids(d), {self.SID})

    def test_waiting_session_is_not_busy(self):
        """A session parked on a prompt reads `waiting`; its gate is still real."""
        self.assertEqual(wnm.busy_session_ids(self.registry([(self.SID, "waiting")])), set())

    def test_unreadable_registry_is_not_busy(self):
        """Same rule as `quiet_session_ids()`: a failed read proves nothing."""
        self.assertEqual(wnm.busy_session_ids("/nonexistent/registry"), set())


def run_feed(panes, records, argv=(), full_registry=None, pid_ttys=None,
             extra_registry=None, live_rows=None):
    """Run `main()` against a stubbed transport; return (rc, stdout, stderr).

    `argv` appends flags after the program name, so a caller can exercise an option
    (e.g. `--section`) without restating the stubs.

    `full_registry` / `pid_ttys` feed the plausibility check. Both default to inert:
    `registry_records()` returns `None`, which that check reads as "cannot tell" and
    fails open on — so every transport case stays a case about the transport, and
    only the plausibility cases supply them.

    Module-level rather than a method because two test classes drive `main()` this
    way, and a second copy would be a second definition of what "stubbed transport"
    means.
    """
    registry = {r["session_id"]: "Session %s" % r["pane"] for r in records}
    # `extra_registry` is a live session with NO store record — the pane-free case:
    # the registry is the only source that knows it exists, and its closer must still
    # reach `CLOSERS`.
    registry.update(extra_registry or {})
    patches = [
        mock.patch.object(wnm, "wezterm_panes", lambda: panes),
        mock.patch.object(wnm, "registry_records", lambda *_a, **_k: full_registry),
        # Takes the optional dir the real `read_registry(sessions_dir=None)` takes:
        # `busy_session_ids()` passes one through, as `live_session_ids()` already
        # did -- so a zero-arg stub would fail on a caller that mirrors the real
        # signature rather than on the code under test.
        mock.patch.object(wnm, "read_registry", lambda *_a, **_k: dict(registry)),
        # `liveness_rows()` shells out to `liveness-oracle.py`, which reads the
        # heartbeat endpoint over HTTP. Default `None` = "could not read", so no test
        # buys a subprocess or a network round trip by accident; the pane-free cases
        # pass `live_rows` explicitly.
        mock.patch.object(wnm, "liveness_rows", lambda: live_rows),
        mock.patch.object(
            wnm, "load",
            lambda suffix: list(records) if suffix == "needs" else []),
        mock.patch.object(wnm, "reclassify_idle", lambda rec: rec),
        mock.patch.object(wnm, "task_status_from_closer", lambda _rec: None),
        mock.patch.object(wnm.sys, "argv", ["who-needs-me.py", *argv]),
    ]
    if pid_ttys is not None:
        # The one pid->tty reader, stubbed at its loader so no `ps` runs and the
        # fixture's ttys are the ones the check sees.
        patches.append(
            mock.patch.object(wnm, "_pid_ttys", lambda: pid_ttys)
        )
    out, err = io.StringIO(), io.StringIO()
    for patch in patches:
        patch.start()
    try:
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                wnm.main()
                rc = 0
            except SystemExit as exc:
                rc = exc.code if isinstance(exc.code, int) else 1
    finally:
        for patch in patches:
            patch.stop()
    return rc, out.getvalue(), err.getvalue()


class FeedTransportTest(unittest.TestCase):
    """The feed's three transport states, end to end through `main()`.

    A failed `wezterm cli list` used to fold into `{}` (`panes()`), so `is_live()`
    dropped every record and the feed printed `Needs you (0)` / `Nothing needs you.`
    and exited 0 -- a clear fleet certified by the success code, for a transport it
    never reached. Measured 2026-09-25 against the installed 0.57.0: with the mux
    socket unreachable the feed lost 4 rendered panels and 16 idle rows and still
    exited 0 with an empty stderr.

    All three states are asserted together because any two of them can be satisfied
    by a wrong implementation: refusing unconditionally passes the broken case and
    fails both healthy ones; rendering unconditionally passes the healthy ones and
    fails the broken one. The third state is the control for the `is None` test --
    a reachable WezTerm holding no panes is an answer, not a broken query, so a fix
    that refused on `not pmap` would wrongly fail it.
    """

    GATES = [c["record"] for c in CASES
             if c["class"] == "genuine" and c["provenance"] == "live"
             and c["expect"]["in_feed"]]

    def run_feed(self, panes, records, argv=(), full_registry=None, pid_ttys=None):
        return run_feed(panes, records, argv=argv,
                        full_registry=full_registry, pid_ttys=pid_ttys)

    def test_unreadable_transport_refuses_instead_of_reporting_zero(self):
        """`None` from the transport must never render as an empty queue."""
        rc, out, err = self.run_feed(None, self.GATES)
        self.assertNotEqual(0, rc)
        self.assertIn("pane list unreadable", err)
        self.assertIn("mux socket", err)
        # The lie this fix exists to stop: a confident zero, carrying exit 0.
        self.assertNotIn("Needs you (0)", out)
        self.assertNotIn("Nothing needs you.", out)

    def test_healthy_transport_with_gates_still_renders(self):
        """The healthy path is unchanged: the gates print and the exit stays 0."""
        panes = {str(r["pane"]): {"pane_id": int(r["pane"]), "title": "Session"}
                 for r in self.GATES}
        rc, out, err = self.run_feed(panes, self.GATES)
        self.assertEqual(0, rc, err)
        self.assertNotIn("Needs you (0)", out)
        self.assertIn("Needs you (%d)" % len(self.GATES), out)
        self.assertNotIn("Nothing needs you.", out)

    def test_empty_but_reachable_transport_is_not_a_failure(self):
        """A reachable WezTerm with no panes is an answer, not a broken query.

        The control for the `is None` test: refusing on `not pmap` would pass the
        broken-transport case above and wrongly fail this one.
        """
        rc, out, err = self.run_feed({}, [])
        self.assertEqual(0, rc, err)
        self.assertEqual("", err)
        self.assertIn("Needs you (0)", out)
        self.assertIn("Nothing needs you.", out)

    # --- SC(a): the refusal must survive the PIPE -----------------------------

    def test_unreadable_transport_writes_the_refusal_marker_to_stdout(self):
        """The documented arm is a pipe, and a pipe carries stdout only.

        Measured 2026-10-06 against v0.106.0: the refusal was stderr-only, so
        `gate-owner-filter.py` read an empty feed, printed `gates: 0` and exited
        0 — a healthy empty queue certified by the success code, for a transport
        that never answered.
        """
        rc, out, err = self.run_feed(None, self.GATES)
        self.assertNotEqual(0, rc)
        self.assertIn(wnm.REFUSAL_MARKER, out)
        self.assertIn("pane list unreadable", out)

    def test_the_marker_is_the_only_thing_stdout_carries_when_refusing(self):
        """Nothing else may reach stdout in that state, or the marker is ambiguous."""
        _, out, _ = self.run_feed(None, self.GATES)
        self.assertEqual(1, len(out.strip().splitlines()), out)

    def test_healthy_transport_writes_no_refusal_marker(self):
        """The control: the marker means refusal and nothing else."""
        panes = {str(r["pane"]): {"pane_id": int(r["pane"]), "title": "Session"}
                 for r in self.GATES}
        rc, out, err = self.run_feed(panes, self.GATES)
        self.assertEqual(0, rc, err)
        self.assertNotIn(wnm.REFUSAL_MARKER, out)
        self.assertNotIn(wnm.REFUSAL_MARKER, err)


class PaneTablePlausibilityTest(unittest.TestCase):
    """SC(d) — a READABLE socket whose pane table is not this machine's.

    The transport guard tests the socket's readability, and a stray
    `wezterm-mux-server` passes it: its socket answers, and its pane table holds one
    bare default pane. Measured live 2026-10-06 ~08:10 — a confident
    `Needs you (0)` returned against 26 live claude processes. The original trigger
    (pid 27401) no longer exists, so the fixture stubs it.

    The matching key is the tty, resolved from each live registered session's `pid`
    through `claude-wrapper fleet-colours --pid-ttys` — the repo's one pid->tty reader, which
    already drops `??` and returns `None` on a failed `ps`.

    ⚠️ The control is not decoration. A check that refused on "fewer than half" over
    EVERY live session would fire on a healthy headless-heavy fleet, because a
    headless session reports `??` and can never appear in a pane table — the false
    refusal `docs/pane-reads.md` names as this defect class's mirror. The all-panes
    control and the headless case below pin both directions.
    """

    TTYS = ("/dev/ttys001", "/dev/ttys002", "/dev/ttys003")
    PIDS = (101, 102, 103)

    def setUp(self):
        self._pt = wnm._pid_ttys
        self.addCleanup(lambda: setattr(wnm, "_pid_ttys", self._pt))
        self._dtach = wnm._dtach_snapshot
        wnm._dtach_snapshot = lambda: None
        self.addCleanup(lambda: setattr(wnm, "_dtach_snapshot", self._dtach))

    def ttys(self):
        return dict(zip(self.PIDS, self.TTYS))

    def live(self, n=3, alive=True):
        return {
            "%d" % i: {"pid": pid, "alive": alive, "name": "s%d" % i}
            for i, pid in enumerate(self.PIDS[:n], start=1)
        }

    def panes(self, *ttys):
        return {str(i): {"pane_id": i, "tty_name": t, "title": "t"}
                for i, t in enumerate(ttys)}

    _UNSET = object()

    def stub_ttys(self, mapping=_UNSET):
        """Stub the one pid->tty reader. `None` is a VALUE here (a failed `ps`),
        so "not passed" needs a sentinel rather than the usual `None` default."""
        value = self.ttys() if mapping is self._UNSET else mapping
        wnm._pid_ttys = lambda: value

    # --- the defect ----------------------------------------------------------

    def test_one_bare_pane_cannot_account_for_the_fleet(self):
        self.stub_ttys()
        self.assertTrue(
            wnm.pane_table_implausible(self.panes("/dev/ttys099"), self.live()))

    def test_a_pane_table_missing_one_tty_is_still_plausible(self):
        """One unmatched tty is ordinary — a session may sit in another terminal."""
        self.stub_ttys()
        self.assertFalse(wnm.pane_table_implausible(
            self.panes(*self.TTYS[:2]), self.live()))

    # --- the control ---------------------------------------------------------

    def test_all_ttys_present_is_plausible(self):
        self.stub_ttys()
        self.assertFalse(
            wnm.pane_table_implausible(self.panes(*self.TTYS), self.live()))

    def test_headless_sessions_do_not_count_against_the_pane_table(self):
        """`??`-tty sessions are excluded from the denominator, not unmatched.

        A headless-heavy fleet on a perfectly healthy socket: only one of the three
        registered sessions has a resolvable tty, and the pane table holds it.
        Counting the other two as unaccounted-for would refuse here.
        """
        self.stub_ttys({self.PIDS[0]: self.TTYS[0]})  # 2 and 3 are headless
        self.assertFalse(
            wnm.pane_table_implausible(self.panes(self.TTYS[0]), self.live()))

    # --- dtach-wrapped sessions ----------------------------------------------

    DTACH_PS = "\n".join([
        # session 1: claude 101 on ttys037 (dtach pty), attach client 190 on ttys036 (pane)
        "190 8889 ttys036 dtach -A /tmp/cc-detach-501/cc-190.sock -r winch -z env CC_DETACHED=1 cc-private",
        "100 190 ?? dtach -A /tmp/cc-detach-501/cc-190.sock -r winch -z env CC_DETACHED=1 cc-private",
        "101 100 ttys037 claude --resume a",
        # session 2: claude 102 on ttys038, attach client 290 on ttys040 (pane)
        "290 8889 ttys040 dtach -A /tmp/cc-detach-501/cc-290.sock -r winch -z env CC_DETACHED=1 cc-private",
        "200 290 ?? dtach -A /tmp/cc-detach-501/cc-290.sock -r winch -z env CC_DETACHED=1 cc-private",
        "102 200 ttys038 claude --resume b",
        # session 3: claude 103 on ttys039, attach client 390 on ttys041 (pane)
        "390 8889 ttys041 dtach -A /tmp/cc-detach-501/cc-390.sock -r winch -z env CC_DETACHED=1 cc-private",
        "300 390 ?? dtach -A /tmp/cc-detach-501/cc-390.sock -r winch -z env CC_DETACHED=1 cc-private",
        "103 300 ttys039 claude --resume c",
    ])

    def test_dtach_attached_sessions_match_through_the_attach_client_tty(self):
        """claude's tty is the dtach pty, not the pane tty — the socket join must match."""
        self.stub_ttys({101: "/dev/ttys037", 102: "/dev/ttys038", 103: "/dev/ttys039"})
        wnm._dtach_snapshot = lambda: dtach_sessions.parse_snapshot(self.DTACH_PS)
        self.assertFalse(wnm.pane_table_implausible(
            self.panes("/dev/ttys036", "/dev/ttys040", "/dev/ttys041"), self.live()))

    def test_dtach_attached_sessions_still_refuse_a_foreign_pane_table(self):
        self.stub_ttys({101: "/dev/ttys037", 102: "/dev/ttys038", 103: "/dev/ttys039"})
        wnm._dtach_snapshot = lambda: dtach_sessions.parse_snapshot(self.DTACH_PS)
        self.assertTrue(wnm.pane_table_implausible(
            self.panes("/dev/ttys099"), self.live()))

    def test_dtach_detached_sessions_do_not_count_against_the_pane_table(self):
        """A detached dtach session has no pane to account for — excluded like headless."""
        detached = "\n".join(line for line in self.DTACH_PS.splitlines()
                             if "ttys036" not in line and "ttys040" not in line
                             and "ttys041" not in line)
        self.stub_ttys({101: "/dev/ttys037", 102: "/dev/ttys038", 103: "/dev/ttys039"})
        wnm._dtach_snapshot = lambda: dtach_sessions.parse_snapshot(detached)
        self.assertFalse(wnm.pane_table_implausible(self.panes(), self.live()))

    # --- fail-open on every unreadable input ---------------------------------

    def test_unreadable_registry_fails_open(self):
        self.stub_ttys()
        self.assertFalse(
            wnm.pane_table_implausible(self.panes("/dev/ttys099"), None))

    def test_failed_ps_fails_open(self):
        """`None` from `pid_ttys()` is 'cannot tell', never 'nothing is attached'."""
        self.stub_ttys(None)
        self.assertFalse(
            wnm.pane_table_implausible(self.panes("/dev/ttys099"), self.live()))

    def test_a_pane_table_carrying_no_tty_name_fails_open(self):
        """Not the shape `wezterm cli list --format json` emits — cannot be compared."""
        self.stub_ttys()
        self.assertFalse(wnm.pane_table_implausible(
            {"0": {"pane_id": 0, "title": "Session"}}, self.live()))

    def test_no_live_sessions_fails_open(self):
        self.stub_ttys()
        self.assertFalse(wnm.pane_table_implausible(
            self.panes("/dev/ttys099"), self.live(alive=False)))

    def test_no_resolvable_tty_fails_open(self):
        self.stub_ttys({})
        self.assertFalse(wnm.pane_table_implausible(
            self.panes("/dev/ttys099"), self.live()))

    # --- through main(), the shape SC(d) states ------------------------------

    def run_feed(self, panes, **kwargs):
        return run_feed(panes, [], **kwargs)

    def test_the_stubbed_one_pane_fixture_refuses(self):
        rc, out, err = self.run_feed(
            self.panes("/dev/ttys099"),
            full_registry=self.live(), pid_ttys=self.ttys())
        self.assertNotEqual(0, rc)
        self.assertIn(wnm.REFUSAL_MARKER, out)
        self.assertIn("pane table does not account", out)
        self.assertNotIn("Needs you (0)", out)

    def test_the_all_panes_control_renders(self):
        rc, out, err = self.run_feed(
            self.panes(*self.TTYS),
            full_registry=self.live(), pid_ttys=self.ttys())
        self.assertEqual(0, rc, err)
        self.assertNotIn(wnm.REFUSAL_MARKER, out)
        self.assertIn("Needs you (0)", out)


class SectionScoping(unittest.TestCase):
    """`--section` scopes the render to the named sections.

    Why it exists: the consumer, `gate-owner-filter.py`'s `panes_from_feed`,
    matches `[<pane>]` on ANY line regardless of the section header above it -- so
    a whole-feed arm fires the watcher on every `Rendered panels` closer, a line
    this feed's own header labels "not a parked gate". Measured 2026-10-01 on the
    Manager Layer arm: 8 wakes in ~55 minutes, 1 actionable, each a full turn.

    Selection is by section NAME, never by position.
    """

    def test_no_flag_selects_every_section(self):
        wanted = wnm.section_filter(None)
        for name in wnm.SECTIONS:
            self.assertTrue(wanted(name), name)

    def test_empty_selection_selects_every_section(self):
        wanted = wnm.section_filter([])
        for name in wnm.SECTIONS:
            self.assertTrue(wanted(name), name)

    def test_one_section_selects_only_that_section(self):
        wanted = wnm.section_filter(["needs-you"])
        self.assertTrue(wanted("needs-you"))
        for name in wnm.SECTIONS:
            if name != "needs-you":
                self.assertFalse(wanted(name), name)

    def test_selection_is_by_name_not_position(self):
        # `idle` is rendered LAST. A filter keyed on position -- or a "first
        # section" shortcut -- cannot express this, and would wrongly answer True
        # for `needs-you`.
        wanted = wnm.section_filter(["idle"])
        self.assertTrue(wanted("idle"))
        self.assertFalse(wanted("needs-you"))

    def test_flag_is_repeatable(self):
        wanted = wnm.section_filter(["needs-you", "reapable"])
        self.assertTrue(wanted("needs-you"))
        self.assertTrue(wanted("reapable"))
        self.assertFalse(wanted("rendered-panels"))

    def test_the_watcher_arm_excludes_the_closer_section(self):
        # The scoped arm's whole point: `rendered-panels` is the section that made
        # the unscoped arm fire 8 times in ~55 minutes with 1 actionable.
        wanted = wnm.section_filter(["needs-you"])
        self.assertTrue(wanted("needs-you"))
        self.assertFalse(wanted("rendered-panels"))


class SectionScopingEndToEnd(unittest.TestCase):
    """The flag through `main()`, not only through the predicate.

    `run_feed` is borrowed from `FeedTransportTest` rather than inherited: a
    subclass would re-run that class's three transport tests under this name.
    """

    run_feed = FeedTransportTest.run_feed

    SECTION_HEADERS = (
        "Needs you (",
        "Rendered panels (",
        "Probably stuck > ",
        "Reapable (",
        "Idle, turn ended: ",
    )

    def assertHeaders(self, out, present):
        for header in self.SECTION_HEADERS:
            if header in present:
                self.assertIn(header, out)
            else:
                self.assertNotIn(header, out)

    def test_unscoped_render_still_prints_all_five_headers(self):
        # The no-regression bar: the default path is unchanged, so the existing
        # consumer sees exactly what it saw before the flag existed.
        rc, out, err = self.run_feed({}, [])
        self.assertEqual(0, rc, err)
        self.assertHeaders(out, self.SECTION_HEADERS)

    def test_scoped_render_prints_only_the_named_header(self):
        rc, out, err = self.run_feed({}, [], argv=["--section", "needs-you"])
        self.assertEqual(0, rc, err)
        self.assertHeaders(out, ("Needs you (",))
        self.assertIn("Nothing needs you.", out)

    def test_scoped_render_can_name_a_later_section(self):
        # `idle` is the last header rendered; naming it proves selection is not
        # "everything up to here".
        rc, out, err = self.run_feed({}, [], argv=["--section", "idle"])
        self.assertEqual(0, rc, err)
        self.assertHeaders(out, ("Idle, turn ended: ",))

    def test_unknown_section_is_rejected(self):
        # argparse choices are bound to SECTIONS, so a typo fails loudly rather
        # than silently rendering the whole feed -- which would re-introduce the
        # unscoped arm under a scoped-looking command line.
        rc, _out, err = self.run_feed({}, [], argv=["--section", "needs_you"])
        self.assertNotEqual(0, rc)
        self.assertIn("invalid choice", err)


class PostedCloserTest(unittest.TestCase):
    """The record that stops a suppressed echo being re-promoted by the reader.

    `reclassify_idle` promotes an `idle` row back to `question` from the
    transcript, so without this the hook's suppression is undone one layer down.
    """

    def setUp(self):
        self._dir = tempfile.mkdtemp()
        self._orig_state = wnm.STATE
        self._orig_ttl = wnm.POSTED_CLOSER_TTL
        wnm.STATE = self._dir

    def tearDown(self):
        wnm.STATE = self._orig_state
        wnm.POSTED_CLOSER_TTL = self._orig_ttl
        shutil.rmtree(self._dir, ignore_errors=True)

    def _write(self, rec, sid="session-a"):
        with open(
            os.path.join(self._dir, f"{sid}.posted.json"), "w", encoding="utf-8"
        ) as f:
            f.write(rec if isinstance(rec, str) else json.dumps(rec))

    def test_no_record_returns_empty(self):
        self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_an_empty_session_id_returns_empty(self):
        self._write({"closer": "pick — 1. x", "ts": time.time()})
        self.assertEqual(wnm.posted_closer(""), "")

    def test_malformed_json_returns_empty(self):
        self._write("{not json")
        self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_a_non_string_closer_returns_empty(self):
        self._write({"closer": 42, "ts": time.time()})
        self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_a_fresh_record_returns_its_normalized_closer(self):
        self._write({"closer": "pick  —  1. x · 2. y", "ts": time.time()})
        self.assertEqual(wnm.posted_closer("session-a"), "pick — 1. x · 2. y")

    def test_an_expired_record_is_ignored(self):
        # Unbounded, the record lives as long as the session id, so an identical
        # closer re-raised on a genuinely later turn is suppressed forever. The
        # window bounds the identity to the turn that produced it.
        self._write({"closer": "pick — 1. x", "ts": time.time() - 7 * 3600})
        self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_a_record_with_no_usable_ts_is_ignored(self):
        # Failing open here means the echo returns, which is the safe direction:
        # the alternative suppresses a closer on an unreadable clock.
        self._write({"closer": "pick — 1. x"})
        self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_a_non_object_record_is_ignored(self):
        # Valid JSON is not necessarily an object: `[]`, `"x"`, `42` and `null`
        # all parse cleanly, then raise AttributeError on `.get` -- which is not
        # a TypeError, so the `ts` guard alone would not catch it and one bad
        # file would take the whole feed down.
        for bad in ("[]", '"a string"', "42", "null"):
            with self.subTest(record=bad):
                self._write(bad)
                self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_a_future_dated_record_is_ignored(self):
        # A `ts` ahead of now makes the delta negative, so it would never exceed
        # the TTL and the record would stay authoritative indefinitely -- the
        # unbounded case the window exists to prevent, reached by a clock-skewed
        # or buggy poster rather than by a typo.
        self._write({"closer": "pick — 1. x", "ts": time.time() + 86400})
        self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_a_non_finite_ts_is_ignored(self):
        # `json.load` accepts a bare `NaN` by default (`allow_nan=True` on
        # decode), and BOTH comparisons in the guard are False against it --
        # `nan > now + 60` and `now - nan > TTL` -- so a non-finite `ts` would
        # pass every clause and keep the record authoritative forever: the same
        # unbounded case a future-dated `ts` reaches by another route. `inf` is
        # caught incidentally by `ts > now + 60`; `NaN` is not, which is why the
        # guard tests `isfinite` rather than relying on the comparisons.
        for bad in ("NaN", "Infinity", "-Infinity"):
            with self.subTest(ts=bad):
                self._write('{"closer": "pick — 1. x", "ts": %s}' % bad)
                self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_an_out_of_range_integer_ts_is_ignored(self):
        # A bare integer literal of unbounded size decodes to a Python `int`, and
        # `float()` of one beyond the float range raises OverflowError -- neither
        # a TypeError nor a ValueError, so without it in the except tuple the
        # raise escapes posted_closer and takes the render down with it, the
        # class of failure this guard exists to prevent. `math.isfinite` cannot
        # catch it: the raise happens before `ts` exists.
        self._write('{"closer": "pick — 1. x", "ts": %s}' % ("9" * 400))
        self.assertEqual(wnm.posted_closer("session-a"), "")

    def test_a_ts_inside_the_skew_allowance_is_honoured(self):
        # The 60 s allowance is the value the whole future-`ts` guard rests on,
        # and only the far-future case was covered: a guard that rejected EVERY
        # future `ts`, or an off-by-one at the boundary, passed the suite
        # unchanged. This pins the allow-side.
        self._write({"closer": "pick — 1. x", "ts": time.time() + 30})
        self.assertEqual(wnm.posted_closer("session-a"), "pick — 1. x")


class PostedCloserTtlFromEnv(unittest.TestCase):
    """`_ttl_from_env` must cost the window, never the import.

    An unguarded `float()` at module scope raises ValueError at import, which
    kills the reader outright rather than falling back to the default -- and
    `inf`/`nan` parse as floats while making every comparison false, so the
    record would never expire. Both are the unbounded case arriving by a
    different route, which is why only a finite positive window is accepted.
    """

    def _ttl(self, value):
        original = os.environ.get("ATTENTION_POSTED_CLOSER_TTL")
        try:
            os.environ.pop("ATTENTION_POSTED_CLOSER_TTL", None)
            if value is not None:
                os.environ["ATTENTION_POSTED_CLOSER_TTL"] = value
            return wnm._ttl_from_env()
        finally:
            if original is None:
                os.environ.pop("ATTENTION_POSTED_CLOSER_TTL", None)
            else:
                os.environ["ATTENTION_POSTED_CLOSER_TTL"] = original

    def test_unset_uses_the_default(self):
        self.assertEqual(self._ttl(None), 6 * 3600)

    def test_a_non_numeric_override_falls_back(self):
        self.assertEqual(self._ttl("abc"), 6 * 3600)

    def test_infinity_does_not_disable_expiry(self):
        self.assertEqual(self._ttl("inf"), 6 * 3600)

    def test_nan_does_not_disable_expiry(self):
        self.assertEqual(self._ttl("nan"), 6 * 3600)

    def test_zero_and_negative_fall_back(self):
        self.assertEqual(self._ttl("0"), 6 * 3600)
        self.assertEqual(self._ttl("-5"), 6 * 3600)

    def test_a_valid_override_is_honoured(self):
        self.assertEqual(self._ttl("7200"), 7200.0)

    def test_the_module_constant_is_the_guarded_value(self):
        # Every case above calls `_ttl_from_env()` directly, so they pin the
        # helper and NOT the module-scope wiring: reverting the constant to the
        # old unguarded `float(os.environ.get(...))` would leave all six green
        # while the import-time ValueError this fix exists to remove came back
        # uncaught. Importing the script fresh under a bad override is what
        # actually pins it -- the import must survive, and the constant must be
        # the default rather than a traceback.
        original = os.environ.get("ATTENTION_POSTED_CLOSER_TTL")
        try:
            os.environ["ATTENTION_POSTED_CLOSER_TTL"] = "abc"
            spec = importlib.util.spec_from_file_location(
                "who_needs_me_reimport", _SCRIPT
            )
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            self.assertEqual(mod.POSTED_CLOSER_TTL, 6 * 3600)
        finally:
            if original is None:
                os.environ.pop("ATTENTION_POSTED_CLOSER_TTL", None)
            else:
                os.environ["ATTENTION_POSTED_CLOSER_TTL"] = original


class CauseClassification(unittest.TestCase):
    """SC1 -- one cause class per parked pane, grounded in BOTH directions.

    The two-directional half is the load-bearing one. An assertion that only
    checks "operator-gate panes classify `awaiting-operator`" is satisfied by a
    classifier that labels EVERY pane `awaiting-operator` -- and every criterion
    downstream of it then ticks on that stub. So each negative case asserts both
    what the pane IS and what it is NOT.
    """

    def setUp(self):
        self._real = wnm.last_assistant_text
        self.addCleanup(lambda: setattr(wnm, "last_assistant_text", self._real))

    def rec(self, **kw):
        base = {"session_id": "s1", "pane": "7", "kind": "question",
                "detail": "approve: /vault-cli:session-close", "ts": 0,
                "state": "open"}
        base.update(kw)
        return base

    def test_open_gate_is_awaiting_operator(self):
        self.assertEqual(wnm.cause_class(self.rec()), wnm.CAUSE_OPERATOR)

    def test_parked_verb_is_clock_bound_and_not_operator(self):
        """`later (on <trigger>):` is parked, and not on the operator.

        Both halves matter: `is_open_gate` already excludes it, so classifying it
        `awaiting-operator` would invent a gate the feed does not list.
        """
        rec = self.rec(kind="idle", detail="later (on 2026-10-15): re-run")
        self.assertEqual(wnm.cause_class(rec), wnm.CAUSE_CLOCK)
        self.assertNotEqual(wnm.cause_class(rec), wnm.CAUSE_OPERATOR)

    def test_peer_restatement_is_waiting_on_task_and_not_operator(self):
        """The class exists to NAME what `is_open_gate` suppresses."""
        rec = self.rec(detail="the approval in pane 42 is yours alone")
        self.assertEqual(wnm.cause_class(rec, {"42"}), wnm.CAUSE_TASK)
        self.assertNotEqual(wnm.cause_class(rec, {"42"}), wnm.CAUSE_OPERATOR)

    def test_cap_refusal_on_a_manager_is_cap_blocked(self):
        wnm.last_assistant_text = lambda _r: "refused: maxManagersHard reached"
        rec = self.rec(kind="idle", detail="nothing", role="manager")
        self.assertEqual(wnm.cause_class(rec), wnm.CAUSE_CAP)
        self.assertNotEqual(wnm.cause_class(rec), wnm.CAUSE_OPERATOR)

    def test_cap_text_on_a_worker_is_not_cap_blocked(self):
        """Only a MANAGER can be cap-blocked. A worker quoting the string is not."""
        wnm.last_assistant_text = lambda _r: "refused: maxManagersHard reached"
        rec = self.rec(kind="idle", detail="nothing", role="agent")
        self.assertNotEqual(wnm.cause_class(rec), wnm.CAUSE_CAP)

    def test_cap_refusal_is_matched_under_either_spelling(self):
        """Both spellings of both pairs, because the pre-rename keys still parse.

        The refusal text names the key that refused, and a config may carry either name —
        so matching only the current names dropped a relayed worker-cap refusal to
        `unknown`, which reads as "no cause found" rather than "capped".
        """
        for text in (
            "refused: maxManagersHard reached",
            "refused: maxManagersSoft reached",
            "refused: maxWorkerHard reached",
            "refused: maxWorkerSoft reached",
            "refused: maxConcurrent reached",
            "refused: maxConcurrentHard reached",
        ):
            with self.subTest(text=text):
                wnm.last_assistant_text = lambda _r, t=text: t
                rec = self.rec(kind="idle", detail="nothing", role="manager")
                self.assertEqual(wnm.cause_class(rec), wnm.CAUSE_CAP)

    def test_unmatched_is_unknown(self):
        wnm.last_assistant_text = lambda _r: ""
        self.assertEqual(wnm.cause_class(self.rec(kind="idle", detail="nothing")),
                         wnm.CAUSE_UNKNOWN)

    def test_clock_label_carries_the_trigger(self):
        rec = {"detail": "later (on 2026-10-15): re-run"}
        self.assertEqual(wnm.cause_label(rec, wnm.CAUSE_CLOCK),
                         "waiting-on-clock 2026-10-15")

    def test_unresolvable_parameter_renders_bare(self):
        """No placeholder: the class is still true without its parameter."""
        self.assertEqual(wnm.cause_label({"detail": "nothing"}, wnm.CAUSE_CLOCK),
                         "waiting-on-clock")


class BoardFlags(unittest.TestCase):
    """SC3 -- board hygiene is an ORTHOGONAL flag, and a failed read emits none."""

    def rec(self, **kw):
        base = {"session_id": "s1", "pane": "7", "kind": "question",
                "detail": "q", "ts": 0, "state": "open"}
        base.update(kw)
        return base

    def test_uncarded_operator_gate_is_missing(self):
        self.assertEqual(wnm.board_flags(self.rec(), wnm.CAUSE_OPERATOR, set(), True),
                         [wnm.FLAG_CARD_MISSING])

    def test_previously_posted_card_is_expired_not_missing(self):
        """The distinction is the whole reason `posted_closer` is consulted."""
        with mock.patch.object(wnm, "posted_closer", lambda _sid: "approve: x"):
            self.assertEqual(
                wnm.board_flags(self.rec(), wnm.CAUSE_OPERATOR, set(), True),
                [wnm.FLAG_CARD_EXPIRED])

    def test_carded_gate_carries_no_flag(self):
        self.assertEqual(wnm.board_flags(self.rec(), wnm.CAUSE_OPERATOR, {"s1"}, True),
                         [])

    def test_failed_store_read_emits_no_flag(self):
        """pane-reads.md: an outage must not read as 'every card is missing'."""
        self.assertEqual(wnm.board_flags(self.rec(), wnm.CAUSE_OPERATOR, set(), False),
                         [])

    def test_non_operator_cause_carries_no_flag(self):
        self.assertEqual(wnm.board_flags(self.rec(), wnm.CAUSE_CLOCK, set(), True), [])


class CauseTally(unittest.TestCase):
    """SC2 -- the run count rises by exactly 1 per DAY, and the flag is seeded."""

    def setUp(self):
        self.dir = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.dir, True)
        self.path = os.path.join(self.dir, "causes.json")

    def test_first_run_increments_by_one(self):
        state = wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-14")
        self.assertEqual(state["counts"][wnm.CAUSE_OPERATOR], 1)

    def test_second_run_same_day_does_not_increment(self):
        """Without the dedup the count measures the watcher's poll rate."""
        wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-14")
        state = wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-14")
        self.assertEqual(state["counts"][wnm.CAUSE_OPERATOR], 1)

    def test_a_new_day_increments_again(self):
        wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-14")
        state = wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-15")
        self.assertEqual(state["counts"][wnm.CAUSE_OPERATOR], 2)

    def test_seeded_class_at_threshold_with_no_owner_is_flagged(self):
        state = None
        for day in ("2026-10-14", "2026-10-15", "2026-10-16"):
            state = wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, day)
        self.assertEqual(wnm.unowned_causes(state), [wnm.CAUSE_OPERATOR])

    def test_class_below_threshold_is_not_flagged(self):
        wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-14")
        state = wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-15")
        self.assertEqual(wnm.unowned_causes(state), [])

    def test_mapped_class_is_not_flagged(self):
        state = None
        for day in ("2026-10-14", "2026-10-15", "2026-10-16"):
            state = wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, day)
        state["owners"][wnm.CAUSE_OPERATOR] = "Some Task"
        wnm.write_causes(state, self.path)
        self.assertEqual(wnm.unowned_causes(wnm.read_causes(self.path)), [])

    def test_corrupt_tally_reads_as_empty_not_as_a_raise(self):
        """Fails OPEN: a broken counter must not refuse the feed it counts."""
        with open(self.path, "w", encoding="utf-8") as handle:
            handle.write("{not json")
        self.assertEqual(wnm.read_causes(self.path)["counts"], {})

    def test_unchanged_run_does_not_rewrite_the_file(self):
        """A manager's attention watcher polls this on `--section needs-you`, so an
        unconditional write would rewrite the file on every tick to byte-identical
        content -- a disk write per poll for no change in state."""
        wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-14")
        with open(self.path, "rb") as handle:
            first = handle.read()
        before = os.stat(self.path).st_mtime_ns
        wnm.record_causes([wnm.CAUSE_OPERATOR], self.path, "2026-10-14")
        with open(self.path, "rb") as handle:
            self.assertEqual(handle.read(), first)
        self.assertEqual(os.stat(self.path).st_mtime_ns, before)


class BoardMissingSection(unittest.TestCase):
    """The uncarded gates are their OWN section, and only when the store answered."""

    def test_no_store_read_means_no_board_missing_section(self):
        """With the store unreachable EVERY row is store-less by construction, so
        'no card' would be asserted about every pane on the machine."""
        with mock.patch.object(wnm, "STORE_OK", False):
            self.assertEqual(wnm.board_missing_gates([]), [])

    def test_store_session_ids_reads_provenance_not_a_second_read(self):
        recs = [{"session_id": "a", "store_vouched": True}, {"session_id": "b"}]
        self.assertEqual(wnm.store_session_ids(recs), {"a"})

    def test_board_missing_reads_the_held_events_not_a_second_read(self):
        """`needs_source()` already read the event log; a second `load_events()`
        would glob and re-read EVERY session's log, and the two reads could
        disagree about what is open. `load_events` is stubbed to blow up, so this
        fails the moment the second read comes back."""
        rec = {"session_id": "a", "pane": "7", "kind": "question", "detail": "q",
               "ts": 0, "state": "open"}
        with mock.patch.object(wnm, "STORE_OK", True), \
                mock.patch.object(wnm, "STORE_EVENTS", [rec]), \
                mock.patch.object(wnm, "load_events",
                                  side_effect=AssertionError("second event-log read")):
            self.assertEqual([r["session_id"] for r in wnm.board_missing_gates([])],
                             ["a"])


class LastAssistantTextBeyondTheTail(unittest.TestCase):
    """A closer followed by more than one tail window of non-assistant records.

    Measured 2026-10-19 on the v0.184.5 sweep: pane 955's `later (on …)` closer was
    followed by ~260 KB of `attachment` records, so the fixed 200 KB tail held no
    assistant text and a readable transcript rendered `transcript unreadable`.
    """

    def write(self, records):
        d = tempfile.mkdtemp(prefix="wnm-tail-")
        self.addCleanup(shutil.rmtree, d)
        path = os.path.join(d, "s.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for r in records:
                f.write(json.dumps(r) + "\n")
        return path

    @staticmethod
    def said(text):
        return {"type": "assistant", "message": {"content": [{"type": "text", "text": text}]}}

    def test_a_closer_behind_a_large_attachment_is_still_read(self):
        path = self.write([self.said("👤 You: later (on the next broker loss): count it"),
                           {"type": "attachment", "attachment": {"content": "x" * 300_000}}])
        self.assertIn("later (on the next broker loss)",
                      wnm._read_last_assistant_text({"transcript": path, "session_id": "s"}))

    def test_the_newest_text_still_wins_inside_the_first_window(self):
        path = self.write([self.said("👤 You: nothing"),
                           {"type": "attachment", "attachment": {"content": "x" * 300_000}},
                           self.said("👤 You: approve: merge it")])
        self.assertEqual("👤 You: approve: merge it",
                         wnm._read_last_assistant_text({"transcript": path, "session_id": "s"}))

    def test_a_transcript_with_no_assistant_text_reads_empty(self):
        path = self.write([{"type": "attachment", "attachment": {"content": "x" * 300_000}}])
        self.assertEqual("", wnm._read_last_assistant_text({"transcript": path, "session_id": "s"}))


class CloserClass(unittest.TestCase):
    """`closer_class()` — the digest's class token, which is not the feed's question.

    The feed asks "is the operator being asked something" and answers by keeping a
    routine closer OUT. The digest asks "what did the turn end on" and needs the
    routine closer IN, classed, because `agents/fleet-drive.md` step 4a fail-closes a
    candidate with no `CLOSERS` row to `unverifiable` — measured 2026-10-29, 7 parked
    rows against 4 `CLOSERS` rows, the gap spanning all three non-ask classes.
    """

    def classify(self, closer_line):
        # Restore after each test: a bare assignment leaks the stub into every class
        # that sorts after this one, and one of them reads the closer too.
        original = wnm.last_assistant_text
        self.addCleanup(setattr, wnm, "last_assistant_text", original)
        wnm.last_assistant_text = lambda _rec, _t=closer_line: _t
        return wnm.closer_class({"session_id": "unit", "pane": "1", "cwd": "/tmp",
                                 "kind": "idle", "detail": "OK", "ts": 0,
                                 "state": "open"})

    def test_a_real_ask_is_ask(self):
        self.assertEqual("ask", self.classify("👤 You: pick — 1. hold prod"))

    def test_a_routine_turn_end_is_routine(self):
        # The case the task exists for: a session that ended its turn needing
        # nothing must not read the same as one whose closer was never captured.
        self.assertEqual("routine", self.classify("👤 You: nothing — I continue on step 1"))

    def test_a_nbsp_padded_nothing_is_routine(self):
        # Same parser trap `reclassify_idle` guards: `&nbsp;` is not whitespace.
        self.assertEqual("routine", self.classify("👤 You: &nbsp;&nbsp;nothing"))

    #: The condensed closer a goal manager renders — state inline in the `📌` line, no
    #: `👤 You:` line at all. Measured 2026-11-22 on session `da114b4b`, which read
    #: `class=none` for three consecutive rounds on exactly this shape.
    CONDENSED = (
        "🎯 Goal: Trading Services Move One by One to Their Own Repos — 8/8 SC · 4/4 DoD\n"
        "📌 No task anchor — goal manager · 🟡 WAITING on 3 workers · 19 parks answered · "
        "2 PRs open, 0 merged · ⏰ Ends: either PR's reviewDecision turning APPROVED or a "
        "task file's Status: leaving in_progress"
    )

    #: The four-label resume block `/vault-cli:post-compact` emits. Frozen schema, no
    #: `👤 You:` line by contract; produced an "unverifiable" card 2026-12-08 (pane 18).
    RESUME = (
        "Next action: Drive the AI Character Studio topic's 5 open boxes\n"
        "Live background: nothing running\n"
        "Un-pushed / uncommitted: none\n"
        "Open decision: %s"
    )

    def test_a_condensed_closer_is_a_parked_wait(self):
        """The state inline in the `📌` line, with an `⏰ Ends:` — a clock-bound wait."""
        self.assertEqual("parked-wait", self.classify(self.CONDENSED))

    def test_a_standalone_ends_line_is_a_parked_wait(self):
        self.assertEqual(
            "parked-wait",
            self.classify("⏰ Ends: gh -R bborbe/x pr view 7 --json reviewDecision"),
        )

    def test_a_resume_block_with_an_open_decision_is_ask(self):
        self.assertEqual(
            "ask",
            self.classify(self.RESUME % "approve the topic-spawn for Trading Strategy Factory"),
        )

    def test_a_resume_block_with_no_open_decision_is_routine(self):
        self.assertEqual("routine", self.classify(self.RESUME % "none"))

    def test_a_bare_anchor_line_is_not_a_closer(self):
        """`📌 Task: …` alone is the anchor every session renders, not a closer.

        Classing it would make every row `ask` — the over-broad direction.
        """
        self.assertEqual(
            "none",
            self.classify(
                "📌 Task: [Some Task](obsidian://open?vault=V&file=a) — execution, session ab12"
            ),
        )

    def test_a_capitalised_nothing_falls_through_to_ask(self):
        """Fail-closed, and pinned so a later "fix" cannot flip it to routine.

        The prefix test is lower-case by design — a closer that only *looks* like a
        routine turn end reaches the drive leg as blocked, never as revivable.
        """
        self.assertEqual("ask", self.classify("👤 You: Nothing — I continue"))

    def test_a_nothing_closer_naming_a_destructive_verb_is_not_routine(self):
        """The one hole a `nothing …` prefix would otherwise open.

        A `nothing …` closer is never promoted to a `BLOCKED` row, so step 4a test 4
        can never fire on one and the routine-continue table's destructive-verb
        blacklist (test 3) would be skipped — this closer would reach `revive`.
        """
        self.assertEqual("ask", self.classify("👤 You: nothing — approve: deploy prod"))

    def test_the_destructive_matcher_over_matches_on_purpose(self):
        """`produce` trips `prod` and `staged` trips `tag`; both are deliberate.

        Over-matching costs a routine row one blocked verdict; under-matching would
        revive a closer that names a destructive verb.
        """
        for line in ("👤 You: nothing — produce the report",
                     "👤 You: nothing — staged the change"):
            self.assertEqual("ask", self.classify(line), line)

    def test_a_parked_wait_is_parked_wait(self):
        self.assertEqual("parked-wait",
                         self.classify("👤 You: later (on 2026-11-05T02:00): re-take SC(c)"))

    def test_no_closer_line_is_none(self):
        self.assertEqual("none", self.classify(""))

    def test_every_class_is_in_the_declared_vocabulary(self):
        for line in ("", "👤 You: nothing", "👤 You: later (on x): y", "👤 You: approve: x"):
            self.assertIn(self.classify(line), wnm.CLOSER_CLASSES)


class LastClosersSection(unittest.TestCase):
    """The digest's `CLOSERS` source, end to end through `main()`.

    Opt-in on purpose: the feed's five default sections are what the manager's
    watchers arm on, and a row here is not a gate. The no-regression bar is the
    unscoped render, which must stay byte-for-byte what it was.
    """

    RECORDS = [
        {"session_id": "lc-routine", "pane": "901", "cwd": "/tmp", "kind": "idle",
         "detail": "OK", "ts": 1, "state": "open", "event": "Stop"},
        {"session_id": "lc-ask", "pane": "902", "cwd": "/tmp", "kind": "question",
         "detail": "OK", "ts": 2, "state": "open", "event": "Stop"},
        {"session_id": "lc-parked", "pane": "903", "cwd": "/tmp", "kind": "idle",
         "detail": "OK", "ts": 3, "state": "open", "event": "Stop"},
        {"session_id": "lc-none", "pane": "904", "cwd": "/tmp", "kind": "idle",
         "detail": "OK", "ts": 4, "state": "open", "event": "Stop"},
    ]
    TEXTS = {
        "lc-routine": "👤 You: nothing — I continue on step 1",
        "lc-ask": "👤 You: pick — 1. hold prod",
        "lc-parked": "👤 You: later (on 2026-11-05T02:00): re-take SC(c)",
        "lc-none": "",
    }

    def run_section(self, argv=()):
        panes = {r["pane"]: {"pane_id": int(r["pane"]), "title": "S"}
                 for r in self.RECORDS}
        with mock.patch.object(
                wnm, "last_assistant_text",
                lambda rec: self.TEXTS.get(rec.get("session_id"), "")):
            return run_feed(panes, [dict(r) for r in self.RECORDS], argv=argv)

    def test_the_default_render_does_not_carry_it(self):
        rc, out, err = self.run_section()
        self.assertEqual(0, rc, err)
        self.assertNotIn("Last closers (", out)

    def test_the_section_prints_all_four_classes(self):
        rc, out, err = self.run_section(["--section", "last-closers"])
        self.assertEqual(0, rc, err)
        self.assertIn("Last closers (4, headless=0)", out)
        for token in ("routine: nothing", "ask: pick", "parked-wait: later (on",
                      "none: no closer line"):
            self.assertIn(token, out)

    def test_one_row_per_session_not_per_open_item(self):
        # `needs` holds one record per open item, so a session carrying two of them
        # would otherwise spend two of the digest's 40 payload lines on one closer.
        records = [dict(self.RECORDS[0]), dict(self.RECORDS[0], ts=9)]
        panes = {"901": {"pane_id": 901, "title": "S"}}
        with mock.patch.object(wnm, "last_assistant_text",
                               lambda rec: self.TEXTS["lc-routine"]):
            rc, out, err = run_feed(panes, records, argv=["--section", "last-closers"])
        self.assertEqual(0, rc, err)
        self.assertIn("Last closers (1, headless=0)", out)

    def test_a_store_row_names_its_item_id(self):
        """SC2: the `CLOSERS` row must name the store item id.

        The row names a session and a pane; the store's key is the item id. An
        answered item that never closes is untraceable from the digest without
        it — the id is what `attention-ask.py poll` and `attention-answer.py`
        both take, and the pane is not it.
        """
        store_id = "a" * 32
        records = [dict(self.RECORDS[0], store_item_id=store_id)]
        panes = {"901": {"pane_id": 901, "title": "S"}}
        with mock.patch.object(wnm, "last_assistant_text",
                               lambda rec: self.TEXTS["lc-routine"]):
            rc, out, err = run_feed(panes, records, argv=["--section", "last-closers"])
        self.assertEqual(0, rc, err)
        self.assertIn("item=" + store_id, out)
        # The closer text is untouched: the routine-continue table reads it
        # verbatim, and the id rides the provenance line instead.
        self.assertIn("routine: nothing — I continue on step 1", out)

    def test_a_live_session_with_no_store_record_still_gets_a_row(self):
        """The pane-free channel: the registry is the population authority.

        A headless worker raises no gate, so it has no store record at all — and
        building `CLOSERS` from the store alone left it with no row, which step 4a
        fail-closes to `unverifiable` every round. Its closer is read from the
        transcript, which needs no pane.
        """
        with mock.patch.object(
                wnm, "last_assistant_text",
                lambda rec: "👤 You: nothing — I continue on step 1"), \
                mock.patch.object(wnm, "_transcript_mtime", lambda _sid: 1):
            rc, out, err = run_feed(
                {}, [], argv=["--section", "last-closers"],
                live_rows=[{"sessionId": "headless-1", "alive": True,
                            "name": "Headless Worker", "cwd": "/tmp"}])
        self.assertEqual(0, rc, err)
        self.assertIn("Last closers (1, headless=1)", out)
        self.assertIn("routine: nothing — I continue on step 1", out)
        self.assertIn("hst", out)
        self.assertIn("headless — no pane resolved for this session", out)

    def test_a_registry_entry_whose_pid_is_dead_gets_no_row(self):
        """Registry presence is not liveness — `alive` is the verdict.

        A crashed session leaves its `<pid>.json` behind. Reading that as live would
        class its stale transcript and revive a dead worker — the fail-open this
        change must not introduce. `None` (cannot tell) fails closed the same way.
        """
        for alive in (False, None):
            with mock.patch.object(
                    wnm, "last_assistant_text",
                    lambda rec: "👤 You: nothing — I continue on step 1"), \
                    mock.patch.object(wnm, "_transcript_mtime", lambda _sid: 1):
                rc, out, err = run_feed(
                    {}, [], argv=["--section", "last-closers"],
                    live_rows=[{"sessionId": "dead-1", "alive": alive,
                                "name": "Dead Worker", "cwd": "/tmp"}])
            self.assertEqual(0, rc, err)
            self.assertIn("Last closers (0, headless=0)", out,
                          "alive=%r must not admit a row" % (alive,))


class TranscriptRead(unittest.TestCase):
    """The closer read against a REAL transcript file, not a stub.

    The pane-free channel's whole claim is that the class comes from the transcript.
    Stubbing `last_assistant_text` proves the plumbing but never that the file
    resolution, the tail read and the `👤 You:` extraction agree on a real JSONL.
    """

    def test_the_closer_and_its_class_come_from_a_real_transcript_file(self):
        root = tempfile.mkdtemp()
        try:
            sid = "abcdef01-0000-4000-8000-000000000000"
            os.makedirs(os.path.join(root, "proj"), exist_ok=True)
            path = os.path.join(root, "proj", sid + ".jsonl")
            with open(path, "w", encoding="utf-8") as handle:
                handle.write(json.dumps({
                    "type": "assistant",
                    "message": {"content": [
                        {"type": "text", "text": "working\n👤 You: nothing — I continue"}]},
                }) + "\n")
            with mock.patch.object(wnm, "PROJECTS_DIR", root), \
                    mock.patch.object(wnm, "_PATH_CACHE", {}), \
                    mock.patch.object(wnm, "last_assistant_text",
                                      _REAL_LAST_ASSISTANT_TEXT), \
                    mock.patch.object(wnm, "_TEXT_CACHE", {}):
                self.assertEqual(path, wnm.transcript_path(sid))
                rec = {"session_id": sid}
                self.assertEqual("nothing — I continue",
                                 wnm.closer_from_transcript(rec))
                self.assertEqual("routine", wnm.closer_class(rec))
        finally:
            shutil.rmtree(root, ignore_errors=True)

    def test_a_session_with_no_transcript_is_none_not_a_crash(self):
        with mock.patch.object(wnm, "PROJECTS_DIR", tempfile.mkdtemp()), \
                mock.patch.object(wnm, "_PATH_CACHE", {}), \
                mock.patch.object(wnm, "last_assistant_text",
                                  _REAL_LAST_ASSISTANT_TEXT), \
                mock.patch.object(wnm, "_TEXT_CACHE", {}):
            rec = {"session_id": "00000000-0000-4000-8000-000000000000"}
            self.assertIsNone(wnm.transcript_path(rec["session_id"]))
            self.assertEqual("none", wnm.closer_class(rec))


class PaneReadFailureKind(unittest.TestCase):
    """A timeout is a SLOW mux, not a dead socket — and the refusal must say which.

    The old 5 s budget sat inside the measured tail of `wezterm cli list --format json`
    (0.05–88.78 s on 2026-11-08, load 21–102, 51–52 panes), so a healthy mux read as an
    unreadable one and every refusal asserted *"the mux socket is not answering"* — a
    claim a timeout cannot support, and one that sends the operator to restart a GUI that
    is running. Three watcher deaths in 15 minutes were measured that way.

    The tests pin four things: the two refusal texts stay distinct, one retry returns a
    map when the second call succeeds, a non-zero exit still keeps the "not answering"
    text, and the budget actually clears the measured maximum rather than being a guess.
    """

    def setUp(self):
        # `_pane_read_failure` is module state and this class writes it. Every other suite
        # that stubs `wezterm_panes` outright bypasses the reset in `wezterm_panes()`, so
        # without this the refusal a later test reads depends on which test ran before it.
        self.addCleanup(setattr, wnm, "_pane_read_failure", None)

    def _patch(self, *results):
        """Patch `_wrapper_get` with one outcome per call, in order."""
        return mock.patch.object(wnm, "_wrapper_get", side_effect=list(results))

    def _ok(self, panes):
        return 200, json.dumps({"panes": panes})

    def _dead(self):
        return 500, ""

    def _timeout(self, budget):
        return TimeoutError("timed out")

    def test_a_timeout_refusal_names_slow_and_never_asserts_a_dead_socket(self):
        with self._patch(self._timeout(wnm.PANE_LIST_TIMEOUT),
                         self._timeout(wnm.PANE_LIST_RETRY_TIMEOUT)):
            self.assertIsNone(wnm.wezterm_panes())
        self.assertEqual(wnm.PANE_FAIL_TIMEOUT, wnm.pane_read_failure())
        text = wnm.pane_read_refusal()
        self.assertIn("slow", text)
        self.assertNotIn("not answering", text)
        self.assertIn(str(wnm.PANE_LIST_TIMEOUT), text)
        self.assertIn(str(wnm.PANE_LIST_RETRY_TIMEOUT), text)

    def test_one_retry_returns_a_map_when_the_second_call_succeeds(self):
        # The 88.78 s outlier case: one slow read must not kill a 60 s poll loop.
        with self._patch(self._timeout(wnm.PANE_LIST_TIMEOUT),
                         self._ok([{"pane_id": 7}])):
            self.assertEqual({"7": {"pane_id": 7}}, wnm.wezterm_panes())
        self.assertIsNone(wnm.pane_read_failure())

    def test_the_budget_that_reaches_subprocess_is_the_constant(self):
        """⚠️ Pins the USE of the budget, not the constant.

        Measured against a mutant of this very change: restoring `timeout=5` while
        leaving `PANE_LIST_TIMEOUT = 120` in place passed every other test in this class.
        `test_the_budget_clears_the_measured_maximum` asserts the constant clears
        88.78 s; nothing asserted the call uses it — so the original defect could be
        reintroduced green. A probe that cannot go red on the defect is not a probe.
        """
        with self._patch(self._timeout(wnm.PANE_LIST_TIMEOUT),
                         self._timeout(wnm.PANE_LIST_RETRY_TIMEOUT)) as run:
            wnm.wezterm_panes()
        self.assertEqual([wnm.PANE_LIST_TIMEOUT, wnm.PANE_LIST_RETRY_TIMEOUT],
                         [c.kwargs["timeout"] for c in run.call_args_list])

    def test_a_deterministic_failure_is_not_retried(self):
        """Only a timeout is transient — a dead socket is not fixed by asking again.

        Also what keeps the timeout wording honest: `break` on a deterministic failure
        means `pane_read_refusal()`'s "neither attempt answered" is only reachable when
        every attempt really did time out.
        """
        with self._patch(self._dead()) as run:
            self.assertIsNone(wnm.wezterm_panes())
        self.assertEqual(1, run.call_count)

    def test_a_dead_socket_keeps_the_not_answering_text(self):
        with self._patch(self._dead(), self._dead()):
            self.assertIsNone(wnm.wezterm_panes())
        self.assertEqual(wnm.PANE_FAIL_UNREADABLE, wnm.pane_read_failure())
        text = wnm.pane_read_refusal()
        self.assertIn("not answering", text)
        self.assertNotIn("slow", text)

    def test_a_timeout_then_a_dead_socket_reports_the_socket(self):
        # The last observed failure wins: a socket that refused on the retry is not
        # merely slow, and "slow" would understate it.
        with self._patch(self._timeout(wnm.PANE_LIST_TIMEOUT), self._dead()):
            self.assertIsNone(wnm.wezterm_panes())
        self.assertEqual(wnm.PANE_FAIL_UNREADABLE, wnm.pane_read_failure())

    def test_the_budget_clears_the_measured_maximum(self):
        # 88.78 s is the worst read measured on 2026-11-08 — see the constants' comment.
        # A budget that does not clear it is a guess, and a guess is what produced this.
        self.assertGreater(wnm.PANE_LIST_TIMEOUT, 88.78)


class WrapperBaseTest(unittest.TestCase):
    """The rendered activate command uses the env origin, quoted, and falls back on a bad URL."""

    def test_activate_command_uses_the_env_origin_and_quotes_it(self):
        with mock.patch.dict(os.environ, {"SUPERVISOR_WRAPPER_URL": "http://127.0.0.1:19999/extra"}):
            self.assertEqual(
                "curl -fsS -X POST 'http://127.0.0.1:19999/api/1.0/panes/7/activate'",
                wnm.activate_command("7"))

    def test_an_invalid_wrapper_url_falls_back_to_the_default(self):
        with mock.patch.dict(os.environ, {"SUPERVISOR_WRAPPER_URL": "not-a-url"}):
            self.assertEqual(
                "curl -fsS -X POST 'http://localhost:18090/api/1.0/panes/7/activate'",
                wnm.activate_command("7"))


class AgesFlagTest(unittest.TestCase):
    """`--ages` is the clock the fleet digest renders, and the quiet half of `stalled`.

    Both failure directions are silent in production: a wrong age renders a working
    session as 37-59 minutes inactive (measured 2026-10-23, five rows), and a wrong
    `quiet` puts it in `stalled` where a manager is invited to nudge it. The fixture
    transcripts are constructed; the live claims belong to the task page's `# Results`.
    """

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self._old_projects = wnm.PROJECTS_DIR
        wnm.PROJECTS_DIR = self.tmp
        wnm._AGE_CACHE.clear()

    def tearDown(self):
        wnm.PROJECTS_DIR = self._old_projects
        wnm._AGE_CACHE.clear()
        shutil.rmtree(self.tmp, ignore_errors=True)

    def transcript(self, sid, age_seconds, project="proj"):
        directory = os.path.join(self.tmp, project)
        os.makedirs(directory, exist_ok=True)
        path = os.path.join(directory, f"{sid}.jsonl")
        with open(path, "w", encoding="utf-8") as handle:
            handle.write("{}\n")
        stamp = time.time() - age_seconds
        os.utime(path, (stamp, stamp))
        return path

    def ages(self, *ids):
        env = dict(os.environ, PROJECTS_DIR=self.tmp)
        result = subprocess.run([sys.executable, _SCRIPT, "--ages", *ids],
                                capture_output=True, text=True, env=env)
        self.assertEqual(0, result.returncode, result.stderr)
        return [line.split("\t") for line in result.stdout.splitlines()]

    def test_a_prefix_resolves_to_the_full_id(self):
        sid = "0123456789abcdef0123456789abcdef"
        self.transcript(sid, 10)
        self.assertEqual((sid, False), wnm._resolve_session_id("01234567"))

    def test_an_ambiguous_prefix_is_reported_never_quiet(self):
        self.transcript("01234567-aaaa-4aaa-8aaa-aaaaaaaaaaaa", 10)
        self.transcript("01234567-bbbb-4bbb-8bbb-bbbbbbbbbbbb", 10)
        rows = self.ages("01234567")
        self.assertEqual(["01234567", "?", "?", "ambiguous"], rows[0])

    def test_a_session_writing_its_transcript_is_active_whatever_its_task_file_says(self):
        sid = "01234567-cccc-4ccc-8ccc-cccccccccccc"
        self.transcript(sid, 120)
        row = self.ages("01234567")[0]
        self.assertEqual("01234567", row[0])
        self.assertEqual("active", row[3])
        # The elapsed second is deliberately not pinned: the subprocess starts after
        # `utime` stamped the fixture, so an exact `120` is a race the test loses on a
        # loaded machine. The band still fails on a wrong clock (the task-file mtime
        # this replaced reads hours) and on a wrong formatter (`120` vs `2m ago`).
        self.assertGreaterEqual(int(row[1]), 120)
        self.assertLess(int(row[1]), 180)
        self.assertEqual("2m ago", row[2])

    def test_a_failed_transcript_read_is_unknown_never_quiet(self):
        # `inf` is reserved for "no transcript"; a read that raised did not happen, and
        # reporting it as `quiet` is the failure this flag exists to prevent — a live
        # session rendered as stalled and nudged.
        sid = "01234567-1111-4111-8111-111111111111"
        with mock.patch.object(wnm.glob, "glob", side_effect=OSError("boom")):
            self.assertEqual(("01234567", "?", "?", "unknown"), wnm.ages_row(sid))

    def test_a_transcript_past_the_bound_reads_quiet(self):
        sid = "01234567-dddd-4ddd-8ddd-dddddddddddd"
        self.transcript(sid, wnm.STALL_TRANSCRIPT_SECONDS + 60)
        self.assertEqual("quiet", self.ages("01234567")[0][3])

    def test_the_bound_itself_is_quiet_not_active(self):
        # `>=`, not `>`: a session quiet for exactly the threshold is quiet. A `>` here
        # would leave the boundary row reading active for one whole sweep.
        sid = "01234567-eeee-4eee-8eee-eeeeeeeeeeee"
        self.transcript(sid, wnm.STALL_TRANSCRIPT_SECONDS)
        self.assertEqual("quiet", self.ages("01234567")[0][3])

    def test_a_full_id_skips_the_prefix_glob(self):
        sid = "01234567-ffff-4fff-8fff-ffffffffffff"
        self.transcript(sid, 10)
        self.assertEqual((sid, False), wnm._resolve_session_id(sid))

    def test_an_id_that_is_not_an_id_fragment_is_never_globbed(self):
        # `*` broadens the match and `/` escapes PROJECTS_DIR; both would answer with a
        # stranger's age. Reported instead, and never as `quiet`.
        self.assertEqual("ambiguous", self.ages("*")[0][3])
        self.assertEqual("ambiguous", self.ages("../01234567")[0][3])

    def test_a_long_argument_that_is_not_a_full_id_is_never_globbed(self):
        # The full-id branch used to return any >=36-char argument unchanged, so a
        # `/`-bearing or glob-bearing string reached the transcript glob and could
        # widen past PROJECTS_DIR. Only an exact 36-char UUID skips the glob now.
        self.assertEqual("ambiguous", self.ages("*" * 36)[0][3])
        self.assertEqual("ambiguous", self.ages("../" + "a" * 34)[0][3])

    def test_a_session_with_no_transcript_reads_quiet_not_active(self):
        rows = self.ages("ffffffff")
        self.assertEqual(["ffffffff", "inf", "no transcript", "quiet"], rows[0])


class CloserReadScansBack(unittest.TestCase):
    """A closer followed by a compaction/recap block must still read as the closer.

    Measured 2026-11-28, panes 293 and 212: both rendered a complete closer, both were
    tailed by a `⮾ Compacted while idle` / `recap:` block, and the single-final-block
    reader returned `class=none` — so the drive leg fail-closed a finished or idle
    manager to `unverifiable` and re-carded it every round. The fix reads a bounded
    window of the last N assistant blocks and returns the newest one carrying a
    `👤 You:` line, skipping a trailing compaction/recap notice.
    """

    SID = "cccccccc-3333-4333-8333-cccccccccccc"

    def setUp(self):
        # Earlier classes stub `last_assistant_text` and leak it; restore the real
        # reader so these cases exercise the file read, and clear the per-session
        # caches since each case builds its own transcript under the same SID.
        wnm.last_assistant_text = _REAL_LAST_ASSISTANT_TEXT
        wnm._BLOCKS_CACHE.clear()
        wnm._TEXT_CACHE.clear()

    def transcript(self, entries):
        fd, path = tempfile.mkstemp(prefix="wnm-scan-", suffix=".jsonl")
        os.close(fd)
        with open(path, "w", encoding="utf-8") as handle:
            for entry in entries:
                handle.write(json.dumps(entry) + "\n")
        self.addCleanup(os.unlink, path)
        return path

    @staticmethod
    def block(text):
        return {"type": "assistant", "message": {"content": [{"type": "text", "text": text}]}}

    def rec(self, path):
        return {"session_id": self.SID, "transcript": path}

    def test_a_closer_tailed_by_a_compaction_notice_still_reads(self):
        closer = "…\n\U0001F464 You: pick — 1. do the thing"
        path = self.transcript([
            self.block(closer),
            self.block("⯾ Compacted while idle"),
        ])
        rec = self.rec(path)
        self.assertEqual(wnm.closer_from_transcript(rec), "pick — 1. do the thing")
        # The old single-final-block read saw only the compaction block -> none. This is
        # the regression: revert the N-block scan and this class's SC1 fails here.
        self.assertEqual(wnm.last_assistant_text(rec).strip(), "⯾ Compacted while idle")
        self.assertEqual(wnm.closer_class(rec), "ask")

    def test_a_closer_tailed_by_a_recap_block_still_reads(self):
        closer = "\U0001F464 You: nothing — continuing"
        path = self.transcript([
            self.block(closer),
            self.block("recap: ran the sweep, armed the watcher"),
        ])
        rec = self.rec(path)
        self.assertEqual(wnm.closer_from_transcript(rec), "nothing — continuing")
        self.assertEqual(wnm.closer_class(rec), "routine")

    def test_only_a_compaction_block_reads_as_none(self):
        path = self.transcript([self.block("⯾ Compacted while idle")])
        rec = self.rec(path)
        self.assertEqual(wnm.closer_from_transcript(rec), "")
        self.assertEqual(wnm.closer_class(rec), "none")

    def test_the_newest_closer_wins_over_an_older_one(self):
        path = self.transcript([
            self.block("\U0001F464 You: pick — 1. old decision"),
            self.block("\U0001F464 You: nothing — continuing"),
            self.block("⯾ Compacted while idle"),
        ])
        self.assertEqual(wnm.closer_from_transcript(self.rec(path)), "nothing — continuing")


if __name__ == "__main__":
    unittest.main()
