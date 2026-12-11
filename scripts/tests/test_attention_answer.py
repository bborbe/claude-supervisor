#!/usr/bin/env python3
"""Tests for scripts/attention-answer.py.

Covers the two decisions that make an answer safe to route:

  * target resolution -- producer_id to a SendMessage name. A registry miss
    must read as undeliverable (the asker exited), and a name shared by two
    sessions must be refused: a bare name would reach the wrong one.
  * the answer gate -- only the arm that wins the store's compare-and-set may
    print a TARGET. A 409 must never be followed by a route, and an `ack` item
    must be refused before the store is written at all.
  * the 409 itself -- the status covers more than one failure, so the body's
    `error.code` names which: ITEM_CLOSED (the card left the queue, so no arm
    can answer it) must read differently from ALREADY_ANSWERED (another arm's
    verdict landed first), and from MANAGER_TIER_ANSWER_GRACE (the card is open
    but held for a manager for a bounded window -- a retry, not a dead end). A
    code the arm cannot read falls back to the generic line, because a body it
    cannot parse is not evidence of either.
    ⚠️ **ITEM_CLOSED names no cause** — the store does not record why a card
    left, so the line states that rather than picking one; only
    ALREADY_ANSWERED claims a specific fact, and that fact is the verdict's
    existence, which the code does establish.
  * the permission branch -- a permission-class item needs an explicit
    --decision. Without one it is refused rather than defaulted, because
    neither an implicit allow nor an implicit deny is safe; with one it prints
    DELIVERY and never TARGET, because a session cannot release another
    session's parked gate.
  * the answer body -- `resolved_by` must name the arm's own session, and must be
    omitted rather than sent blank: downstream a "" is a *set* value, so it would
    count as a manager resolution and manufacture the false positive the field
    exists to close.
  * the attempt record -- written by the arm that ATTEMPTS delivery, after the
    send. Its outcome is refused rather than defaulted, because neither value is
    safe to assume: a `delivered` default would record a success nobody observed
    and a `failed` default a failure nobody observed, and both would be
    indistinguishable downstream from a real measurement.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import http.client
import importlib.util
import io
import json
import os
import shutil
import tempfile
import unittest
import urllib.error
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPT = os.path.join(os.path.dirname(_HERE), "attention-answer.py")

_spec = importlib.util.spec_from_file_location("attention_answer", _SCRIPT)
aa = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(aa)


def _session(sid, name):
    return {"sessionId": sid, "name": name}


def _conflict(code=None):
    """A 409 the way the store sends one, with `code` in the body.

    `code=None` builds the body-less shape (an empty body, `fp=None`), which is
    kept reachable on purpose: a body this arm cannot read must fall back to the
    generic line rather than to one of the named ones.
    """
    body = {} if code is None else {"error": {"code": code}}
    return urllib.error.HTTPError(
        "u", 409, "conflict", {}, io.BytesIO(json.dumps(body).encode())
    )


class ResolveTargetTest(unittest.TestCase):
    def test_unique_name_resolves(self):
        reg = [_session("a", "Worker A"), _session("b", "Worker B")]
        self.assertEqual(aa.resolve_target("a", reg), ("Worker A", None))

    def test_missing_session_is_undeliverable(self):
        self.assertEqual(aa.resolve_target("gone", [_session("a", "X")]), (None, "session exited"))

    def test_shared_name_is_refused(self):
        reg = [_session("a", "Attention Routing"), _session("b", "Attention Routing")]
        name, reason = aa.resolve_target("a", reg)
        self.assertIsNone(name)
        self.assertIn("ambiguous", reason)

    def test_unnamed_session_is_undeliverable(self):
        self.assertEqual(aa.resolve_target("a", [_session("a", "")]), (None, "session has no name"))


class LoadRegistryTest(unittest.TestCase):
    def test_skips_unreadable_files(self):
        d = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, d)
        with open(os.path.join(d, "1.json"), "w") as fh:
            json.dump(_session("a", "A"), fh)
        with open(os.path.join(d, "2.json"), "w") as fh:
            fh.write("{not json")
        self.assertEqual(aa.load_registry(d), [_session("a", "A")])


class AnswerGateTest(unittest.TestCase):
    REG = [_session("p1", "Asker")]

    def _run(self, item, post=None, decision="", delivery=None):
        # A permission answer now reads the store's delivery report before it
        # claims anything; the default here is the delivered case, so the gate
        # tests below keep asserting the gate rather than the wait.
        if delivery is None:
            delivery = {"item_id": "i1", "status": "delivered", "carrier": "supervisor:attention-poll"}
        out = io.StringIO()
        # ⚠️ `ATTENTION_STATE_DIR` is redirected into a throwaway dir. `cmd_answer` writes an
        # answer marker beside the worker's event log, so without this every message-class
        # test would write into the real `~/.claude/state/attention` — polluting the operator's
        # live state from the test suite, and making the assertions depend on a file that
        # outlives the run.
        with mock.patch.object(aa, "fetch_item", return_value=item), \
             mock.patch.object(aa, "post_answer", side_effect=post) as posted, \
             mock.patch.object(aa, "fetch_delivery", return_value=delivery), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", tempfile.mkdtemp()), \
             mock.patch.object(aa, "_sleep", lambda _s: None):
            rc = aa.cmd_answer("i1", aa.DEFAULT_ARM, self.REG, out=out, decision=decision)
        return rc, out.getvalue(), posted

    def test_winner_prints_target(self):
        item = {"answer_mechanism": "message", "producer_id": "p1"}
        rc, out, _ = self._run(item, post=lambda *_: {"answered_at": "t", "answered_by": "arm"})
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED:", out)
        self.assertIn("TARGET: Asker", out)

    def test_lost_race_never_routes(self):
        item = {"answer_mechanism": "message", "producer_id": "p1"}
        err = urllib.error.HTTPError("u", 409, "conflict", {}, None)
        rc, out, _ = self._run(item, post=err)
        self.assertEqual(rc, 1)
        self.assertIn("LOST:", out)
        self.assertNotIn("TARGET", out)

    def test_permission_without_a_decision_is_refused_before_write(self):
        rc, out, posted = self._run(
            {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1"}
        )
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out)
        self.assertIn("--decision", out)
        posted.assert_not_called()

    def test_permission_with_an_unknown_decision_is_refused_before_write(self):
        rc, out, posted = self._run(
            {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1"},
            decision="maybe",
        )
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out)
        posted.assert_not_called()

    def test_permission_with_a_decision_prints_delivery_never_target(self):
        # A manager-tier payload: the tier gate refuses operator-tier cards (see
        # PermissionTierGateTest), so a card that must reach the store carries one.
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status"}
        rc, out, _ = self._run(
            item, post=lambda *_, **__: {"answered_at": "t", "answered_by": "arm"}, decision="allow"
        )
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED:", out)
        self.assertIn("DECISION: allow", out)
        self.assertIn("DELIVERY:", out)
        # The load-bearing assertion of this whole branch: a TARGET line here
        # would make the wrapping command SendMessage, which is exactly the
        # Claude-session relay this path exists to remove.
        self.assertNotIn("TARGET", out)

    def test_permission_deny_reaches_the_body(self):
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status"}
        rc, _, posted = self._run(
            item, post=lambda *_, **__: {"answered_at": "t", "answered_by": "arm"}, decision="deny"
        )
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.args[3], "deny")

    def test_permission_answer_names_the_live_invocation(self):
        # A card whose hook invocation is live is settled by NAMING that
        # invocation. Posting the answering session instead is refused 409 by the
        # claim guard, which is what closed 102 of 110 woken gates unanswered.
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status", "can_release": True,
                "invocation_id": "abc123"}
        rc, out, posted = self._run(
            item, post=lambda *_, **__: {"answered_at": "t", "answered_by": "arm"},
            decision="allow"
        )
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.kwargs["invocation_id"], "abc123")
        self.assertIn("RESOLVED_BY: invocation:abc123", out)

    def test_permission_answer_without_a_claim_keeps_the_old_resolver(self):
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status"}
        rc, _, posted = self._run(
            item, post=lambda *_, **__: {"answered_at": "t", "answered_by": "arm"},
            decision="allow"
        )
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.kwargs["invocation_id"], "")

    def test_lost_permission_race_never_delivers(self):
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status"}
        err = urllib.error.HTTPError("u", 409, "conflict", {}, None)
        rc, out, _ = self._run(item, post=err, decision="allow")
        self.assertEqual(rc, 1)
        self.assertIn("LOST:", out)
        self.assertNotIn("DELIVERY", out)

    def test_item_closed_does_not_pick_a_cause(self):
        item = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "p1"}
        rc, out, _ = self._run(item, post=_conflict("ITEM_CLOSED"))
        self.assertEqual(rc, 1)
        self.assertIn("ITEM_CLOSED:", out)
        self.assertNotIn("LOST:", out)
        # ⚠️ The whole point of the split is that a reader who sees only this
        # line learns no verdict was recorded — NOT which cause produced it. The
        # line used to offer "the card was cleared, or its producer exited" as
        # if the record had settled which; it cannot. An empty-body close comes
        # from the dead-session sweep, the compact-crossing clear, a forwarded
        # SessionEnd and `close_session_approval`, and the last is not a
        # producer exit at all. Naming one member of that set would be a claim
        # the record does not support, so the line must name the ambiguity.
        self.assertIn("no verdict was recorded", out)
        self.assertIn("the store does not record why", out)
        self.assertNotIn("producer exited;", out)
        self.assertNotIn("TARGET", out)

    def test_already_answered_names_the_lost_race(self):
        item = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "p1"}
        rc, out, _ = self._run(item, post=_conflict("ALREADY_ANSWERED"))
        self.assertEqual(rc, 1)
        self.assertIn("ALREADY_ANSWERED:", out)
        self.assertNotIn("LOST:", out)
        self.assertIn("verdict from another arm", out)
        self.assertNotIn("TARGET", out)

    def test_manager_tier_answer_grace_is_named_and_time_bounded(self):
        # The card is OPEN and answerable; the store holds it for a manager for a
        # bounded window. Reporting this through the generic `LOST:` line told the
        # operator the card might already be answered or gone -- a false dead end
        # for a refusal one retry seconds later clears. The line must name the
        # code, the arm and the window, and must never read as `LOST:`.
        item = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "p1"}
        rc, out, _ = self._run(item, post=_conflict("MANAGER_TIER_ANSWER_GRACE"))
        self.assertEqual(rc, 1)
        self.assertIn("MANAGER_TIER_ANSWER_GRACE:", out)
        self.assertNotIn("LOST:", out)
        self.assertIn(aa.DEFAULT_ARM, out)   # the arm that was refused is named
        self.assertIn("time-bounded", out)   # it is a window, not a terminal refusal
        self.assertIn("retry after the 120 s grace window", out)
        self.assertNotIn("TARGET", out)

    def test_body_less_409_falls_back_to_the_generic_line(self):
        item = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "p1"}
        rc, out, _ = self._run(item, post=_conflict())
        self.assertEqual(rc, 1)
        self.assertIn("LOST:", out)
        self.assertNotIn("ITEM_CLOSED:", out)
        # ⚠️ This branch fires on a code the arm could not read at all, so it
        # carries strictly LESS evidence than ITEM_CLOSED carries — and it used
        # to assert "already answered or no longer open", two specific causes
        # drawn from zero information. It must now say it cannot tell which.
        self.assertIn("cannot read", out)
        self.assertIn("cannot say whether", out)
        self.assertNotIn("already answered or no longer open", out)
        self.assertNotIn("ALREADY_ANSWERED:", out)

    def test_unknown_code_falls_back_to_the_generic_line(self):
        item = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "p1"}
        rc, out, _ = self._run(item, post=_conflict("VALIDATION_ERROR"))
        self.assertEqual(rc, 1)
        self.assertIn("LOST:", out)
        self.assertNotIn("ITEM_CLOSED:", out)
        self.assertNotIn("ALREADY_ANSWERED:", out)

    def test_non_object_body_falls_back_to_the_generic_line(self):
        # `{"error": ...}` is the store's shape, but nothing guarantees a proxy or
        # a future store keeps it, so a list or a string body must not raise.
        item = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "p1"}
        err = urllib.error.HTTPError(
            "u", 409, "conflict", {}, io.BytesIO(b'["not", "an", "object"]')
        )
        rc, out, _ = self._run(item, post=err)
        self.assertEqual(rc, 1)
        self.assertIn("LOST:", out)

    def test_truncated_body_falls_back_instead_of_raising(self):
        # A 409 whose body is cut short against its Content-Length is what a proxy
        # or a mid-body reset produces. http.client.IncompleteRead is neither a
        # ValueError nor an OSError, so without it in the handler's tuple the arm
        # raises where the caller expects a label -- a path the pre-fix arm could
        # not reach at all, because it never read the 409 body.
        item = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "p1"}

        class _Truncated(io.BytesIO):
            def read(self, *args, **kwargs):
                raise http.client.IncompleteRead(b'{"error":')

        err = urllib.error.HTTPError("u", 409, "conflict", {}, _Truncated())
        rc, out, _ = self._run(item, post=err)
        self.assertEqual(rc, 1)
        self.assertIn("LOST:", out)

    def test_item_closed_on_a_permission_card_never_delivers(self):
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status"}
        rc, out, _ = self._run(item, post=_conflict("ITEM_CLOSED"), decision="allow")
        self.assertEqual(rc, 1)
        self.assertIn("ITEM_CLOSED:", out)
        self.assertIn("do not deliver", out)
        self.assertNotIn("DELIVERY", out)

    def test_already_answered_on_a_permission_card_never_delivers(self):
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status"}
        rc, out, _ = self._run(item, post=_conflict("ALREADY_ANSWERED"), decision="allow")
        self.assertEqual(rc, 1)
        self.assertIn("ALREADY_ANSWERED:", out)
        self.assertIn("do not deliver", out)
        self.assertNotIn("DELIVERY", out)

    def test_manager_tier_answer_grace_on_a_permission_card_never_delivers(self):
        # The live symptom: a manager answering a tier-manager permission card
        # inside the 120 s window got `LOST:`, read as a dead card. It is a
        # time-bounded hold, so the line must say so and must not deliver.
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": "Bash: git status"}
        rc, out, _ = self._run(item, post=_conflict("MANAGER_TIER_ANSWER_GRACE"), decision="allow")
        self.assertEqual(rc, 1)
        self.assertIn("MANAGER_TIER_ANSWER_GRACE:", out)
        self.assertIn("do not deliver", out)
        self.assertNotIn("LOST:", out)
        self.assertNotIn("DELIVERY", out)

    def test_ack_item_is_still_refused(self):
        rc, out, posted = self._run(
            {"item_id": "i1", "answer_mechanism": "ack", "producer_id": "p1"}
        )
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out)
        posted.assert_not_called()

    def test_arm_session_reaches_the_body(self):
        item = {"answer_mechanism": "message", "producer_id": "p1"}
        with mock.patch.object(aa, "resolved_session_id", return_value="sess-9"):
            rc, _, posted = self._run(item, post=lambda *_: {"answered_at": "t", "answered_by": "arm"})
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.args[2], "sess-9")

    def test_unknown_session_is_reported_not_silent(self):
        item = {"answer_mechanism": "message", "producer_id": "p1"}
        with mock.patch.object(aa, "resolved_session_id", return_value=""):
            rc, out, _ = self._run(item, post=lambda *_: {"answered_at": "t", "answered_by": "arm"})
        self.assertEqual(rc, 0)
        self.assertIn("RESOLVED_BY: unknown", out)


class PermissionTierGateTest(unittest.TestCase):
    """A lower tier must not settle an operator-tier prompt — the SC3 breach.

    The card's payload is classified with the SAME classifier `attention-placement.py` uses,
    so "operator" means one thing in the gate and in the measurement. Fail closed: a payload
    naming no tool reads as `operator`, exactly as the measurement reads it.
    """

    REG = [_session("p1", "Asker")]
    # `kill <pid>` is an operator-only form (service-restart) — the breach the gate exists for.
    OPERATOR_PAYLOAD = "Bash: kill 6138"
    MANAGER_PAYLOAD = "Bash: git status"

    def _run(self, payload, by="manager", decision="allow"):
        item = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
                "payload": payload}
        out = io.StringIO()
        with mock.patch.object(aa, "fetch_item", return_value=item), \
             mock.patch.object(aa, "post_answer",
                               return_value={"answered_at": "t", "answered_by": by}) as posted, \
             mock.patch.object(aa, "fetch_delivery",
                               return_value={"status": "delivered", "carrier": "c"}), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", tempfile.mkdtemp()), \
             mock.patch.object(aa, "_sleep", lambda _s: None):
            rc = aa.cmd_answer("i1", by, self.REG, out=out, decision=decision)
        return rc, out.getvalue(), posted

    def test_manager_cannot_answer_an_operator_tier_card(self):
        rc, out, posted = self._run(self.OPERATOR_PAYLOAD, by="manager")
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out)
        self.assertIn("operator tier:", out)
        posted.assert_not_called()

    def test_supervisor_arm_cannot_answer_an_operator_tier_card(self):
        rc, out, posted = self._run(self.OPERATOR_PAYLOAD, by="supervisor")
        self.assertEqual(rc, 2)
        self.assertIn("operator tier:", out)
        posted.assert_not_called()

    def test_hand_built_arm_cannot_answer_an_operator_tier_card(self):
        rc, out, posted = self._run(self.OPERATOR_PAYLOAD, by="Every Live Session Has One Keeper")
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out)
        posted.assert_not_called()

    def test_operator_arm_may_answer_an_operator_tier_card(self):
        rc, out, posted = self._run(self.OPERATOR_PAYLOAD, by="operator")
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED:", out)
        posted.assert_called_once()

    def test_attention_next_arm_may_answer_an_operator_tier_card(self):
        rc, out, posted = self._run(self.OPERATOR_PAYLOAD, by="supervisor:attention-next")
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED:", out)
        posted.assert_called_once()

    def test_board_arm_may_answer_an_operator_tier_card(self):
        rc, out, posted = self._run(self.OPERATOR_PAYLOAD, by="attention-board")
        self.assertEqual(rc, 0)
        posted.assert_called_once()

    def test_manager_tier_card_is_still_answerable_by_a_manager(self):
        rc, out, posted = self._run(self.MANAGER_PAYLOAD, by="manager")
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED:", out)
        posted.assert_called_once()

    def test_allowlist_tier_card_is_still_answerable(self):
        rc, out, posted = self._run("Bash: ls", by="manager")
        self.assertEqual(rc, 0)
        posted.assert_called_once()

    def test_payload_naming_no_tool_reads_as_operator(self):
        rc, out, posted = self._run(None, by="manager")
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out)
        posted.assert_not_called()

    def test_unreadable_classifier_fails_closed(self):
        with mock.patch.object(aa, "_load_permission_tier", side_effect=RuntimeError("boom")):
            self.assertEqual(aa.permission_tier_refusal({"payload": self.MANAGER_PAYLOAD}, "manager"),
                             "tier unreadable — an operator-tier card may not be answered by a non-operator arm")

    def test_operator_arm_is_exempt_from_the_tier_read(self):
        # The operator's own surface must answer an operator-tier card even if the classifier
        # is unreadable — the exemption is checked before the classifier is ever loaded.
        with mock.patch.object(aa, "_load_permission_tier", side_effect=RuntimeError("boom")):
            self.assertEqual(aa.permission_tier_refusal({"payload": self.OPERATOR_PAYLOAD}, "operator"), "")


class AnswerContentTest(unittest.TestCase):
    """`--answer-text`: content answers are gated — every carrier voices them as the operator."""

    REG = [_session("p1", "Asker")]
    ITEM = {"item_id": "i1", "answer_mechanism": "message", "producer_id": "11111111-2222-4333-8444-555555555555"}

    def _run(self, status="delivered", post=None, answerer="operator", by="arm", enabled=True):
        out = io.StringIO()
        state = tempfile.mkdtemp()
        delivery = {"item_id": "i1", "status": status, "carrier": "watcher:attention-watcher"}
        if post is None:
            post = lambda *_a, **_k: {"answered_at": "t", "answered_by": by}
        with mock.patch.object(aa, "fetch_item", return_value=self.ITEM), \
             mock.patch.object(aa, "post_answer", side_effect=post) as posted, \
             mock.patch.object(aa, "fetch_delivery", return_value=delivery), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", state), \
             mock.patch.object(aa, "resolved_session_id", return_value="mgr-1"), \
             mock.patch.object(aa, "picks_enabled", return_value=enabled), \
             mock.patch.object(aa, "_sleep", lambda _s: None):
            rc = aa.cmd_answer("i1", by, self.REG, out=out, answer_text="go", answerer=answerer)
        return rc, out.getvalue(), posted, state

    def assertRefused(self, fragment, **kw):
        rc, out, posted, _ = self._run(**kw)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out)
        self.assertIn(fragment, out)
        posted.assert_not_called()

    def test_refused_while_picks_are_disabled(self):
        self.assertRefused("PICK_ANSWERING_ENABLED is false", enabled=False)

    def test_real_flag_is_on(self):
        self.assertTrue(aa.picks_enabled())

    def test_manager_answer_posts_its_answerer(self):
        rc, out, posted, state = self._run(answerer="manager")
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.kwargs["answer"],
                         {"kind": "text", "value": "go", "answerer": "manager"})
        with open(os.path.join(state, self.ITEM["producer_id"] + ".answer.json")) as fh:
            self.assertEqual(json.load(fh)["answerer_kind"], "manager")

    def test_gate_answerer_arm_answers_as_manager(self):
        rc, _, posted, _ = self._run(by=aa.GATE_ANSWERER_ARM, answerer="manager")
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.kwargs["answer"]["answerer"], "manager")

    def test_gate_answerer_arm_is_refused_as_operator(self):
        self.assertRefused("gate answerer", by=aa.GATE_ANSWERER_ARM, answerer="operator")

    def test_answerer_has_no_default(self):
        self.assertRefused("explicit --answerer", answerer="")

    def test_unknown_answerer_is_refused(self):
        self.assertRefused("explicit --answerer", answerer="boss")

    def test_operator_relay_content_reaches_the_body_and_no_target_is_printed(self):
        rc, out, posted, state = self._run()
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.kwargs["answer"],
                         {"kind": "text", "value": "go", "answerer": "operator"})
        self.assertIn("DELIVERY: delivered", out)
        self.assertNotIn("TARGET", out)
        with open(os.path.join(state, self.ITEM["producer_id"] + ".answer.json")) as fh:
            self.assertEqual(json.load(fh)["answerer_kind"], "operator")

    def test_undelivered_content_exits_3(self):
        rc, out, _, _ = self._run(status="failed")
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertIn("NOT_DELIVERED", out)

    def test_lost_race_never_delivers(self):
        err = urllib.error.HTTPError("u", 409, "conflict", {}, None)
        rc, out, _, _ = self._run(post=err)
        self.assertEqual(rc, 1)
        self.assertNotIn("TARGET", out)

    def test_answer_rides_in_the_post_body(self):
        captured = {}

        class _Resp:
            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

            def read(self):
                return b"{}"

        def _urlopen(req, timeout=None):
            captured["body"] = json.loads(req.data.decode())
            return _Resp()

        with mock.patch.object(aa.urllib.request, "urlopen", _urlopen):
            aa.post_answer("i1", "arm", "", "", {"kind": "text", "value": "x"})
        self.assertEqual(captured["body"], {"answered_by": "arm", "answer": {"kind": "text", "value": "x"}})


class ResolvedSessionIdTest(unittest.TestCase):
    def test_reads_the_session_env(self):
        self.assertEqual(aa.resolved_session_id({"CLAUDE_CODE_SESSION_ID": "s1"}), "s1")

    def test_missing_env_is_blank(self):
        self.assertEqual(aa.resolved_session_id({}), "")


class PostAnswerBodyTest(unittest.TestCase):
    """The body the store actually receives -- asserted, not assumed."""

    def _body(self, *args):
        captured = {}

        class _Resp:
            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

            def read(self):
                return b"{}"

        def _urlopen(req, timeout=None):
            captured["body"] = json.loads(req.data.decode())
            return _Resp()

        with mock.patch.object(aa.urllib.request, "urlopen", _urlopen):
            aa.post_answer(*args)
        return captured["body"]

    def test_resolved_by_rides_beside_answered_by(self):
        self.assertEqual(
            self._body("i1", "arm", "sess-9"),
            {"answered_by": "arm", "resolved_by": "sess-9"},
        )

    def test_blank_resolved_by_is_omitted_not_sent_empty(self):
        body = self._body("i1", "arm", "")
        self.assertEqual(body, {"answered_by": "arm"})
        self.assertNotIn("resolved_by", body)

    def test_decision_rides_beside_answered_by(self):
        self.assertEqual(
            self._body("i1", "arm", "sess-9", "allow"),
            {"answered_by": "arm", "resolved_by": "sess-9", "decision": "allow"},
        )

    def test_blank_decision_is_omitted_not_sent_empty(self):
        # The same rule as resolved_by, and it matters more: the schema adds no
        # write-time rejection for an omitted decision, so a "" here would store
        # a *present* field holding no verdict rather than an absent one.
        body = self._body("i1", "arm", "sess-9", "")
        self.assertEqual(body, {"answered_by": "arm", "resolved_by": "sess-9"})
        self.assertNotIn("decision", body)


class AttemptBodyTest(unittest.TestCase):
    """The attempt record names the carrier and what it observed."""

    def _post(self, item_id, carrier, outcome):
        captured = {}

        class _Resp:
            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

            def read(self):
                return b"{}"

        def _urlopen(req, timeout=None):
            captured["url"] = req.full_url
            captured["method"] = req.get_method()
            captured["body"] = json.loads(req.data.decode())
            return _Resp()

        with mock.patch.object(aa.urllib.request, "urlopen", _urlopen):
            aa.post_attempt(item_id, carrier, outcome)
        return captured

    def test_body_names_the_carrier_and_the_outcome(self):
        captured = self._post("i1", "supervisor:attention-next", "delivered")
        self.assertEqual(
            captured["body"],
            {"carrier": "supervisor:attention-next", "outcome": "delivered"},
        )

    def test_posts_to_the_attempt_endpoint(self):
        captured = self._post("i1", "arm", "failed")
        self.assertTrue(captured["url"].endswith("/api/1.0/attention/i1/attempt"))
        self.assertEqual(captured["method"], "POST")

    def test_a_failure_is_recorded_as_failed_not_dropped(self):
        # The trail's whole point: "a carrier looked and could not deliver" must
        # be recorded, or it is indistinguishable from "no carrier ever looked".
        captured = self._post("i1", "arm", "failed")
        self.assertEqual(captured["body"]["outcome"], "failed")


class AttemptOutcomeGateTest(unittest.TestCase):
    """cmd_attempt refuses an unobserved outcome rather than defaulting it."""

    def test_refuses_an_empty_outcome_without_posting(self):
        with mock.patch.object(aa, "post_attempt") as posted:
            out = io.StringIO()
            code = aa.cmd_attempt("i1", "arm", "", out=out)
        self.assertEqual(code, 1)
        posted.assert_not_called()
        self.assertIn("REFUSED", out.getvalue())

    def test_refuses_an_unknown_outcome_without_posting(self):
        with mock.patch.object(aa, "post_attempt") as posted:
            out = io.StringIO()
            code = aa.cmd_attempt("i1", "arm", "maybe", out=out)
        self.assertEqual(code, 1)
        posted.assert_not_called()

    def test_records_a_delivered_outcome(self):
        with mock.patch.object(aa, "post_attempt") as posted:
            out = io.StringIO()
            code = aa.cmd_attempt("i1", "arm", "delivered", out=out)
        self.assertEqual(code, 0)
        posted.assert_called_once_with("i1", "arm", "delivered")
        self.assertIn("ATTEMPT: i1 delivered by arm", out.getvalue())


class PermissionDeliveryTruthTest(unittest.TestCase):
    """A permission answer claims only the delivery the store observed.

    The CLI only POSTs the verdict; the spawning server's poller settles the
    park and records the attempt. The pre-fix arm printed `ANSWERED` and an
    unconditional `DELIVERY: supervisor poll` line and exited 0 whatever
    happened next — measured 2026-11-05, a manager read that as answered while
    the worker stayed parked (`wrapper holds no question for session …`).
    """

    ITEM = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": "p1",
            "payload": "Bash: git status"}
    POSTED = {"answered_at": "t", "answered_by": "arm"}

    def _run(self, reports, wait=35.0, poll=1.0, posted=None):
        """Answer `allow` while the store's delivery report walks `reports`.

        Each entry is a report dict, or an exception the read raises. The last
        entry repeats, and a fake clock advances one `poll` per read, so the
        bounded wait is exercised without sleeping. There is no re-poll: a
        post-answer `failed`/`held` is reported immediately. `posted` overrides
        the POST response so a test can pin a parseable `answered_at` for the
        pre-answer guard.
        """
        posted = self.POSTED if posted is None else posted
        seq = list(reports)
        reads = []
        timeouts = []
        clock = [0.0]

        def fetch(item_id, timeout=None):
            reads.append(item_id)
            timeouts.append(timeout)
            entry = seq.pop(0) if len(seq) > 1 else seq[0]
            if isinstance(entry, Exception):
                raise entry
            return entry

        def sleep(seconds):
            clock[0] += seconds

        out = io.StringIO()
        with mock.patch.object(aa, "fetch_item", return_value=self.ITEM), \
             mock.patch.object(aa, "post_answer", return_value=posted), \
             mock.patch.object(aa, "fetch_delivery", side_effect=fetch), \
             mock.patch.object(aa, "_sleep", sleep), \
             mock.patch.object(aa, "_clock", lambda: clock[0]), \
             mock.patch.object(aa, "DELIVERY_WAIT_SECONDS", wait), \
             mock.patch.object(aa, "DELIVERY_POLL_SECONDS", poll):
            rc = aa.cmd_answer("i1", "arm", [], out=out, decision="allow")
        self.timeouts = timeouts
        return rc, out.getvalue(), reads

    def test_delivered_reports_the_observed_delivery(self):
        rc, out, _ = self._run([{"status": "delivered", "carrier": "supervisor:attention-poll"}])
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: i1", out)
        self.assertIn("DELIVERY: delivered by supervisor:attention-poll", out)
        self.assertNotIn("NOT_DELIVERED", out)
        # The pre-fix line stated a route and checked nothing; it must be gone.
        self.assertNotIn("no session to send to", out)

    def test_delivery_landing_after_a_few_polls_is_waited_for(self):
        rc, out, reads = self._run([
            {"status": "never_attempted"},
            {"status": "never_attempted"},
            {"status": "delivered", "carrier": "supervisor:attention-poll"},
        ])
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: i1", out)
        self.assertEqual(len(reads), 3)

    def test_failed_attempt_is_not_answered(self):
        # The bdc2f1ed shape: a poller owned the item and the wrapper held no
        # question, so it recorded `failed`. A post-answer `failed` is reported
        # at once — there is no re-poll, so nothing here can stall the caller
        # past the bound it was told about.
        rc, out, _ = self._run([{"status": "failed", "carrier": "supervisor:attention-poll"}])
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertNotIn("ANSWERED:", out)
        self.assertIn("RECORDED: i1", out)
        self.assertIn("NOT_DELIVERED: failed by supervisor:attention-poll", out)

    def test_held_attempt_is_not_answered(self):
        rc, out, _ = self._run([{"status": "held", "carrier": "supervisor:attention-poll"}])
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertNotIn("ANSWERED:", out)
        self.assertIn("NOT_DELIVERED: held by supervisor:attention-poll", out)

    def test_no_attempt_within_the_bound_is_a_failure_not_a_success(self):
        # ⚠️ The third state must never read as success: a wait that times out
        # and exits 0 is the pre-fix bug on a different clock.
        rc, out, reads = self._run([{"status": "never_attempted"}], wait=35.0, poll=1.0)
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertNotIn("ANSWERED:", out)
        self.assertIn("RECORDED: i1", out)
        self.assertIn("UNCONFIRMED: never_attempted", out)
        self.assertGreaterEqual(len(reads), 35)

    def test_unreadable_report_is_unconfirmed(self):
        # Same guard as restart-precheck.py: a report without `status` decides nothing.
        rc, out, _ = self._run([{"item_id": "i1"}], wait=3.0)
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertNotIn("ANSWERED:", out)
        self.assertIn("UNCONFIRMED: delivery report unreadable", out)

    def test_an_unreadable_read_then_a_delivered_one_still_succeeds(self):
        # The recovery path the wait most depends on: a failed read resets
        # status/reason but must keep polling rather than give up.
        rc, out, reads = self._run([
            urllib.error.URLError("refused"),
            {"status": "delivered", "carrier": "supervisor:attention-poll"},
        ])
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: i1", out)
        self.assertIn("DELIVERY: delivered by supervisor:attention-poll", out)
        self.assertEqual(len(reads), 2)

    def test_a_pre_answer_held_is_ignored_and_the_later_delivery_wins(self):
        # The measured 2026-11-29 shape: the settle arm wrote `held` by
        # `tier-manager` while the gate was OPEN, the manager answered at
        # 01:12:52, and the carrier delivered at 01:12:54. Reading the first
        # terminal report returned the pre-answer `held` as the outcome
        # (`NOT_DELIVERED: held by tier-manager`, rc 3) two seconds before the
        # answer actually landed. The guard must skip it and observe `delivered`.
        posted = {"answered_at": "2026-11-29T01:12:52+00:00", "answered_by": "arm"}
        rc, out, reads = self._run([
            {"status": "held", "carrier": "tier-manager",
             "attempted_at": "2026-11-29T01:12:50+00:00"},
            {"status": "delivered", "carrier": "supervisor:attention-poll",
             "attempted_at": "2026-11-29T01:12:54+00:00"},
        ], posted=posted)
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: i1", out)
        self.assertIn("DELIVERY: delivered by supervisor:attention-poll", out)
        self.assertNotIn("NOT_DELIVERED", out)
        self.assertGreaterEqual(len(reads), 2)

    def test_only_a_pre_answer_held_within_the_bound_is_unconfirmed(self):
        # No post-answer report ever arrives: the honest verdict is UNCONFIRMED,
        # never a false NOT_DELIVERED naming the settle arm's pre-answer hold.
        posted = {"answered_at": "2026-11-29T01:12:52+00:00", "answered_by": "arm"}
        rc, out, _ = self._run([
            {"status": "held", "carrier": "tier-manager",
             "attempted_at": "2026-11-29T01:12:50+00:00"},
        ], wait=3.0, poll=1.0, posted=posted)
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertNotIn("ANSWERED:", out)
        self.assertNotIn("NOT_DELIVERED", out)
        self.assertIn("UNCONFIRMED: only a pre-answer report so far", out)

    def test_a_post_answer_held_still_reports_not_delivered(self):
        # A hold written AFTER the answer is a real carrier outcome and must
        # still be reported — the guard skips only pre-answer reports.
        posted = {"answered_at": "2026-11-29T01:12:52+00:00", "answered_by": "arm"}
        rc, out, _ = self._run([
            {"status": "held", "carrier": "tier-manager",
             "attempted_at": "2026-11-29T01:12:55+00:00"},
        ], posted=posted)
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertIn("NOT_DELIVERED: held by tier-manager", out)

    def test_every_read_is_clamped_to_the_budget_that_is_left(self):
        # The printed bound must be the enforced one: a read allowed its full
        # STORE_TIMEOUT could overshoot DELIVERY_WAIT_SECONDS.
        self._run([{"status": "never_attempted"}], wait=5.0, poll=1.0)
        self.assertTrue(self.timeouts)
        self.assertLessEqual(max(self.timeouts), 5.0)
        self.assertLess(self.timeouts[-1], 2.0)

    def test_unreachable_report_is_unconfirmed(self):
        rc, out, _ = self._run([urllib.error.URLError("refused")], wait=3.0)
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertNotIn("ANSWERED:", out)
        self.assertIn("UNCONFIRMED: delivery report unreadable", out)
        self.assertIn("refused", out)

    def test_delivered_and_undelivered_outputs_are_distinguishable(self):
        _, delivered, _ = self._run([{"status": "delivered", "carrier": "c"}])
        _, failed, _ = self._run([{"status": "failed", "carrier": "c"}])
        delivered_lines = {line.split(":", 1)[0] for line in delivered.splitlines()}
        failed_lines = {line.split(":", 1)[0] for line in failed.splitlines()}
        self.assertIn("ANSWERED", delivered_lines - failed_lines)
        self.assertIn("NOT_DELIVERED", failed_lines - delivered_lines)

    def test_default_wait_outlasts_the_idle_poll_interval(self):
        # server/attention-poll.mjs reads at idleIntervalMs = 30000 when nothing
        # is open; an answer landing then is picked up up to 30 s later, so a
        # shorter bound would call a slow-but-working delivery unconfirmed.
        self.assertGreater(aa.DELIVERY_WAIT_SECONDS, 30.0)

    def test_wait_is_overridable_from_the_environment(self):
        self.assertEqual(aa.delivery_wait_seconds({"ATTENTION_DELIVERY_WAIT": "5"}), 5.0)
        self.assertEqual(aa.delivery_wait_seconds({}), aa.DEFAULT_DELIVERY_WAIT_SECONDS)

    def test_non_finite_wait_falls_back_instead_of_hanging(self):
        # ⚠️ A `nan` deadline makes `_clock() >= deadline` permanently False, so
        # the loop would never exit; `inf` blocks for ever. Neither may parse.
        for raw in ("nan", "inf", "-inf", "Infinity"):
            with self.subTest(raw=raw):
                self.assertEqual(
                    aa.delivery_wait_seconds({"ATTENTION_DELIVERY_WAIT": raw}),
                    aa.DEFAULT_DELIVERY_WAIT_SECONDS,
                )

    def test_non_positive_wait_falls_back(self):
        for raw in ("0", "-5"):
            with self.subTest(raw=raw):
                self.assertEqual(
                    aa.delivery_wait_seconds({"ATTENTION_DELIVERY_WAIT": raw}),
                    aa.DEFAULT_DELIVERY_WAIT_SECONDS,
                )

    def test_oversized_wait_is_clamped(self):
        self.assertEqual(
            aa.delivery_wait_seconds({"ATTENTION_DELIVERY_WAIT": "999999"}),
            aa.MAX_DELIVERY_WAIT_SECONDS,
        )

    def test_a_nan_wait_cannot_make_the_command_hang(self):
        # The end-to-end shape of the MAJOR: with a nan bound the pre-fix loop
        # never returned. The clamp is what makes this terminate.
        seq = [{"status": "never_attempted"}]
        reads, clock = [], [0.0]
        out = io.StringIO()

        def fetch(item_id, timeout=None):
            reads.append(item_id)
            return seq[0]

        with mock.patch.object(aa, "fetch_item", return_value={"item_id": "i1", "answer_mechanism": "permission",
                                                               "payload": "Bash: git status"}), \
             mock.patch.object(aa, "post_answer", return_value={"answered_at": "t", "answered_by": "a"}), \
             mock.patch.object(aa, "fetch_delivery", side_effect=fetch), \
             mock.patch.object(aa, "_sleep", lambda s: clock.__setitem__(0, clock[0] + s)), \
             mock.patch.object(aa, "_clock", lambda: clock[0]), \
             mock.patch.object(aa, "DELIVERY_WAIT_SECONDS",
                               aa.delivery_wait_seconds({"ATTENTION_DELIVERY_WAIT": "nan"})), \
             mock.patch.object(aa, "DELIVERY_POLL_SECONDS", 1.0):
            rc = aa.cmd_answer("i1", "arm", [], out=out, decision="allow")
        self.assertEqual(rc, aa.EXIT_NOT_DELIVERED)
        self.assertIn("UNCONFIRMED:", out.getvalue())


class FetchDeliveryTest(unittest.TestCase):
    def test_reads_the_attempt_endpoint(self):
        captured = {}

        class _Resp(io.BytesIO):
            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

        def _urlopen(url, timeout=None):
            captured["url"] = url
            return _Resp(json.dumps({"item_id": "i1", "status": "delivered"}).encode())

        with mock.patch.object(aa.urllib.request, "urlopen", _urlopen):
            report = aa.fetch_delivery("i1")
        self.assertTrue(captured["url"].endswith("/api/1.0/attention/i1/attempt"))
        self.assertEqual(report["status"], "delivered")


class MirrorCardLookup(unittest.TestCase):
    """An answer given on a Stop-hook MIRROR card must reach the waiting session.

    A mirror is a gate the EVENT LOG holds and the STORE never carried — the class
    `who-needs-me.py`'s `board_missing_gates()` returns. So `fetch_item()` 404s on the
    mirror's id, and on unfixed code that exception escapes `cmd_answer` before any
    TARGET is printed: the operator's approve lands nowhere and the session keeps
    waiting.

    ⚠️ The fixtures use the shapes the hook ACTUALLY writes — an open line carrying
    `type: "open"` + `kind`, and a close line carrying `closed_by` and no `type`
    (`~/.claude/hooks/attention-log.py`). A one-line `{item_id, session_id, kind}` record
    is a shape production never emits, so it cannot express a closed card and would pin
    the bug rather than catch it.
    """

    SID = "3f9c1a2b-4d5e-4f60-8a7b-1c2d3e4f5a6b"

    def setUp(self):
        self.state = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.state, True)
        self.registry = [{"sessionId": self.SID, "name": "claude-1f"}]

    def _write(self, *records):
        # Filename matches the record's session_id, as every real log does.
        path = os.path.join(self.state, f"{self.SID}.events.jsonl")
        with open(path, "w", encoding="utf-8") as f:
            for rec in records:
                f.write(json.dumps(rec) + "\n")

    def _open(self, item_id="mirror-1", kind="question"):
        return {"type": "open", "item_id": item_id, "session_id": self.SID,
                "kind": kind, "event": "Stop", "ts": 1}

    def _close(self, item_id="mirror-1"):
        return {"item_id": item_id, "session_id": self.SID,
                "closed_by": "UserPromptSubmit", "ts": 2}

    def _answer(self, item_id, err=None):
        out = io.StringIO()
        err = err or urllib.error.HTTPError("u", 404, "Not Found", {}, None)
        with mock.patch.object(aa, "fetch_item", side_effect=err), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", self.state), \
             mock.patch.object(aa, "write_answer_marker") as marked:
            rc = aa.cmd_answer(item_id, "operator", self.registry, out)
        return rc, out.getvalue(), marked

    def test_answering_a_mirror_id_routes_to_the_producing_session(self):
        self._write(self._open())
        rc, text, marked = self._answer("mirror-1")
        self.assertEqual(rc, 0, text)
        self.assertIn("TARGET: claude-1f", text)
        # The marker the store path writes, so the close line carries who answered.
        self.assertEqual(marked.call_args[0][0], self.SID)

    def test_a_closed_mirror_is_refused_not_routed(self):
        # The store path has a compare-and-set for this; the mirror path has none, so
        # the fold is the only guard.
        self._write(self._open(), self._close())
        rc, text, _ = self._answer("mirror-1")
        self.assertEqual(rc, 1, text)
        self.assertIn("FAILED:", text)
        self.assertNotIn("TARGET:", text)

    def test_a_permission_mirror_is_refused(self):
        # A relay cannot release another session's parked gate — that is permission
        # laundering, and this arm cannot record a verdict anywhere.
        self._write(self._open(kind="permission"))
        rc, text, _ = self._answer("mirror-1")
        self.assertEqual(rc, 2, text)
        self.assertIn("REFUSED:", text)
        self.assertNotIn("TARGET:", text)

    def test_an_idle_record_is_not_a_gate(self):
        self._write(self._open(kind="idle"))
        rc, text, _ = self._answer("mirror-1")
        self.assertEqual(rc, 1, text)
        self.assertNotIn("TARGET:", text)

    def test_a_close_in_another_log_file_still_closes_the_card(self):
        # The fold is global, not per-file — `who-needs-me.load_events()` folds per file,
        # so a "harmonize with load_events" refactor would restore the routed-closed-card
        # bug with every other test still green. This pins the cross-file case.
        other = "8d2e4c3a-5f61-4a72-9b83-2d3e4f5a6b7c"
        self._write(self._open())
        with open(os.path.join(self.state, f"{other}.events.jsonl"), "w", encoding="utf-8") as f:
            f.write(json.dumps({"item_id": "mirror-1", "session_id": other,
                                "closed_by": "UserPromptSubmit", "ts": 3}) + "\n")
        rc, text, _ = self._answer("mirror-1")
        self.assertEqual(rc, 1, text)
        self.assertNotIn("TARGET:", text)

    def test_an_undeliverable_producer_writes_no_marker(self):
        # The marker asserts an answer landed. A session that has exited cannot receive
        # one, so writing it would attribute a question nobody answered.
        self._write(self._open())
        out = io.StringIO()
        not_found = urllib.error.HTTPError("u", 404, "Not Found", {}, None)
        with mock.patch.object(aa, "fetch_item", side_effect=not_found), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", self.state), \
             mock.patch.object(aa, "write_answer_marker") as marked:
            rc = aa.cmd_answer("mirror-1", "operator", [], out)
        self.assertEqual(rc, 0, out.getvalue())
        self.assertIn("UNDELIVERABLE:", out.getvalue())
        # Nothing was recorded and nothing will be delivered, so the branch must not
        # claim the card was answered.
        self.assertNotIn("ANSWERED:", out.getvalue())
        marked.assert_not_called()

    def test_a_mirror_attempt_404_reports_the_delivery_not_a_failure(self):
        # The command runs this step unconditionally after a delivery, so a 404 here
        # would report a delivery that happened as a failed attempt.
        #
        # ⚠️ The record is CLOSED, which is the normal case: the session's next turn
        # clears the card before this leg runs. A gate-only check would re-raise FAILED
        # for a delivery that succeeded.
        self._write(self._open(), self._close())
        out = io.StringIO()
        not_found = urllib.error.HTTPError("u", 404, "Not Found", {}, None)
        with mock.patch.object(aa, "post_attempt", side_effect=not_found), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", self.state):
            rc = aa.cmd_attempt("mirror-1", "operator", "delivered", out)
        self.assertEqual(rc, 0, out.getvalue())
        # The suffix, not the prefix: "ATTEMPT: mirror-1 delivered" is a prefix of BOTH
        # messages, so it would pass on a handler that swallowed the 404 and fell through.
        self.assertIn("mirror card — no store record", out.getvalue())

    def test_a_404_for_an_id_that_is_not_a_mirror_still_raises(self):
        # An older store has no /attempt endpoint; `commands/attention-next.md` documents
        # that as "a missing endpoint, not a failed delivery" and expects FAILED. Only a
        # real mirror card may be swallowed.
        out = io.StringIO()
        not_found = urllib.error.HTTPError("u", 404, "Not Found", {}, None)
        with mock.patch.object(aa, "post_attempt", side_effect=not_found), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", self.state):
            with self.assertRaises(urllib.error.HTTPError):
                aa.cmd_attempt("not-a-mirror", "operator", "delivered", out)

    def test_a_non_404_attempt_error_still_raises(self):
        out = io.StringIO()
        boom = urllib.error.HTTPError("u", 500, "Server Error", {}, None)
        with mock.patch.object(aa, "post_attempt", side_effect=boom):
            with self.assertRaises(urllib.error.HTTPError):
                aa.cmd_attempt("x", "operator", "delivered", out)

    def test_an_id_in_neither_store_nor_log_fails_loudly(self):
        self._write(self._open(item_id="other"))
        rc, text, _ = self._answer("nowhere")
        self.assertEqual(rc, 1, text)
        self.assertIn("FAILED:", text)

    def test_a_non_404_store_error_does_not_fall_back_to_the_log(self):
        self._write(self._open())
        rc, text, _ = self._answer(
            "mirror-1", err=urllib.error.HTTPError("u", 500, "Server Error", {}, None)
        )
        self.assertEqual(rc, 1, text)
        self.assertIn("FAILED: store returned 500", text)
        self.assertNotIn("TARGET:", text)


class DismissTest(unittest.TestCase):
    """The dismiss verb retires a card without answering it.

    Unlike the board's `skip` it stores no answer, so a dismissed card is not
    recorded as a decline the operator never gave. `closed` is terminal, so a
    second dismiss is a non-zero exit, not a silent no-op.
    """

    def test_dismiss_posts_close_and_prints(self):
        out = io.StringIO()
        with mock.patch.object(aa, "post_close", return_value={}) as post:
            rc = aa.cmd_dismiss("item-1", "arm-1", out=out)
        post.assert_called_once_with("item-1", "arm-1")
        self.assertEqual(rc, 0)
        self.assertIn("DISMISSED: item-1", out.getvalue())

    def test_main_routes_dismiss(self):
        with mock.patch.object(aa, "post_close", return_value={}) as post:
            rc = aa.main(["dismiss", "item-9", "--by", "arm-9"])
        post.assert_called_once_with("item-9", "arm-9")
        self.assertEqual(rc, 0)

    def test_already_closed_is_nonzero(self):
        with mock.patch.object(aa, "post_close", side_effect=_conflict("ITEM_CLOSED")):
            rc = aa.main(["dismiss", "item-2"])
        self.assertEqual(rc, 1)

    def test_unreachable_store_is_nonzero(self):
        with mock.patch.object(
            aa, "post_close", side_effect=urllib.error.URLError("refused")
        ):
            rc = aa.main(["dismiss", "item-3"])
        self.assertEqual(rc, 1)


class OperatorReservedPickTest(unittest.TestCase):
    """A message-class pick carrying an operator-reserved form/action is not a lower arm's.

    Measured 2026-12-02 on two live cards: `you run:` payloads, `options: ["done","not now"]`,
    zero recommended, both answered by a goal manager through `--by manager --answer-text …`.
    Nothing on the message branch refused it — `permission_tier_refusal` runs only on the
    permission branch, and `answer_text_refusal` guards the provenance claim, not the tier.
    These specs pin the narrow rule that closes it without closing routine pick answering.
    """

    REG = [_session("p1", "Asker")]
    ITEM = {"item_id": "i1", "answer_mechanism": "message",
            "producer_id": "11111111-2222-4333-8444-555555555555",
            "options": [{"label": "done", "recommended": False},
                        {"label": "not now", "recommended": False}]}
    HANDOVER = "you run: reply `resume` — I need one go-ahead to relaunch the 38 recolours"
    ROUTINE = "Which of these should I do next?"

    def _run(self, payload=None, by="manager", answer_text="Manager answer, via supervisor: go"):
        payload = self.HANDOVER if payload is None else payload
        out = io.StringIO()
        state = tempfile.mkdtemp()
        item = dict(self.ITEM, payload=payload)
        with mock.patch.object(aa, "fetch_item", return_value=item), \
             mock.patch.object(aa, "post_answer",
                               return_value={"answered_at": "t", "answered_by": by}) as posted, \
             mock.patch.object(aa, "fetch_delivery",
                               return_value={"item_id": "i1", "status": "delivered",
                                             "carrier": "watcher:attention-watcher"}), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", state), \
             mock.patch.object(aa, "resolved_session_id", return_value="mgr-1"), \
             mock.patch.object(aa, "picks_enabled", return_value=True), \
             mock.patch.object(aa, "_sleep", lambda _s: None):
            rc = aa.cmd_answer("i1", by, self.REG, out=out,
                               answer_text=answer_text, answerer="manager")
        return rc, out.getvalue(), posted

    def assertRefused(self, fragment, **kw):
        rc, out, posted = self._run(**kw)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out)
        self.assertIn(fragment, out)
        posted.assert_not_called()

    def test_hand_built_manager_arm_cannot_answer_a_you_run_pick(self):
        self.assertRefused("operator-only ask", by="manager")

    def test_supervisor_arm_cannot_answer_a_you_run_pick(self):
        self.assertRefused("operator-only ask", by="supervisor")

    def test_named_goal_manager_arm_cannot_answer_a_you_run_pick(self):
        self.assertRefused("operator-only ask",
                           by="Build a Character LoRA That Works for Elin Goal Manager")

    def test_operator_arm_may_answer_a_you_run_pick(self):
        rc, _, posted = self._run(self.HANDOVER, by="operator")
        self.assertEqual(rc, 0)
        posted.assert_called_once()

    def test_board_arm_may_answer_a_you_run_pick(self):
        rc, _, posted = self._run(self.HANDOVER, by="attention-board")
        self.assertEqual(rc, 0)
        posted.assert_called_once()

    def test_routine_pick_stays_answerable_by_a_manager(self):
        rc, _, posted = self._run(self.ROUTINE, by="manager")
        self.assertEqual(rc, 0)
        posted.assert_called_once()

    def test_reserved_action_is_refused(self):
        self.assertRefused("operator-only action",
                           payload="Should I merge this branch before the release?")

    def test_a_reserved_action_inside_a_longer_word_is_not_a_match(self):
        rc, _, posted = self._run("Is the product description ready to review?", by="manager")
        self.assertEqual(rc, 0)
        posted.assert_called_once()

    def test_bare_settle_is_refused_too(self):
        self.assertRefused("operator-only ask", answer_text="")


class MessageAnswerDecisionAndPartyTest(unittest.TestCase):
    """A message-class answer stores what it was given, and names who gave it.

    Measured 2026-12-06 on two live cards (`2e7379e0…`, `be4c0716…`): each was
    answered with `--by goal-manager --decision deny` and `--decision 'run it'`,
    each printed `ANSWERED`, and each stored `decision: null · answer: null`
    with an `answerer_kind: operator` marker beside it. Three defects in one
    branch -- the decision never reached the body, the party was hardcoded, and
    neither was announced as final.
    """

    # A UUID, because `write_answer_marker` refuses anything else (it validates before
    # interpolating the value into a path). The registry names it, so the operator-arm
    # case still resolves a TARGET.
    PRODUCER = "11111111-2222-4333-8444-555555555555"
    REG = [_session(PRODUCER, "Asker")]
    ITEM = {"item_id": "i1", "answer_mechanism": "message", "producer_id": PRODUCER,
            "options": [{"label": "run it", "recommended": True},
                        {"label": "no", "recommended": False}]}

    def _run(self, by="goal-manager", decision="", item=None, post=None):
        out = io.StringIO()
        state = tempfile.mkdtemp()
        if post is None:
            post = lambda *_a, **_k: {"answered_at": "t", "answered_by": by}
        with mock.patch.object(aa, "fetch_item", return_value=item or self.ITEM), \
             mock.patch.object(aa, "post_answer", side_effect=post) as posted, \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", state), \
             mock.patch.object(aa, "resolved_session_id", return_value="mgr-1"):
            rc = aa.cmd_answer("i1", by, self.REG, out=out, decision=decision)
        return rc, out.getvalue(), posted, state

    def _marker(self, state):
        with open(os.path.join(state, self.PRODUCER + ".answer.json")) as fh:
            return json.load(fh)

    # SC1 -- a decision that is given is stored.
    def test_a_verdict_reaches_the_decision_field(self):
        rc, _, posted, _ = self._run(decision="deny")
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.args[3], "deny")

    def test_an_option_label_reaches_the_answer_field(self):
        rc, _, posted, _ = self._run(decision="run it")
        self.assertEqual(rc, 0)
        self.assertEqual(posted.call_args.kwargs["answer"],
                         {"kind": "option", "value": "run it"})

    def test_an_unrecognised_decision_is_refused_before_the_write(self):
        rc, out, posted, _ = self._run(decision="maybe")
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out)
        self.assertIn("run it", out)  # the refusal names the card's own options
        posted.assert_not_called()

    def test_a_bare_settle_by_a_manager_is_refused_before_the_write(self):
        # A manager's bare settle stores nothing and delivers nothing: the message
        # path's delivery is the CALLER's SendMessage, and a manager has no words of
        # the operator's to relay. Storing nothing is the defect, so refuse instead.
        rc, out, posted, _ = self._run(by="goal-manager")
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out)
        self.assertIn("no answer", out)
        posted.assert_not_called()

    def test_a_bare_settle_by_the_operator_arm_is_still_allowed(self):
        # `/supervisor:attention-next` settles a message card and delivers the
        # operator's own words by SendMessage. Refusing that would delete the relay.
        rc, out, posted, _ = self._run(by=aa.DEFAULT_ARM)
        self.assertEqual(rc, 0, out)
        self.assertIn("TARGET: Asker", out)
        posted.assert_called_once()

    # SC2 -- the party is the party that answered.
    def test_a_manager_arm_is_marked_a_manager(self):
        rc, _, _, state = self._run(decision="run it")
        self.assertEqual(rc, 0)
        marker = self._marker(state)
        self.assertEqual(marker["answerer_kind"], "manager")
        self.assertEqual(marker["answerer_session"], "mgr-1")

    # SC3 -- omitting the party cannot read as success.
    def test_omitting_the_party_cannot_produce_an_operator_marker(self):
        rc, _, _, state = self._run(decision="allow", by="goal-manager")
        self.assertEqual(rc, 0)
        self.assertNotEqual(self._marker(state)["answerer_kind"], "operator")

    def test_the_operator_arm_still_marks_the_operator(self):
        rc, _, _, state = self._run(by="operator", decision="allow")
        self.assertEqual(rc, 0)
        self.assertEqual(self._marker(state)["answerer_kind"], "operator")

    # SC4 -- finality is announced at write time.
    def test_a_successful_answer_announces_finality(self):
        rc, out, _, _ = self._run(decision="deny")
        self.assertEqual(rc, 0)
        self.assertIn("FINAL:", out)


class PermissionAnswerMarkerTest(unittest.TestCase):
    """A permission answer writes the same attribution marker the message path does.

    The permission branch wrote no marker at all, so the hook stamped
    `no_answerer` -- an answer given by a manager and one given by the operator
    were equally unattributed. Derived from the arm, never defaulted.
    """

    REG = [_session("p1", "Asker")]
    PRODUCER = "22222222-3333-4444-8555-666666666666"
    ITEM = {"item_id": "i1", "answer_mechanism": "permission", "producer_id": PRODUCER,
            "payload": "Bash: git status"}

    def _run(self, by):
        out = io.StringIO()
        state = tempfile.mkdtemp()
        delivery = {"item_id": "i1", "status": "delivered", "carrier": "supervisor:attention-poll"}
        with mock.patch.object(aa, "fetch_item", return_value=self.ITEM), \
             mock.patch.object(aa, "post_answer",
                               return_value={"answered_at": "t", "answered_by": by}), \
             mock.patch.object(aa, "fetch_delivery", return_value=delivery), \
             mock.patch.object(aa, "ATTENTION_STATE_DIR", state), \
             mock.patch.object(aa, "resolved_session_id", return_value="mgr-1"), \
             mock.patch.object(aa, "_sleep", lambda _s: None):
            rc = aa.cmd_answer("i1", by, self.REG, out=out, decision="allow")
        path = os.path.join(state, self.PRODUCER + ".answer.json")
        marker = None
        if os.path.exists(path):
            with open(path) as fh:
                marker = json.load(fh)
        return rc, out.getvalue(), marker

    def test_a_manager_arm_is_marked_a_manager(self):
        rc, _, marker = self._run("goal-manager")
        self.assertEqual(rc, 0)
        self.assertIsNotNone(marker)
        self.assertEqual(marker["answerer_kind"], "manager")

    def test_the_operator_arm_is_marked_the_operator(self):
        rc, _, marker = self._run("operator")
        self.assertEqual(rc, 0)
        self.assertEqual(marker["answerer_kind"], "operator")

    def test_a_permission_answer_announces_finality(self):
        rc, out, _ = self._run("goal-manager")
        self.assertEqual(rc, 0)
        self.assertIn("FINAL:", out)


def _claim_conflict(reason="answer resolver does not match the live claim"):
    """A 409 shaped like the store's claim-mismatch refusal, carrying the reason."""
    body = {"error": {"code": "VALIDATION_ERROR", "details": {"reason": reason}}}
    return urllib.error.HTTPError(
        "u", 409, "conflict", {}, io.BytesIO(json.dumps(body).encode())
    )


class AnswerClaimRaceTest(unittest.TestCase):
    """A claim registered between the item read and the POST must not refuse the answer.

    The arm reads the item, and `can_release` is computed from the live claim. A hook
    that claims in the gap between that read and the POST leaves the arm posting its own
    session as `resolved_by` against a now-live claim, and the store refuses it 409
    `answer resolver does not match the live claim`. Measured 2026-12-08: 138 of 330
    tier-manager items refused, eight live sessions, every one on a build that already
    carried the invocation_id fix -- so the read/post gap is the remaining defect.
    """

    ITEM = {
        "item_id": "i1",
        "answer_mechanism": "permission",
        "producer_id": "p1",
        "payload": "Bash: git status",
        "can_release": False,
        "invocation_id": "",
    }

    def _run(self, rereads, posts, delivery=None):
        if delivery is None:
            delivery = {
                "item_id": "i1",
                "status": "delivered",
                "carrier": "supervisor:attention-poll",
            }
        out = io.StringIO()
        with mock.patch.object(aa, "fetch_item", side_effect=rereads) as fetched, \
                mock.patch.object(aa, "post_answer", side_effect=posts) as posted, \
                mock.patch.object(aa, "fetch_delivery", return_value=delivery), \
                mock.patch.object(aa, "_sleep", lambda _s: None):
            rc = aa.cmd_answer_permission(
                self.ITEM, "manager", "sess-1", "allow", out=out
            )
        return rc, out.getvalue(), posted, fetched

    def test_a_claim_that_lands_after_the_read_is_retried_once(self):
        reread = dict(self.ITEM, can_release=True, invocation_id="inv-9")
        posts = [
            _claim_conflict(),
            {"answered_at": "t", "answered_by": "manager"},
        ]
        rc, out, posted, fetched = self._run([reread], posts)
        self.assertEqual(rc, 0, out)
        self.assertEqual(posted.call_count, 2)
        self.assertEqual(posted.call_args.kwargs["invocation_id"], "inv-9")
        fetched.assert_called_once_with("i1")

    def test_no_repost_when_the_reread_still_shows_no_claim(self):
        # A repost with no new invocation_id is a guaranteed second 409, so the
        # re-read gates the repost rather than preceding a doomed one.
        posts = [_claim_conflict(), _claim_conflict()]
        rc, out, posted, _ = self._run([dict(self.ITEM)], posts)
        self.assertEqual(rc, 1, out)
        self.assertEqual(posted.call_count, 1)
        self.assertIn("LOST:", out)

    def test_a_claim_that_lands_after_the_first_reread_is_still_caught(self):
        # The claim lands asynchronously after the card is pushed, so ONE re-read
        # only samples that window. Measured 2026-12-09: with the single-re-read
        # retry in v0.422.0, two sessions on that release were still refused 69
        # times between them, every one naming their session rather than an
        # invocation. This pins the fix: the claim arrives on the third read, and
        # the answer must still go through.
        unclaimed = dict(self.ITEM)
        claimed = dict(self.ITEM, can_release=True, invocation_id="inv-late")
        posts = [_claim_conflict(), {"answered_at": "t", "answered_by": "manager"}]
        rc, out, posted, fetched = self._run([unclaimed, unclaimed, claimed], posts)
        self.assertEqual(rc, 0, out)
        self.assertEqual(posted.call_count, 2)
        self.assertEqual(posted.call_args.kwargs["invocation_id"], "inv-late")
        self.assertEqual(fetched.call_count, 3, "two misses then the claim")

    def test_a_repost_that_conflicts_again_reports_the_second_refusal(self):
        # The retry is bounded at one: a hook that claims after the re-read too is
        # reported, never papered over with a third attempt.
        reread = dict(self.ITEM, can_release=True, invocation_id="inv-9")
        posts = [_claim_conflict(), _claim_conflict()]
        rc, out, posted, _ = self._run([reread], posts)
        self.assertEqual(rc, 1, out)
        self.assertEqual(posted.call_count, 2)
        self.assertIn("LOST:", out)

    def test_a_409_for_another_reason_is_not_retried(self):
        posts = [_claim_conflict("decision is required")]
        rc, out, posted, _ = self._run([dict(self.ITEM)], posts)
        self.assertEqual(rc, 1, out)
        self.assertEqual(posted.call_count, 1)
        self.assertIn("LOST:", out)

    def test_a_non_object_409_body_is_not_a_claim_mismatch_and_does_not_raise(self):
        # The same invariant the message path pins in
        # `test_non_object_body_falls_back_to_the_generic_line`: a list, string,
        # number or null body is valid JSON and must not raise out of the answer
        # path. Reaching `body.get` on one would raise AttributeError instead of
        # reporting the refusal.
        for raw in (b'["not","an","object"]', b'"a string"', b'42', b'null'):
            with self.subTest(body=raw):
                err = urllib.error.HTTPError("u", 409, "conflict", {}, io.BytesIO(raw))
                self.assertFalse(aa._claim_mismatch(err))

    def test_a_non_object_error_field_is_not_a_claim_mismatch(self):
        # `{"error": ...}` is the store's shape, but `error` itself may be a string
        # and `details` a list; both parse fine and would raise on `.get`.
        for raw in (b'{"error": "boom"}', b'{"error": {"details": []}}'):
            with self.subTest(body=raw):
                err = urllib.error.HTTPError("u", 409, "conflict", {}, io.BytesIO(raw))
                self.assertFalse(aa._claim_mismatch(err))

    def test_a_string_error_field_still_reports_the_refusal(self):
        # `{"error": "boom"}` is a dict, so the cached branch in
        # `store_error_code` takes it and then `.get("code")` on the STRING that
        # `cached.get("error")` returns raises AttributeError -- outside that
        # function's try, so it escaped the whole answer path. The pre-PR arm
        # degraded gracefully here; the cache must not reintroduce the raise.
        err = urllib.error.HTTPError(
            "u", 409, "conflict", {}, io.BytesIO(b'{"error": "boom"}')
        )
        rc, out, posted, _ = self._run([dict(self.ITEM)], [err])
        self.assertEqual(rc, 1, out)
        self.assertEqual(posted.call_count, 1)
        self.assertIn("LOST:", out)


if __name__ == "__main__":
    unittest.main()
