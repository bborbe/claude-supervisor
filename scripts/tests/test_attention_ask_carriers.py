#!/usr/bin/env python3
"""Tests for the manager-first carriers in scripts/attention-ask.py.

The carriers are the three per-worker records a refused question needs in order
to be decidable on the worker's *next* post:

  <sid>.asked.json    the worker's own post wrote it, when it refused and routed
  <sid>.answer.json   a manager wrote it — an answer OR a decline
  <sid>.decline.json  a manager wrote it, when the answer was a decline

They are keyed by the WORKER's session id, because the gate reads them on the
worker's post. Two writers, one key.

What these tests pin, and why each one is load-bearing:

  * `decline` is the only producer. `attention-answer.py` cannot serve it — it
    writes only after a store item is answered, and a refusal creates no item —
    so a regression here leaves condition (b) with no carrier at all.
  * an ANSWER writes `<sid>.answer.json` just as a DECLINE does. Condition (d)
    licenses on "the round elapsed AND no answer landed"; if only declines wrote
    that file, a manager's real answer would let a late post mint a duplicate
    operator card.
  * a failed write exits non-zero and says so. A manager that believes it
    declined and did not leaves the worker refused forever — the lost-question
    state the mechanism exists to prevent.
  * `read_carrier` returns `None` for a missing file AND for unreadable JSON.
    The gate must read both as UNKNOWN, never as a verdict, because neither
    licenses a post.

Run: python3 -m unittest scripts.tests.test_attention_ask_carriers -v
"""

import importlib.util
import io
import json
import os
import shutil
import tempfile
import time
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS_DIR = os.path.dirname(_HERE)
_SCRIPT = os.path.join(_SCRIPTS_DIR, "attention-ask.py")

_spec = importlib.util.spec_from_file_location("attention_ask_carriers", _SCRIPT)
ask = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ask)

WORKER = "dae6ad07-b90c-4de5-b27e-a53945cab485"
MANAGER = "d8f4586e-00da-494e-aead-4fce2766d8a7"
DEDUP = "denial:abc123"


def _args(**overrides):
    """A stand-in for argparse's namespace, carrying only what cmd_decline reads."""
    values = {"worker": WORKER, "dedup_key": DEDUP, "declined": False, "reason": ""}
    values.update(overrides)
    return mock.Mock(**values)


class CarrierTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(self._cleanup)
        patcher = mock.patch.object(ask, "STATE_DIR", self.tmp)
        patcher.start()
        self.addCleanup(patcher.stop)

    def _cleanup(self):
        # `shutil.rmtree`, not per-file `os.remove`: the failed-write test leaves
        # a DIRECTORY where the carrier file would be, and removing that with
        # `os.remove` raises PermissionError out of teardown.
        shutil.rmtree(self.tmp, ignore_errors=True)

    def _path(self, suffix):
        return os.path.join(self.tmp, WORKER + suffix)

    # ── the writer used by `post` when it refuses and routes ────────────────

    def test_record_asked_stamps_the_round_and_the_manager(self):
        self.assertTrue(ask.record_asked(WORKER, DEDUP, MANAGER, 900))
        with open(self._path(ask.ASKED_SUFFIX), encoding="utf-8") as f:
            rec = json.load(f)
        entry = rec["questions"][DEDUP]
        self.assertEqual(entry["manager_session_id"], MANAGER)
        self.assertEqual(entry["round_seconds"], 900)
        self.assertIn("asked_at", entry)

    def test_record_asked_keeps_two_questions_apart(self):
        # ⚠️ One slot per worker made two in-flight questions overwrite each
        # other, so neither ever accumulated a round and (d) was unreachable.
        ask.record_asked(WORKER, "denial:abc", MANAGER, 900)
        ask.record_asked(WORKER, "close:xyz", MANAGER, 900)
        with open(self._path(ask.ASKED_SUFFIX), encoding="utf-8") as f:
            rec = json.load(f)
        self.assertEqual(sorted(rec["questions"]), ["close:xyz", "denial:abc"])

    def test_record_answer_records_the_verdict(self):
        self.assertTrue(ask.record_answer(WORKER, DEDUP, "declined", "out of scope"))
        with open(self._path(ask.ANSWER_SUFFIX), encoding="utf-8") as f:
            rec = json.load(f)
        entry = rec["answers"][DEDUP]
        self.assertEqual(entry["verdict"], "declined")
        self.assertEqual(entry["reason"], "out of scope")

    def test_record_answer_keeps_two_questions_apart(self):
        # ⚠️ A single answer slot let one question's decline overwrite another's,
        # so (b) never fired and a later post could mint a duplicate card.
        ask.record_answer(WORKER, "denial:abc", "declined")
        ask.record_answer(WORKER, "close:xyz", "answered")
        with open(self._path(ask.ANSWER_SUFFIX), encoding="utf-8") as f:
            rec = json.load(f)
        self.assertEqual(rec["answers"]["denial:abc"]["verdict"], "declined")
        self.assertEqual(rec["answers"]["close:xyz"]["verdict"], "answered")

    # ── the manager's verb ─────────────────────────────────────────────────

    def test_decline_writes_answer_and_decline(self):
        out = io.StringIO()
        rc = ask.cmd_decline(_args(declined=True, reason="not mine"), out=out)
        self.assertEqual(rc, 0)
        self.assertIn("RECORDED: declined", out.getvalue())
        with open(self._path(ask.ANSWER_SUFFIX), encoding="utf-8") as f:
            self.assertEqual(json.load(f)["answers"][DEDUP]["verdict"], "declined")
        with open(self._path(ask.DECLINE_SUFFIX), encoding="utf-8") as f:
            self.assertEqual(json.load(f)["reason"], "not mine")

    def test_an_answer_writes_the_answer_carrier_and_no_decline(self):
        out = io.StringIO()
        rc = ask.cmd_decline(_args(declined=False, reason="do X"), out=out)
        self.assertEqual(rc, 0)
        self.assertIn("RECORDED: answered", out.getvalue())
        self.assertTrue(os.path.exists(self._path(ask.ANSWER_SUFFIX)))
        # ⚠️ Load-bearing: an answer must NOT write a decline, or condition (b)
        # would fire on a manager that actually answered.
        self.assertFalse(os.path.exists(self._path(ask.DECLINE_SUFFIX)))

    def test_a_missing_worker_is_refused_and_writes_nothing(self):
        out = io.StringIO()
        rc = ask.cmd_decline(_args(worker=""), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out.getvalue())
        self.assertEqual(os.listdir(self.tmp), [])

    def test_a_missing_dedup_key_is_refused_and_writes_nothing(self):
        out = io.StringIO()
        rc = ask.cmd_decline(_args(dedup_key=""), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out.getvalue())
        self.assertEqual(os.listdir(self.tmp), [])

    def test_a_worker_id_carrying_a_path_is_refused(self):
        # The id becomes a filename under STATE_DIR; a path would escape it.
        out = io.StringIO()
        rc = ask.cmd_decline(_args(worker="../../etc/passwd"), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out.getvalue())
        self.assertEqual(os.listdir(self.tmp), [])

    def test_a_failed_write_exits_non_zero(self):
        # A directory where the file should be makes os.replace fail.
        os.makedirs(self._path(ask.ANSWER_SUFFIX))
        out = io.StringIO()
        rc = ask.cmd_decline(_args(declined=False), out=out)
        self.assertEqual(rc, 1)
        self.assertIn("FAILED", out.getvalue())

    # ── the reader the gate will use ───────────────────────────────────────

    def test_read_carrier_returns_none_when_absent(self):
        self.assertIsNone(ask.read_carrier(WORKER, ask.ANSWER_SUFFIX))

    def test_read_carrier_returns_none_on_unreadable_json(self):
        with open(self._path(ask.ANSWER_SUFFIX), "w", encoding="utf-8") as f:
            f.write("{not json")
        self.assertIsNone(ask.read_carrier(WORKER, ask.ANSWER_SUFFIX))

    def test_read_carrier_returns_none_for_a_non_object(self):
        with open(self._path(ask.ANSWER_SUFFIX), "w", encoding="utf-8") as f:
            json.dump(["a", "list"], f)
        self.assertIsNone(ask.read_carrier(WORKER, ask.ANSWER_SUFFIX))

    def test_read_carrier_round_trips_a_written_record(self):
        ask.record_answer(WORKER, DEDUP, "answered")
        rec = ask.read_carrier(WORKER, ask.ANSWER_SUFFIX)
        self.assertEqual(rec["answers"][DEDUP]["verdict"], "answered")

    # ── the CLI wiring ─────────────────────────────────────────────────────

    def test_main_dispatches_the_decline_verb(self):
        rc = ask.main(["decline", "--worker", WORKER, "--dedup-key", DEDUP,
                       "--declined", "--reason", "no"])
        self.assertEqual(rc, 0)
        self.assertTrue(os.path.exists(self._path(ask.DECLINE_SUFFIX)))


class ManagerFirstVerdictTest(unittest.TestCase):
    """The four conditions, as a pure function.

    Every branch is pinned here rather than through subprocess: the decision is
    what a test must fix, and a test that fakes the resolvers pins the plumbing
    instead of the rule.
    """

    def verdict(self, **overrides):
        base = dict(is_worker=True, operator_only=False, declined=False,
                    answered=False, asked_at=None, round_seconds=900, now=1000.0,
                    tier="goal", manager_sid="mgr", fleet_state=None)
        base.update(overrides)
        return ask.manager_first_verdict(**base)

    def test_a_non_worker_is_never_gated(self):
        accept, reason = self.verdict(is_worker=False)
        self.assertTrue(accept)
        self.assertEqual(reason, "not-a-worker")

    def test_operator_only_by_form_is_accepted(self):
        accept, reason = self.verdict(operator_only=True)
        self.assertTrue(accept)
        self.assertEqual(reason, "operator-only-by-form")

    def test_a_declined_question_is_accepted(self):
        accept, reason = self.verdict(declined=True)
        self.assertTrue(accept)
        self.assertEqual(reason, "manager-declined")

    def test_a_live_manager_refuses(self):
        accept, reason = self.verdict(tier="goal", manager_sid="mgr")
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-live:goal")

    def test_an_unowned_fleet_licenses_c(self):
        for state in ("UNARMED", "STOPPED", "EXITED"):
            with self.subTest(state=state):
                accept, reason = self.verdict(tier="fleet", fleet_state=state)
                self.assertTrue(accept)
                self.assertEqual(reason, "no-manager-live")

    def test_a_live_fleet_state_refuses(self):
        for state in ("OK", "WORKING", "IDLE", "STALE", "LAPSED", "SLEEPING"):
            with self.subTest(state=state):
                accept, _ = self.verdict(tier="fleet", fleet_state=state)
                self.assertFalse(accept)

    def test_an_unreadable_fleet_state_does_not_licence_a_post(self):
        accept, reason = self.verdict(tier="fleet", fleet_state=None)
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-liveness-unknown")

    def test_an_invalid_fleet_state_does_not_licence_a_post(self):
        accept, reason = self.verdict(tier="fleet", fleet_state="INVALID")
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-liveness-unknown")

    def test_an_unresolvable_tier_does_not_licence_a_post(self):
        accept, reason = self.verdict(tier=None)
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-unknown")

    def test_an_unmeasurable_rung_does_not_licence_a_post(self):
        # ⚠️ `cannot-tell` must NOT degrade to the fleet rung: the rung that
        # stopped the walk could not be measured, so a live manager may exist.
        accept, reason = self.verdict(tier="unknown", fleet_state="UNARMED")
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-unknown")

    def test_a_silent_manager_licenses_d_once_a_round_elapsed(self):
        accept, reason = self.verdict(asked_at=0.0, round_seconds=900, now=900.0)
        self.assertTrue(accept)
        self.assertEqual(reason, "manager-silent-one-round")

    def test_a_round_not_yet_elapsed_refuses(self):
        accept, reason = self.verdict(asked_at=0.0, round_seconds=900, now=899.0)
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-asked-not-yet-a-round")

    def test_an_answer_suppresses_d_even_after_the_round(self):
        accept, reason = self.verdict(asked_at=0.0, round_seconds=900, now=5000.0,
                                      answered=True)
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-answered")

    def test_an_unset_round_falls_back_to_the_default(self):
        accept, _ = self.verdict(asked_at=0.0, round_seconds=None,
                                 now=ask.DEFAULT_ROUND_SECONDS)
        self.assertTrue(accept)


class OperatorOnlyByFormTest(unittest.TestCase):
    """Condition (a) — derived, never declared."""

    def test_an_approve_closer_is_operator_only(self):
        args = mock.Mock(closer="approve: gh pr merge 12 --admin")
        self.assertTrue(ask.operator_only_by_form(args, "merge the PR"))

    def test_a_plain_prose_card_is_not_operator_only(self):
        # ⚠️ `permission-tier.py` reads a payload naming no tool as
        # `operator`/`unverifiable`; accepting that would invert the gate.
        args = mock.Mock(closer="")
        self.assertFalse(ask.operator_only_by_form(args, "should I do X or Y?"))


class IsWorkerPosterTest(unittest.TestCase):
    """The exemption's polarity — a manager card must never be gated."""

    def test_no_guard_means_do_not_gate(self):
        with mock.patch.object(ask, "manager_guard", return_value=None):
            self.assertFalse(ask.is_worker_poster(WORKER))

    def test_an_unregistered_session_is_not_a_worker(self):
        guard = mock.Mock()
        guard.registry_entry.return_value = None
        self.assertFalse(ask.is_worker_poster(WORKER, guard=guard))

    def test_a_registered_non_manager_is_a_worker(self):
        guard = mock.Mock()
        guard.registry_entry.return_value = {"name": "x"}
        guard.vault_page_names.return_value = ([], [])
        guard.manager_arm.return_value = None
        self.assertTrue(ask.is_worker_poster(WORKER, guard=guard))

    def test_a_registered_manager_is_not_a_worker(self):
        guard = mock.Mock()
        guard.registry_entry.return_value = {"name": "x"}
        guard.vault_page_names.return_value = ([], [])
        guard.manager_arm.return_value = "goal"
        self.assertFalse(ask.is_worker_poster(WORKER, guard=guard))

    def test_a_raising_guard_means_do_not_gate(self):
        guard = mock.Mock()
        guard.registry_entry.side_effect = RuntimeError("boom")
        self.assertFalse(ask.is_worker_poster(WORKER, guard=guard))


class KeeperTagTest(unittest.TestCase):
    """The `context` stamp that makes the decision auditable later."""

    def test_a_goal_keeper_is_stamped_as_manager_tier(self):
        tag = ask.keeper_tag("goal", "mgr-1", None)
        self.assertIn("keeper=goal/mgr-1/-", tag)
        self.assertIn("tier=manager", tag)

    def test_a_fleet_keeper_carries_its_loop_state(self):
        tag = ask.keeper_tag("fleet", "", "UNARMED")
        self.assertIn("keeper=fleet/-/UNARMED", tag)

    def test_an_unknown_keeper_reads_as_operator_tier(self):
        # ⚠️ An unresolvable keeper must never be stamped as a manager: the
        # census would then read a live-manager card it never had.
        tag = ask.keeper_tag(None, "", None)
        self.assertIn("keeper=unknown/-/-", tag)
        self.assertIn("tier=operator", tag)


class RefuseAndRouteTest(unittest.TestCase):
    """SC2/SC3 through the real refusal path — never a hand-built verdict."""

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, True)
        patcher = mock.patch.object(ask, "STATE_DIR", self.tmp)
        patcher.start()
        self.addCleanup(patcher.stop)
        self.args = mock.Mock(dedup_key=DEDUP)

    def _asked_path(self):
        return os.path.join(self.tmp, WORKER + ask.ASKED_SUFFIX)

    def test_a_delivered_refusal_exits_2_and_stamps_asked_at(self):
        out = io.StringIO()
        with mock.patch.object(ask, "_deliver_to_manager", return_value="delivered"):
            rc = ask._refuse_and_route(self.args, WORKER, "manager-live:goal",
                                       MANAGER, 900, "payload", out, "tag")
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED: manager-live:goal", out.getvalue())
        self.assertTrue(os.path.exists(self._asked_path()))

    def test_a_failed_delivery_posts_instead_and_stamps_nothing(self):
        out = io.StringIO()
        with mock.patch.object(ask, "_deliver_to_manager", return_value="refused"), \
             mock.patch.object(ask, "_fleet_manager_sid", return_value=""):
            rc = ask._refuse_and_route(self.args, WORKER, "manager-live:goal",
                                       MANAGER, 900, "payload", out)
        # ⚠️ `None` means "post the card instead" — returning non-zero here
        # bricks the worker forever, because asked-at is only stamped on success.
        self.assertIsNone(rc)
        self.assertIn("WARNING", out.getvalue())
        self.assertFalse(os.path.exists(self._asked_path()))

    def test_delivery_unknown_also_posts_instead(self):
        out = io.StringIO()
        with mock.patch.object(ask, "_deliver_to_manager", return_value="unknown"), \
             mock.patch.object(ask, "_fleet_manager_sid", return_value=""):
            rc = ask._refuse_and_route(self.args, WORKER, "manager-live:goal",
                                       MANAGER, 900, "payload", out)
        self.assertIsNone(rc)
        self.assertFalse(os.path.exists(self._asked_path()))

    def test_a_failed_manager_delivery_retries_through_the_fleet(self):
        out = io.StringIO()
        calls = []

        def deliver(address, *a, **kw):
            calls.append(address)
            return "refused" if address == MANAGER else "delivered"

        with mock.patch.object(ask, "_deliver_to_manager", side_effect=deliver), \
             mock.patch.object(ask, "_fleet_manager_sid", return_value="fleet-1"):
            rc = ask._refuse_and_route(self.args, WORKER, "manager-live:goal",
                                       MANAGER, 900, "payload", out)
        self.assertEqual(rc, 2)
        self.assertEqual(calls, [MANAGER, "fleet-1"])
        self.assertTrue(os.path.exists(self._asked_path()))


class DeliverToManagerTest(unittest.TestCase):
    """The exit-code mapping — exit 2 is unknown, never 'not delivered'."""

    def _deliver(self, returncode):
        proc = mock.Mock(returncode=returncode)
        with mock.patch.object(ask.subprocess, "run", return_value=proc):
            return ask._deliver_to_manager("mgr", "payload", "reason", "tag")

    def test_exit_0_is_delivered(self):
        self.assertEqual(self._deliver(0), "delivered")

    def test_exit_1_is_refused(self):
        self.assertEqual(self._deliver(1), "refused")

    def test_exit_2_is_unknown(self):
        self.assertEqual(self._deliver(2), "unknown")

    def test_no_address_is_reported_as_such(self):
        with mock.patch.object(ask, "_fleet_manager_sid", return_value=""):
            self.assertEqual(ask._deliver_to_manager("", "p", "r"), "no-address")


class ManagerDeclineVerdictTest(unittest.TestCase):
    """The store verification behind `--manager-declined`.

    ⚠️ This is the anti-forgery gate, so every refusal is pinned. The input is a
    string the caller typed; a predicate that accepted it unchecked would let a
    worker skip its manager by naming any card — the hole `cmd_decline` exists to
    close. The accept case is paired with all four refusals, so a predicate that
    returned True unconditionally cannot pass this class.
    """

    CARD_ID = "7fa7e14bafea9025a8f663631e885d51"
    WORKER_ID = "session-a"
    CARD_KEY = "command-approval:abc123"

    def card(self, **overrides):
        base = {
            "item_id": self.CARD_ID,
            "producer_id": self.WORKER_ID,
            "dedup_key": self.CARD_KEY,
            "target": "goal:Some Goal",
            "answered_by": "supervisor:gate-answerer",
            "resolved_by": "0817a46b-2367-4186-9455-dcc8a8a28b02",
            "answer": {"kind": "text", "value": "no"},
        }
        base.update(overrides)
        return base

    def verdict(self, **overrides):
        """The predicate, called the way `_post_and_report` calls it."""
        card = self.card(**overrides)
        return ask.manager_decline_verdict(
            card, self.WORKER_ID, card.get("dedup_key") or self.CARD_KEY)

    def test_a_declined_manager_card_is_accepted(self):
        declined, refusal = self.verdict()
        self.assertTrue(declined, refusal)
        self.assertEqual(refusal, "")

    def test_every_manager_tier_prefix_is_accepted(self):
        for target in ("goal:G", "topic:T", "fleet"):
            with self.subTest(target=target):
                declined, refusal = self.verdict(target=target)
                self.assertTrue(declined, refusal)

    def test_an_unresolved_card_is_refused(self):
        for card in ({}, None, {"dedup_key": "command-approval:x"}):
            with self.subTest(card=card):
                declined, refusal = ask.manager_decline_verdict(
                    card, self.WORKER_ID, self.CARD_KEY)
                self.assertFalse(declined)
                self.assertIn("did not resolve", refusal)

    def test_a_non_approve_class_card_is_refused(self):
        declined, refusal = self.verdict(dedup_key="closer:abc123")
        self.assertFalse(declined)
        self.assertIn("not approve-class", refusal)

    def test_an_operator_targeted_card_is_refused(self):
        declined, refusal = self.verdict(target="operator")
        self.assertFalse(declined)
        self.assertIn("not manager-tier", refusal)

    def test_another_producers_card_is_refused(self):
        # The binding that stops one worker citing another worker's decline.
        declined, refusal = self.verdict(producer_id="some-other-session")
        self.assertFalse(declined)
        self.assertIn("belongs to another producer", refusal)

    def test_a_card_answering_another_question_is_refused(self):
        # The binding that stops ONE decline lifting the gate on every later
        # post: the cited card must answer THIS post's question.
        declined, refusal = ask.manager_decline_verdict(
            self.card(), self.WORKER_ID, "command-approval:a-different-key")
        self.assertFalse(declined)
        self.assertIn("answers a different question", refusal)

    def test_an_unbound_call_is_refused(self):
        # Fail closed when the caller supplies nothing to bind to.
        for producer, key in (("", self.CARD_KEY), (self.WORKER_ID, "")):
            with self.subTest(producer=producer, key=key):
                declined, refusal = ask.manager_decline_verdict(
                    self.card(), producer, key)
                self.assertFalse(declined)
                self.assertIn("cannot be bound", refusal)

    def test_a_releasing_answer_is_refused(self):
        declined, refusal = self.verdict(
            answer={"kind": "text", "value": "run it"})
        self.assertFalse(declined)
        self.assertIn("was approved, not declined", refusal)

    def test_a_cleared_card_with_no_answer_is_refused(self):
        # A card can sit `closed` carrying NO answer — a CLEAR, not a decline
        # (`attention-card-lookup.py` documents the same shape). Accepting it
        # would let a worker cite a settled card to bypass its manager.
        for answer in (None, {}):
            with self.subTest(answer=answer):
                declined, refusal = self.verdict(answer=answer)
                self.assertFalse(declined)
                self.assertIn("no recorded answer", refusal)

    def test_an_operator_answered_card_is_refused(self):
        # Measured on the store: all 331 operator answers carry no
        # `resolved_by`, while every manager answer carries one. Keying on the
        # answerer NAME would miss an operator surface that is not the board,
        # so the absence of `resolved_by` is the discriminator.
        for resolved in (None, ""):
            with self.subTest(resolved_by=resolved):
                declined, refusal = self.verdict(resolved_by=resolved)
                self.assertFalse(declined)
                self.assertIn("carries no resolved_by", refusal)

    def test_a_deny_decision_is_a_decline(self):
        # `attention-answer.py --decision deny` stores the verdict in `decision`,
        # not in `answer` — the shape a manager's decline actually takes.
        declined, refusal = self.verdict(answer=None, decision="deny")
        self.assertTrue(declined, refusal)

    def test_an_allow_decision_is_refused(self):
        declined, refusal = self.verdict(answer=None, decision="allow")
        self.assertFalse(declined)
        self.assertIn("not denied", refusal)

    def test_a_skip_answer_is_a_decline(self):
        # `skip` is a decline (the answered-attribution rule says so) and it
        # carries a `kind` with no `value` — so the absent-answer test must not
        # swallow it.
        declined, refusal = self.verdict(answer={"kind": "skip"})
        self.assertTrue(declined, refusal)


class ManagerFirstInputsTest(unittest.TestCase):
    """The resolver, driven against REAL on-disk carriers.

    ⚠️ `manager_first_verdict` is pure, so a test that hands it booleans proves
    the branch table and nothing else: a carrier that mis-parses still passes.
    These drive `manager_first_inputs`, which reads `<sid>.asked.json` and
    `<sid>.answer.json` from `STATE_DIR` — the whole point of the carrier layer.
    """

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, True)
        for patcher in (
            mock.patch.object(ask, "STATE_DIR", self.tmp),
            mock.patch.object(ask, "is_worker_poster", return_value=True),
            mock.patch.object(ask, "_self_goals", return_value=["Goal A"]),
            mock.patch.object(ask, "resolve_vault", return_value="/vault"),
            mock.patch.object(ask, "_keeper", return_value=("goal", MANAGER)),
        ):
            patcher.start()
            self.addCleanup(patcher.stop)

    def inputs(self, key=DEDUP):
        return ask.manager_first_inputs(WORKER, key)

    def test_a_verified_manager_decline_licenses_the_post(self):
        # SC1's gate path: the boolean the verifier produces is what lifts the
        # gate. No carrier exists for an approve card — `cmd_decline` never sees
        # one — so this input is the only route to condition (b) for that class.
        accept, reason, _, _, _ = ask.manager_first_inputs(
            WORKER, DEDUP, manager_declined=True)
        self.assertTrue(accept)
        self.assertEqual(reason, "manager-declined")

    def test_the_decline_input_is_opt_in(self):
        # SC2: absent the verified decline, the live-manager arm still refuses —
        # a default of True here would lift the gate for every post.
        accept, reason, _, _, _ = ask.manager_first_inputs(
            WORKER, DEDUP, manager_declined=False)
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-live:goal")

    def test_a_written_decline_licenses_the_post(self):
        ask.record_answer(WORKER, DEDUP, "declined", "not mine")
        accept, reason, _, _, _ = self.inputs()
        self.assertTrue(accept)
        self.assertEqual(reason, "manager-declined")

    def test_an_answer_under_another_key_does_not_license(self):
        ask.record_answer(WORKER, "some-other-question", "declined")
        accept, reason, _, _, _ = self.inputs()
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-live:goal")

    def test_a_stamped_asked_at_licenses_after_the_round(self):
        ask._write_carrier(WORKER, ask.ASKED_SUFFIX, {"questions": {DEDUP: {
            "manager_session_id": MANAGER,
            "round_seconds": 900,
            "asked_at": time.time() - 1000,
        }}})
        accept, reason, _, _, _ = self.inputs()
        self.assertTrue(accept)
        self.assertEqual(reason, "manager-silent-one-round")

    def test_a_fresh_asked_at_does_not_license(self):
        ask.record_asked(WORKER, DEDUP, MANAGER, 900)
        accept, reason, _, _, _ = self.inputs()
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-asked-not-yet-a-round")

    def test_an_answer_suppresses_the_round(self):
        ask._write_carrier(WORKER, ask.ASKED_SUFFIX, {"questions": {DEDUP: {
            "manager_session_id": MANAGER,
            "round_seconds": 900,
            "asked_at": time.time() - 5000,
        }}})
        ask.record_answer(WORKER, DEDUP, "answered")
        accept, reason, _, _, _ = self.inputs()
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-answered")

    def test_an_unmeasurable_rung_is_not_degraded_to_the_fleet(self):
        # ⚠️ The exact defect the bot found in round 2: `cannot-tell` must not
        # fall through to the fleet rung, or an unmeasurable manager above the
        # row is bypassed whenever the fleet reads unowned.
        with mock.patch.object(ask, "_keeper", return_value=("unknown", "")), \
             mock.patch.object(ask, "_fleet_state", return_value="UNARMED"):
            accept, reason, _, _, _ = self.inputs()
        self.assertFalse(accept)
        self.assertEqual(reason, "manager-unknown")


if __name__ == "__main__":
    unittest.main()
