#!/usr/bin/env python3
"""Tests for scripts/attention-ask.py.

Covers the three decisions that make a posted question answerable:

  * the producer gate -- a post with no producer id is refused rather than
    sent. An item's `producer_id` is the only thing that can poll it back, so
    an item with none is a question asked into a void: it can never be read,
    and nothing downstream would report it as lost.
  * the option rules -- at most one recommendation, and `--recommend` must name
    one of the `--option` labels. The store enforces both too; checking here is
    what lets the failure name the fix instead of quoting a store payload.
  * the omitted-vs-empty body rule -- `context` and `options` are omitted when
    empty, never sent as "". The schema reads an absent value as
    optional/pre-change and a present "" as a value, so sending blank would
    store a field holding nothing rather than no field at all. ⚠️ `expires_at`
    is deliberately NOT in that set any more: it defaults to a real bound, and
    an absent one reads as "no bound at all" — the opposite of what this file
    now needs to assert.

  * the two posting defaults -- `--liveness-ref` defaults to `owner:<producer-id>`
    rather than `session:<producer-id>`, because a `session:` ref ties the card
    to the life of the session that posted it and the store prunes a dead
    asker's item, history row included; and `--expires-at` defaults to
    now + `DEFAULT_ASK_TTL_HOURS`, which is the only bound left on a card that
    is no longer pruned by liveness.

  * the poll shapes -- OPEN while unanswered; the stored `answer` rendered as
    `kind: value`; and a `skip` rendered as the bare word, since `skip ` with
    nothing after it reads as a truncated option answer.

  * the poll id-shape guard -- a short id (a hand-truncated store id, or the
    `open-items` ledger's own display id) is refused before the store is asked,
    because both used to print `FAILED: no such item` and read as the card
    having gone away. A well-formed id the store does not hold is still absence.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import io
import json
import os
import re
import shutil
import sys
import tempfile
import unittest
import urllib.error
from datetime import datetime, timedelta, timezone
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS_DIR = os.path.dirname(_HERE)
_SCRIPT = os.path.join(_SCRIPTS_DIR, "attention-ask.py")

_spec = importlib.util.spec_from_file_location("attention_ask", _SCRIPT)
ask = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ask)

# A store item id: 32 lowercase hex characters, the shape the store mints
# (`attention-controller`, `pkg/item-id-generator.go`). `poll` refuses any other
# shape before it reaches the store, so every id a fixture hands to `cmd_poll`
# has to be one of these — an 8-char stand-in would exercise the refusal instead
# of the branch under test.
STORE_ITEM_ID = "0123456789abcdef0123456789abcdef"


class FakeResponse:
    """Minimal context-manager stand-in for urlopen's return value."""

    def __init__(self, payload):
        self._body = json.dumps(payload).encode()

    def read(self):
        return self._body

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


# Mirrors `attention-controller` `pkg/liveness-ref.go`'s `AvailableLivenessModels`
# — the same record `test_pod_attention.py` keeps, asserted here so a posted
# `liveness_ref` model is checked against the store's enum and not merely against
# this script's own self-consistency.
#
# ⚠️ It was missing `owner` until 2026-10-06: the store gained that model in
# `feat/owner-liveness` (PR #94) and this record, taken on 2026-10-01, was never
# updated — so for five days the repo's own contract called a legal model
# invented. Duplicated rather than imported because the two suites pin different
# callers; both name the source file so a drift is greppable from either.
STORE_LIVENESS_MODELS = ("session", "heartbeat", "owner")


def post_args(**overrides):
    defaults = dict(
        dedup_key="q1",
        payload="Which surface?",
        context="",
        option=[],
        recommend="",
        producer_id="session-a",
        producer_kind="session",
        liveness_ref="",
        interrupt_class="pick",
        risk="",
        expires_at="",
        closer="",
        # ⚠️ Explicit, never inherited from the Mock. `getattr(mock, "force")`
        # returns a TRUTHY child Mock, which would silently skip the
        # manager-owned refusal in every `cmd_post` test — the same trap this
        # file already documents for `closer` (a Mock is TRUTHY).
        force=False,
    )
    defaults.update(overrides)
    return mock.Mock(**defaults)


def batch_args(**overrides):
    defaults = dict(
        dedup_key="batch-1",
        task=["Alpha", "Beta"],
        context="",
        producer_id="session-a",
        producer_kind="session",
        liveness_ref="",
        interrupt_class="pick",
        risk="",
        expires_at="",
    )
    defaults.update(overrides)
    return mock.Mock(**defaults)


class BuildBatchPayloadTest(unittest.TestCase):
    def test_numbers_every_row(self):
        payload = ask.build_batch_payload(["Alpha", "Beta Two"])
        self.assertIn("1. Alpha", payload)
        self.assertIn("2. Beta Two", payload)
        self.assertIn("2 task(s)", payload)

    def test_prints_names_verbatim_because_the_name_is_the_approval_key(self):
        long_name = (
            "Tighten the Sentry-triage Criteria at the Source That Generates Each Weekly Jira Task"
        )
        self.assertIn(long_name, ask.build_batch_payload([long_name]))

    def test_refuses_an_empty_batch(self):
        with self.assertRaises(ValueError):
            ask.build_batch_payload([])

    def test_refuses_a_blank_name_and_names_its_position(self):
        with self.assertRaises(ValueError) as ctx:
            ask.build_batch_payload(["Alpha", "   "])
        self.assertIn("entry 2", str(ctx.exception))


class PostBatchTest(unittest.TestCase):
    def test_posts_exactly_one_item_for_the_whole_batch(self):
        """The arm's whole point: N rows, ONE card."""
        captured = {}
        calls = []

        def fake_urlopen(req, timeout=None, **kwargs):
            calls.append(req.full_url)
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": "batch1"})

        out = io.StringIO()
        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post_batch(batch_args(task=["Alpha", "Beta", "Gamma"]), out=out)

        self.assertEqual(rc, 0)
        # Count POSTS, not every request: the producer-kind resolver reads the
        # session ledger first, and that read is not a card. The contract under
        # test is "N rows, ONE card", so a GET must not be counted as one.
        posts = [url for url in calls if url.rstrip("/").endswith("/api/1.0/attention")]
        self.assertEqual(len(posts), 1, calls)
        body = captured["body"]
        self.assertEqual(body["answer_mechanism"], "message")
        # ⚠️ Both new defaults are pinned HERE as well as on `post`, and the
        # duplication is the point: the batch arm has its own `add_parser` block,
        # so `--liveness-ref` and `--expires-at` are declared twice and the two
        # blocks can drift independently. This is the arm that posts the
        # operator's approval card — the exact card whose silent loss this change
        # fixes — so leaving it unpinned would guard the demo path and not the
        # one that failed.
        self.assertEqual(body["liveness_ref"], "owner:session-a")
        self.assertIn("expires_at", body)
        self.assertIn("1. Alpha", body["payload"])
        self.assertIn("3. Gamma", body["payload"])
        self.assertIn("ITEM_ID: batch1", out.getvalue())

    def test_offers_no_options_so_the_answer_is_the_operators_own_words(self):
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": "batch1"})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            ask.cmd_post_batch(batch_args(), out=io.StringIO())

        self.assertNotIn("options", captured["body"])

    def test_carries_the_declared_risk_on_the_batch_arm_too(self):
        """The batch arm posts the operator's approval card, so it is the one that matters.

        ⚠️ `--risk` is declared on `post` AND on `post-batch` for the reason the
        comment above gives: the two `add_parser` blocks drift independently while
        both reach the same `_post_and_report` and therefore the same
        `post_question`. A flag added to one and not the other leaves that shared
        helper reading an attribute half its callers never set — not a
        hypothetical, which is why this spec exists.
        """
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": "batch1"})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post_batch(batch_args(risk="decision"), out=io.StringIO())

        self.assertEqual(rc, 0)
        self.assertEqual(captured["body"]["risk"], "decision")

    def test_refuses_without_a_producer_id(self):
        out = io.StringIO()
        with mock.patch.dict(os.environ, {}, clear=True):
            rc = ask.cmd_post_batch(batch_args(producer_id=""), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out.getvalue())

    def test_refuses_a_blank_row_without_reaching_the_store(self):
        out = io.StringIO()

        def fake_urlopen(req, timeout=None, **kwargs):
            raise AssertionError("a refused batch must not reach the store")

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post_batch(batch_args(task=["Alpha", ""]), out=out)

        self.assertEqual(rc, 2)
        self.assertIn("entry 2", out.getvalue())


class BuildOptionsTest(unittest.TestCase):
    def test_marks_the_named_option_recommended(self):
        options = ask.build_options(["the board", "the tab"], "the board")
        self.assertEqual(
            options,
            [
                {"label": "the board", "recommended": True},
                {"label": "the tab", "recommended": False},
            ],
        )

    def test_no_recommendation_marks_none(self):
        options = ask.build_options(["a", "b"], "")
        self.assertEqual([o["recommended"] for o in options], [False, False])

    def test_recommend_outside_the_labels_is_refused(self):
        with self.assertRaises(ValueError) as ctx:
            ask.build_options(["a", "b"], "c")
        self.assertIn("not one of the --option labels", str(ctx.exception))

    def test_empty_label_is_refused(self):
        with self.assertRaises(ValueError):
            ask.build_options(["a", "  "], "")


class ManagerSettleableOnlyTest(unittest.TestCase):
    """Class 2 of the board-noise task: a card with no operator-owned option.

    The rule is deliberately `all`, not `any`. `attention-log.py`'s
    `manager_settleable` judges the RECOMMENDED option and lets an
    operator-owned alternative sit beside it, so that card is a real question.
    Here there is no alternative anywhere on the card, so nothing on it asks the
    operator for anything a manager cannot do itself.
    """

    def setUp(self):
        # Scoping is exercised on its own below; every other case is about the
        # option set, so pin "the asker is a manager" rather than depending on
        # this machine's registry.
        self._is_manager = ask.is_manager_session
        ask.is_manager_session = lambda guard, pid: True
        self.addCleanup(setattr, ask, "is_manager_session", self._is_manager)

    def opts(self, *labels):
        return [{"label": l, "recommended": i == 0} for i, l in enumerate(labels)]

    def test_every_option_manager_owned_is_settleable(self):
        self.assertTrue(ask.manager_settleable_only(
            self.opts("open the row", "file the task"), "s1"))

    def test_one_operator_owned_option_makes_it_a_real_question(self):
        # The boundary the rule must not cross. A card carrying an
        # operator-owned choice stays a real question even when the other
        # option is manager-owned, and refusing it takes the decision away.
        self.assertFalse(ask.manager_settleable_only(
            self.opts("open the row", "leave it held"), "s1"))

    def test_no_options_is_not_settleable(self):
        # The option-less card is the free-text ask; there is no recommendation
        # to judge, and `kind: text` is a legitimate answer shape for it.
        self.assertFalse(ask.manager_settleable_only([], "s1"))

    def test_a_worker_is_never_settleable(self):
        # The guard's own rule: a worker offering a manager-owned menu is
        # ALLOWED (`REASON_NON_MANAGER`), because it cannot take the action
        # itself. Refusing its card would tell it to do something it may not do.
        ask.is_manager_session = lambda guard, pid: False
        self.assertFalse(ask.manager_settleable_only(
            self.opts("open the row", "file the task"), "worker-1"))

    def test_fails_open_when_the_guard_is_missing(self):
        # Refusing a real question strands the asking session — strictly worse
        # than one low-value card, the same trade the Stop-closer rule refuses.
        original = ask.GUARD
        ask.GUARD = "/nonexistent/manager-menu-guard.py"
        try:
            self.assertFalse(ask.manager_settleable_only(
                self.opts("open the row", "file the task"), "s1"))
        finally:
            ask.GUARD = original


class PostRefusalTest(unittest.TestCase):
    """`cmd_post` refuses a manager-settleable card unless `--force` is passed.

    ⚠️ `post_args` carries an explicit `force=False`. Inherited from the Mock it
    would be a truthy child Mock, and every case here would pass while the
    refusal never ran.
    """

    def setUp(self):
        self._pred = ask.manager_settleable_only
        self._post = ask._post_and_report
        ask.manager_settleable_only = lambda opts, pid="": True
        self.posted = []
        ask._post_and_report = lambda *a, **k: self.posted.append(a) or 0
        self.addCleanup(setattr, ask, "manager_settleable_only", self._pred)
        self.addCleanup(setattr, ask, "_post_and_report", self._post)

    def test_refuses_and_posts_nothing(self):
        out = io.StringIO()
        rc = ask.cmd_post(post_args(option=["open the row"]), out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out.getvalue())
        # The remedy for the priority case must be named: "include one option
        # the operator owns" is impossible when every option is manager-owned.
        self.assertIn("free text", out.getvalue())
        self.assertEqual(self.posted, [])

    def test_force_posts_anyway(self):
        out = io.StringIO()
        rc = ask.cmd_post(post_args(option=["open the row"], force=True), out)
        self.assertEqual(rc, 0)
        self.assertNotIn("REFUSED", out.getvalue())
        self.assertEqual(len(self.posted), 1)


class ProducerKindTest(unittest.TestCase):
    """The store validates `producer_kind` against a closed enum and rejects an
    unknown value with a `400` naming the field, so an invented kind used to cost
    a round trip and read as a store fault rather than a bad argument. `choices=`
    refuses it client-side instead, which is correct only while this tuple still
    carries the five the store accepts.

    ⚠️ **Nothing here checks that against the store.** The enum's source is
    `attention-controller` `pkg/producer-kind.go`, a sibling repo this suite does
    not read, so the second case pins the tuple to the five values this repo
    *records* — the comment block at `scripts/pod-attention.py:104` and its mirror
    in `test_pod_attention.py`. A local edit that widens or narrows the tuple
    fails there; a change on the store's side passes silently, and the e2e is what
    catches that.
    """

    def test_an_invented_kind_is_refused_before_the_store_is_asked(self):
        for argv in (
            ["post", "--dedup-key", "k", "--payload", "p"],
            ["post-batch", "--dedup-key", "k", "--task", "t"],
        ):
            with self.subTest(cmd=argv[0]):
                err = io.StringIO()
                with mock.patch("sys.stderr", err):
                    with self.assertRaises(SystemExit) as ctx:
                        ask.main(argv + ["--producer-kind", "worker"])
                self.assertEqual(ctx.exception.code, 2)
                # Asserting only the exit code would not discriminate: a missing
                # required argument also exits 2. The refusal must name the
                # offending value, which is the whole point of the client-side
                # check over the store's round-trip rejection.
                self.assertIn("invalid choice", err.getvalue())
                self.assertIn("worker", err.getvalue())

    def test_the_accepted_kinds_are_pinned_to_the_recorded_five(self):
        # The recorded five, not a read of the store's Go source — see the class
        # docstring. A divergence on the store's side is the e2e's to catch.
        self.assertEqual(
            ask.PRODUCER_KINDS,
            ("session", "manager", "agent", "cron", "dark-factory"),
        )


class PostTest(unittest.TestCase):
    def test_refuses_without_a_producer_id(self):
        out = io.StringIO()
        with mock.patch.dict(os.environ, {}, clear=True):
            rc = ask.cmd_post(post_args(producer_id=""), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out.getvalue())
        self.assertIn("poll it back", out.getvalue())

    def test_posts_the_declaration_and_prints_the_item_id(self):
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["url"] = req.full_url
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        out = io.StringIO()
        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post(
                post_args(option=["the board", "the tab"], recommend="the board"),
                out=out,
            )

        self.assertEqual(rc, 0)
        self.assertTrue(captured["url"].endswith("/api/1.0/attention"))
        body = captured["body"]
        self.assertEqual(body["producer_id"], "session-a")
        # ⚠️ `owner:`, not `session:` — and this assertion is load-bearing rather
        # than cosmetic. A `session:` ref ties the card to the life of the
        # session that posted it, and the store prunes an open asked item whose
        # liveness subject is gone, removing its history row with it — so a
        # manager's card was deleted the moment the manager's session ended,
        # after a `201` and with nothing reported to the producer. Measured
        # 2026-10-06: a fleet restart killed the poster and the operator's
        # approval question vanished silently.
        self.assertEqual(body["liveness_ref"], "owner:session-a")
        self.assertEqual(body["answer_mechanism"], "message")
        self.assertEqual(body["options"][0], {"label": "the board", "recommended": True})
        self.assertIn(f"ITEM_ID: {STORE_ITEM_ID}", out.getvalue())

    def test_posts_the_declared_risk(self):
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post(post_args(risk="risk"), out=io.StringIO())

        self.assertEqual(rc, 0)
        self.assertEqual(captured["body"]["risk"], "risk")

    def test_omits_risk_when_none_was_declared(self):
        """Absent, never empty — the same distinction `context` draws below.

        The schema reads an absent `risk` as "the producer declared nothing"
        and renders `decision`. A present "" would instead be a field holding an
        undeclared value, and the store's validator would have to decide what
        that means.
        """
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post(post_args(), out=io.StringIO())

        self.assertEqual(rc, 0)
        self.assertNotIn("risk", captured["body"])

    def test_offers_only_the_levels_the_store_declares(self):
        # Pinning the tuple is what keeps the poster's list and the store's
        # AvailableRisks from drifting apart silently; the store validates the
        # value, so a fourth level here would be rejected at push time.
        self.assertEqual(ask.RISKS, ("routine", "decision", "risk"))

    def test_expires_at_defaults_to_a_bound_so_an_owner_card_cannot_live_forever(self):
        """The other half of the `owner:` default, and it has to ship with it.

        ⚠️ An `owner:` item is never pruned by liveness — `OwnerLivenessModel`
        returns true unconditionally, because a human owner's absence cannot be
        read from the session registry. So the producer's life stopped being the
        bound at exactly the moment the card stopped dying with it, and this
        field is what replaced it. Without a default the board would only grow.
        """
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        # ⚠️ Pin the documented default, not just the arithmetic. Reading the TTL
        # from the same source the code reads makes the window assertion below
        # pass for ANY value of it, so without this line a drift in the default
        # would be invisible to the suite. Asserting the literal is safe only
        # because `DEFAULT_ASK_TTL_HOURS` is now itself a literal — the
        # environment is read on the posting path (`_ask_ttl_hours`), not at
        # import, so a host with `ATTENTION_ASK_TTL_HOURS` set does not fail here.
        self.assertEqual(ask.DEFAULT_ASK_TTL_HOURS, 24)

        before = datetime.now(timezone.utc)
        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            ask.cmd_post(post_args(), out=io.StringIO())
        after = datetime.now(timezone.utc)

        sent = datetime.fromisoformat(captured["body"]["expires_at"])
        ttl = timedelta(hours=ask._ask_ttl_hours())
        self.assertGreaterEqual(sent, before + ttl)
        self.assertLessEqual(sent, after + ttl)

    def test_an_explicit_expires_at_wins_over_the_default(self):
        """The default must not swallow a caller who knows its own bound."""
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            ask.cmd_post(
                post_args(expires_at="2030-01-01T00:00:00+00:00"),
                out=io.StringIO(),
            )

        self.assertEqual(captured["body"]["expires_at"], "2030-01-01T00:00:00+00:00")

    def test_an_explicit_liveness_ref_still_wins_over_the_owner_default(self):
        """The escape hatch back to the old behaviour, and it must stay open.

        ⚠️ A caller that genuinely wants a card to die with its producer has to
        be able to ask for that — the `session:` default was not merely wrong,
        it was wrong as a DEFAULT. Pinning the override is what keeps the change
        a default rather than a removal.
        """
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            ask.cmd_post(
                post_args(liveness_ref="session:session-a"),
                out=io.StringIO(),
            )

        self.assertEqual(captured["body"]["liveness_ref"], "session:session-a")

    def test_a_truncated_liveness_ref_is_refused_before_the_store_is_asked(self):
        """A prefix copied out of a dedup key is not a delivery target.

        ⚠️ The store cannot tell `owner:aaf410bf` from a producer label, so it
        accepts the post and the card dies at delivery as "has no live process
        with a tty" — a dead session that never existed. The refusal has to land
        here, before the store call, or the caller sees a `201` and a card that
        never arrives. Measured 2026-12-07: a session posted
        `--liveness-ref owner:aaf410bf`, having read the 8-character id as one.
        """
        for ref in ("owner:aaf410bf", "owner:AAF410BF", "session:0123456789ab"):
            calls = []

            def fake_urlopen(req, timeout=None, **kwargs):
                calls.append(req.full_url)
                return FakeResponse({"item_id": STORE_ITEM_ID})

            out = io.StringIO()
            with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
                rc = ask.cmd_post(post_args(liveness_ref=ref), out=out)

            self.assertEqual(rc, 2, ref)
            self.assertIn("REFUSED:", out.getvalue())
            self.assertIn(ref, out.getvalue())
            self.assertEqual(calls, [], ref)

    def test_a_full_uuid_and_a_dashless_one_are_accepted(self):
        """The two legitimate UUID forms, so the refusal is scoped to truncation.

        A 32-character hex subject is a valid dashless UUID; a 36-character
        dashed one never matches the hex-only pattern at all.
        """
        for ref in (
            "owner:1e9dfc74-51df-4d16-90ec-ad121078e109",
            "owner:1e9dfc7451df4d1690ecad121078e109",
        ):
            captured = {}

            def fake_urlopen(req, timeout=None, **kwargs):
                captured["body"] = json.loads(req.data.decode())
                return FakeResponse({"item_id": STORE_ITEM_ID})

            with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
                rc = ask.cmd_post(post_args(liveness_ref=ref), out=io.StringIO())

            self.assertEqual(rc, 0, ref)
            self.assertEqual(captured["body"]["liveness_ref"], ref)

    def test_every_producer_label_still_posts(self):
        """No current producer id is hex-only, so the refusal needs no allowlist.

        The four `^PRODUCER_ID` constants plus the store's `sweep-gate` label —
        each carries a non-hex character, which is what keeps the rule scoped to
        misuse rather than to labels.
        """
        for label in (
            "drive-escalate",
            "exit-observer-keeper",
            "fleet-keeper",
            "keeper-census",
            "sweep-gate",
        ):
            captured = {}

            def fake_urlopen(req, timeout=None, **kwargs):
                captured["body"] = json.loads(req.data.decode())
                return FakeResponse({"item_id": STORE_ITEM_ID})

            with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
                rc = ask.cmd_post(
                    post_args(producer_id=label, liveness_ref=f"owner:{label}"),
                    out=io.StringIO(),
                )

            self.assertEqual(rc, 0, label)
            self.assertEqual(captured["body"]["liveness_ref"], f"owner:{label}")

    def test_the_posted_liveness_model_is_in_the_recorded_store_enum(self):
        """The wire contract, asserted rather than assumed.

        ⚠️ A mocked `urlopen` runs no store validation, so a string equality on
        `liveness_ref` proves only that this script is self-consistent — it cannot
        see an invented model. `pod-attention.py` shipped `pod:<id>` and the store
        rejected **every** push with a 400 naming the field; the suite could not
        have caught it and an e2e did. This is the cheap local check that would
        have: the posted model must be one the store actually accepts.

        ⚠️ It is only as good as the recorded tuple, which itself drifted — see
        `STORE_LIVENESS_MODELS`. It is still worth having: it turns the record's
        next staleness into a local failure instead of a silent one.
        """
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            ask.cmd_post(post_args(), out=io.StringIO())

        model, _, value = captured["body"]["liveness_ref"].partition(":")
        self.assertIn(model, STORE_LIVENESS_MODELS)
        self.assertEqual(value, captured["body"]["producer_id"])

    def test_an_empty_ttl_env_var_is_unset_not_a_parse_error(self):
        """`VAR=` is what an unset shell variable expands to, and it must not throw.

        ⚠️ The regression this pins is not cosmetic: a bare `ATTENTION_ASK_TTL_HOURS=`
        used to raise ValueError before any subcommand dispatched — breaking
        `poll`, which never reads the TTL.

        ⚠️ The assertion is on the helper because that is where the read now
        lives: the environment is resolved on the POSTING path (`_ask_ttl_hours`),
        not at import, so there is no import-time failure left to reproduce from a
        subprocess. An earlier revision of this docstring said the opposite.
        """
        with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": ""}):
            self.assertEqual(ask._positive_float_env("ATTENTION_ASK_TTL_HOURS", 24), 24)
        with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": "6"}):
            self.assertEqual(ask._positive_float_env("ATTENTION_ASK_TTL_HOURS", 24), 6)
        with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": "   "}):
            self.assertEqual(ask._positive_float_env("ATTENTION_ASK_TTL_HOURS", 24), 24)
        # And the env→constant wiring, through the accessor the posting path
        # actually calls. `DEFAULT_ASK_TTL_HOURS` is a literal by design, so the
        # override has to be proven here rather than on the constant.
        with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": "6"}):
            self.assertEqual(ask._ask_ttl_hours(), 6)
        with mock.patch.dict(os.environ, {}, clear=False):
            os.environ.pop("ATTENTION_ASK_TTL_HOURS", None)
            self.assertEqual(ask._ask_ttl_hours(), 24)

    def test_a_nan_inf_or_non_positive_ttl_is_refused_by_name(self):
        """The values that PARSE but cannot be a TTL, each refused loudly.

        ⚠️ A bare `except ValueError` is not enough, and the failures differ in
        kind. `nan` and `inf` sail past the parse and blow up later inside
        `timedelta` — `ValueError` for nan, `OverflowError` for inf — neither
        caught on the post path, so the operator gets a bare traceback from the
        helper whose entire job is to prevent one. A non-positive TTL is worse
        than a crash: it yields an `expires_at` of *now*, the store removes the
        item on the first read, and the card vanishes after a `201` — the exact
        defect this change exists to fix, reachable from one env var.
        """
        for bad in ("nan", "inf", "-inf", "0", "-1", "abc"):
            with self.subTest(value=bad):
                with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": bad}):
                    with self.assertRaises(ask._ConfigRefused) as caught:
                        ask._positive_float_env("ATTENTION_ASK_TTL_HOURS", 24)
                    # Names the variable AND the offending value — a bare "bad
                    # value" would not say which knob to go and fix.
                    self.assertIn("ATTENTION_ASK_TTL_HOURS", str(caught.exception))
                    self.assertIn(bad, str(caught.exception))

    def test_an_unusable_explicit_expires_at_is_refused(self):
        """The flag path needs the env path's guard, and for the same reason.

        ⚠️ A deadline already in the past is removed by the store on the first
        read, so the card vanishes after a `201` — this change's own defect,
        reachable here with no clock skew and no env var at all. A timestamp with
        no offset is refused too: it cannot be compared against the store's
        clock. `urlopen` is deliberately unmocked, so a refusal that reached the
        store fails loudly instead of passing.
        """
        for bad in ("not-a-date", "2020-01-01T00:00:00+00:00", "2030-01-01T00:00:00"):
            with self.subTest(value=bad):
                out = io.StringIO()
                rc = ask.cmd_post(post_args(expires_at=bad), out=out)
                self.assertEqual(rc, 2)
                self.assertIn("REFUSED:", out.getvalue())
                self.assertIn("--expires-at", out.getvalue())

    def test_a_bad_ttl_env_is_refused_on_stdout_with_exit_two(self):
        """The refusal CONTRACT, driven through the command a caller actually runs.

        ⚠️ Asserting `_ConfigRefused` on the helper is not this test, and the
        difference is the regression. An earlier revision put the message on
        stderr and exited 1 — this script's *store failed* code — and the
        try/except that fixes it lives in `_post_and_report`, which a later edit
        could drop with the suite staying green. Both halves are pinned: the
        token on `out`, and the code. `urlopen` is deliberately NOT mocked, so a
        refusal that reached the store fails loudly here instead of passing.
        """
        out = io.StringIO()
        with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": "0"}):
            rc = ask.cmd_post(post_args(), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out.getvalue())
        self.assertIn("ATTENTION_ASK_TTL_HOURS", out.getvalue())

    def test_a_bad_ttl_env_is_refused_on_the_batch_arm_too(self):
        """Both posting arms, because each has its own refusal path to `out`."""
        out = io.StringIO()
        with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": "1e30"}):
            rc = ask.cmd_post_batch(batch_args(), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out.getvalue())

    def test_a_large_finite_ttl_is_refused_rather_than_overflowing(self):
        """The upper bound, which `isfinite` alone does not provide.

        ⚠️ `1e30` is finite and positive, so it passes every guard but the upper
        one and then raises `OverflowError` inside `timedelta(hours=...)` —
        uncaught, a bare traceback and exit 1. Same failure the helper exists to
        prevent, one bound short.
        """
        out = io.StringIO()
        with mock.patch.dict(os.environ, {"ATTENTION_ASK_TTL_HOURS": "1e30"}):
            rc = ask.cmd_post(post_args(), out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED:", out.getvalue())

    def test_empty_optionals_are_omitted_not_sent_blank(self):
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            ask.cmd_post(post_args(), out=io.StringIO())

        body = captured["body"]
        # ⚠️ `expires_at` is deliberately NOT in this list any more. Omitting it
        # left every card unbounded, which was harmless only while the store
        # pruned a dead producer's ask on the next read. The `owner:` liveness
        # default stops that prune, so the bound moved from "the producer's
        # life" to this field and the poster now always declares one.
        for key in ("context", "options"):
            self.assertNotIn(key, body, f"{key} must be omitted when empty, not sent as ''")
        self.assertIn("expires_at", body)

    def test_present_optionals_are_sent(self):
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            ask.cmd_post(
                post_args(context="why", option=["a"], expires_at="2030-01-01T00:00:00Z"),
                out=io.StringIO(),
            )

        body = captured["body"]
        self.assertEqual(body["context"], "why")
        # ⚠️ A FUTURE date, deliberately. This fixture read `2026-10-01` until the
        # flag path gained the same past-deadline guard the env path has — at
        # which point it stopped being a valid input and this test started
        # failing, which is the guard working. A fixture with a date that rots is
        # a fixture that will fail again; 2030 is far enough out to be a
        # statement rather than a countdown.
        self.assertEqual(body["expires_at"], "2030-01-01T00:00:00Z")
        self.assertEqual(len(body["options"]), 1)

    def test_store_rejection_is_reported_with_its_detail(self):
        def fake_urlopen(req, timeout=None, **kwargs):
            raise urllib.error.HTTPError(
                req.full_url, 400, "Bad Request", None, io.BytesIO(b'{"error":"options not allowed"}')
            )

        out = io.StringIO()
        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post(post_args(), out=out)

        self.assertEqual(rc, 1)
        self.assertIn("400", out.getvalue())
        self.assertIn("options not allowed", out.getvalue())


OPERATOR_CLIENT = {
    "user_agent": "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) "
                  "AppleWebKit/537.36 (KHTML, like Gecko) Chrome/153.0.0.0 Safari/537.36",
    "remote_addr": "127.0.0.1:63415",
    "automation": False,
}


def answered_lines(text):
    """Only the lines that ARE an answer.

    ⚠️ A bare `assertNotIn("ANSWERED:", text)` is not this check:
    `NOT_OPERATOR_ANSWERED:` contains `ANSWERED:`, so it would fail on exactly
    the output it is meant to accept.
    """
    return [line for line in text.splitlines() if line.startswith("ANSWERED:")]


def answered_at_lines(text):
    """Only the `ANSWERED_AT:` lines — the flag's whole surface."""
    return [line for line in text.splitlines() if line.startswith("ANSWERED_AT:")]


# An answered item as the store returns it, carrying the timestamp the flag
# renders. One fixture, reused by every `--answered-at` case, so a change to the
# shape cannot make one test pass while another silently exercises a different
# payload.
ANSWERED_ITEM = {
    "item_id": STORE_ITEM_ID,
    "state": "answered",
    "answer": {"kind": "option", "value": "the board"},
    "answered_by": "attention-board",
    "answered_client": OPERATOR_CLIENT,
    "answered_at": "2026-11-11T21:52:03+01:00",
}


class PollTest(unittest.TestCase):
    def poll(self, item, answered_at=False, target=False):
        with mock.patch.object(
            ask.urllib.request, "urlopen", lambda req, timeout=None, **kwargs: FakeResponse(item)
        ):
            out = io.StringIO()
            rc = ask.cmd_poll(STORE_ITEM_ID, out=out, answered_at=answered_at, target=target)
        return rc, out.getvalue()

    def test_poll_default_output_has_no_target_line(self):
        # Opt-in: an existing consumer's output stays byte-identical.
        _, text = self.poll(dict(ANSWERED_ITEM))
        self.assertNotIn("CARD_TARGET:", text)

    def test_poll_target_flag_names_the_tier(self):
        item = dict(ANSWERED_ITEM)
        item["target"] = "goal:Some Goal"
        _, text = self.poll(item, target=True)
        self.assertIn("CARD_TARGET: goal:Some Goal", text)

    def test_poll_target_flag_reads_an_empty_target_as_operator(self):
        # The schema's fail-open default, and the same reading IsOperator() gives
        # it: a pre-migration card is the operator's, not a tier nobody can name.
        _, text = self.poll(dict(ANSWERED_ITEM), target=True)
        self.assertIn("CARD_TARGET: operator", text)

    def test_poll_target_flag_covers_the_open_terminal(self):
        # OPEN is the state a manager faces when it needs to know whose card it
        # is reading, so the flag must cover it — not only the answered terminals.
        _, text = self.poll(
            {"item_id": STORE_ITEM_ID, "state": "open", "target": "goal:Some Goal"},
            target=True,
        )
        self.assertIn("OPEN", text)
        self.assertIn("CARD_TARGET: goal:Some Goal", text)

    def test_poll_renders_a_permission_decision_as_the_answer(self):
        # A permission card's answer IS its verdict: the store records `decision`
        # and no `answer` text. Rendering nothing made an answered permission card
        # print the same line a failed delivery produces, which reads as the bug.
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "decision": "allow",
                "answered_by": "supervisor:gate-answerer",
            }
        )
        self.assertIn("ANSWERED: decision: allow", text)
        self.assertNotIn("no answer content recorded", text)

    def test_poll_prefers_the_answer_text_over_the_decision(self):
        # An item carrying both is refused by the store, so this only pins the
        # precedence should one ever arrive: the answer is the operator's words.
        item = dict(ANSWERED_ITEM)
        item["decision"] = "allow"
        _, text = self.poll(item)
        self.assertIn("ANSWERED: option: the board", text)
        self.assertNotIn("decision: allow", text)

    def test_poll_still_reports_nothing_when_neither_is_recorded(self):
        # The honest terminal for an attributed item that carries no content at
        # all — the decision fallback must not turn this into a fake answer.
        _, text = self.poll(
            {"item_id": STORE_ITEM_ID, "state": "answered", "answered_by": "attention-board"}
        )
        self.assertIn("ANSWERED: (no answer content recorded; item is answered)", text)

    def test_open_item_reads_as_open(self):
        rc, text = self.poll({"item_id": STORE_ITEM_ID, "state": "open"})
        self.assertEqual(rc, 0)
        self.assertIn("OPEN", text)

    def test_option_answer_is_rendered_with_its_value(self):
        rc, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answer": {"kind": "option", "value": "the board"},
                "answered_by": "attention-board",
                # An operator answer carries the store-read client record. It is
                # in the fixture because the poll now gates on it: without one
                # the same payload reads NOT_OPERATOR_ANSWERED, which is the
                # fail-closed rule and not a rendering change.
                "answered_client": {
                    "user_agent": "Mozilla/5.0 (Macintosh) Chrome/153.0.0.0",
                    "remote_addr": "127.0.0.1:63415",
                    "automation": False,
                },
            }
        )
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: option: the board", text)
        self.assertIn("ANSWERED_BY: attention-board", text)
        # The client evidence is what separates a board click from a script, so
        # it must be readable from `poll` without grepping the controller's log.
        self.assertIn(
            "ANSWERED_CLIENT: Mozilla/5.0 (Macintosh) Chrome/153.0.0.0 @ 127.0.0.1:63415",
            text,
        )

    def test_script_answer_renders_a_distinct_client(self):
        rc, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answer": {"kind": "option", "value": "the board"},
                "answered_by": "attention-board",
                "answered_client": {
                    "user_agent": "curl/8.7.1",
                    "remote_addr": "127.0.0.1:63416",
                    "automation": False,
                },
            }
        )
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED_CLIENT: curl/8.7.1 @ 127.0.0.1:63416", text)
        self.assertNotIn("Chrome", text)

    def test_forwarded_for_renders_beside_the_peer_address(self):
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answer": {"kind": "option", "value": "the board"},
                "answered_by": "attention-board",
                "answered_client": {
                    "user_agent": "curl/8.7.1",
                    "remote_addr": "127.0.0.1:63417",
                    "forwarded_for": "203.0.113.7",
                },
            }
        )
        # Beside, never instead of: the header is caller-set, so the peer
        # address stays the unspoofable half of the line.
        self.assertIn(
            "ANSWERED_CLIENT: curl/8.7.1 @ 127.0.0.1:63417 (forwarded_for: 203.0.113.7)",
            text,
        )

    def test_item_without_a_recorded_client_prints_no_client_line(self):
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "closed",
                "answered_by": "attention-board",
            }
        )
        # The actor line proves the terminal ran and would have carried a client
        # had the store recorded one — so the absence below is a real absence.
        self.assertIn("ANSWERED_BY: attention-board", text)
        self.assertNotIn("ANSWERED_CLIENT:", text)

    def test_skip_is_rendered_without_a_trailing_value(self):
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answer": {"kind": "skip"},
                "answered_client": {"user_agent": "curl/8.7.1", "remote_addr": "127.0.0.1:1"},
            }
        )
        self.assertIn("ANSWERED: skip", text)
        # A trailing colon-space would read as a truncated option answer.
        self.assertNotIn("skip:", text)

    def test_answer_with_no_client_is_not_operator_answered(self):
        # ⚠️ The fail-closed case, and the one this change exists for: an answer
        # recorded before `answered_client` existed, or posted by a client the
        # store could not describe. It must NOT satisfy a caller's gate.
        rc, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answer": {"kind": "option", "value": "the board"},
                "answered_by": "attention-board",
                "answered_at": "2026-09-26T20:19:18Z",
            }
        )
        self.assertEqual(rc, 0)
        self.assertEqual(answered_lines(text), [])
        self.assertIn("NOT_OPERATOR_ANSWERED: option: the board", text)

    def test_automation_true_is_not_operator_answered(self):
        # The positive control for a scripted click: the page reports
        # navigator.webdriver, the store records it, and the gate stays shut.
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answer": {"kind": "option", "value": "the board"},
                "answered_by": "attention-board",
                "answered_client": {
                    "user_agent": "Mozilla/5.0 (Macintosh) Chrome/153.0.0.0",
                    "remote_addr": "127.0.0.1:55022",
                    "automation": True,
                },
            }
        )
        self.assertEqual(answered_lines(text), [])
        self.assertIn("NOT_OPERATOR_ANSWERED:", text)
        self.assertIn("automation: true", text)

    def test_ack_close_with_no_client_is_not_operator_answered(self):
        # The close path, which writes `answered_by` and never `answered_at`.
        # A consumer reading `closed` as resolved would release the gate here.
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "closed",
                "answered_by": "attention-board",
            }
        )
        self.assertIn("NOT_OPERATOR_ANSWERED:", text)
        self.assertIn("item is closed", text)

    def test_multi_question_answer_is_rendered_from_answers(self):
        # ⚠️ `answer` and `answers` are mutually exclusive by construction: an
        # item carrying `questions` is answered through `answers`, one entry per
        # tab. A renderer that read only `answer` would call this item
        # contentless, which is the state a manager polls to escape.
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answered_at": "2026-09-26T21:01:27Z",
                "answered_by": "attention-board",
                "answered_client": OPERATOR_CLIENT,
                "questions": [{"tab": "Only", "payload": "Pick one?"}],
                "answers": [{"question": "Only", "kind": "option", "value": "A"}],
            }
        )
        self.assertIn("ANSWERED: Only: option: A", text)

    def test_multiple_pick_answer_renders_its_values(self):
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answered_at": "2026-09-26T21:01:27Z",
                "answered_client": OPERATOR_CLIENT,
                "answers": [
                    {"question": "Chores", "kind": "option",
                     "values": ["Broken wikilinks", "Huge pages"]},
                ],
            }
        )
        self.assertIn("ANSWERED: Chores: option: Broken wikilinks, Huge pages", text)

    def test_answered_permission_item_is_not_reported_as_open(self):
        # A permission item carries a `decision` and never an `answer`, and the
        # schema keeps the two apart on purpose — so `describe_answer` reads
        # neither for it. It must still not read OPEN: the item DID move, and
        # `OPEN` would invite a caller to keep polling a settled gate.
        # ⚠️ The decision is now rendered at the poll site, so this card no
        # longer prints the contentless line a failed delivery produces — the
        # two used to be indistinguishable, which is what made a settled gate
        # read as an unanswered one.
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answered_at": "2026-09-26T21:01:27Z",
                "answered_by": "attention-board",
                "answered_client": OPERATOR_CLIENT,
                "decision": "allow",
            }
        )
        self.assertIn("ANSWERED: decision: allow", text)
        self.assertNotIn("\nOPEN", text)
        self.assertNotIn("no answer content recorded", text)

    def test_attributed_item_with_no_content_names_its_state_not_closed(self):
        # `closed` is a different transition. Saying it here would misdescribe
        # what happened to the item.
        _, text = self.poll(
            {
                "item_id": STORE_ITEM_ID,
                "state": "answered",
                "answered_at": "2026-09-26T21:01:27Z",
                "answered_client": OPERATOR_CLIENT,
            }
        )
        self.assertIn("item is answered", text)
        self.assertNotIn("item is closed", text)

    def test_reaped_close_with_no_actor_does_not_read_as_open(self):
        # ⚠️ Reversed 2026-10-27. This shape — `closed`, no `answered_at`, no
        # `answered_by` — is the no-actor close, and it used to print OPEN so
        # that a reap stayed distinct from an acknowledgement. It bought that at
        # the cost of the pair that actually fails: a reaped close and a LIVE
        # gate both printed OPEN, and on 2026-10-27 `poll` and `answer` disagreed
        # about one card seconds apart because of it. The store cannot name the
        # cause either — an empty-body close comes from the dead-session sweep,
        # the compact-crossing clear, a forwarded SessionEnd and
        # `close_session_approval`, and the last is not a producer exit at all —
        # so OPEN is not a claim this record can support. A reap now shares
        # NOT_OPERATOR_ANSWERED with an acknowledgement — they are separated by
        # `ANSWERED_BY:`, which an acknowledgement carries and a reap cannot,
        # not by the terminal word. The word that used to separate them also
        # meant "a live gate is waiting", and that is the overload given up.
        rc, text = self.poll({"item_id": STORE_ITEM_ID, "state": "closed"})
        self.assertEqual(rc, 0)
        self.assertIn("NOT_OPERATOR_ANSWERED", text)
        self.assertNotIn("OPEN", text)

    def test_record_with_no_state_does_not_read_as_open(self):
        # ⚠️ The fail-closed half of the guard, and the one shape it was added
        # for that had no fixture. `state` is what the OPEN branch keys on, so a
        # record carrying none must not be claimed as open. It must also not be
        # *described* as open: `classify` used to default an absent state to
        # `open`, so this record printed `NOT_OPERATOR_ANSWERED: (no answer
        # content recorded; item is None) -- no answer recorded (state open)` —
        # naming the very state the gate had just rejected.
        rc, text = self.poll({"item_id": STORE_ITEM_ID})
        self.assertEqual(rc, 0)
        self.assertIn("NOT_OPERATOR_ANSWERED", text)
        self.assertNotIn("OPEN", text)
        self.assertIn("no answer recorded (state unreadable)", text)

    def test_answer_absent_and_state_not_open_does_not_read_as_open(self):
        # The same guard, second shape: an `answered` record carrying no
        # `answered_at` classifies as NOTHING, and OPEN is the one terminal that
        # must not be printed for a record which has left `open`. The arm cannot
        # render a `decision` as answer content, so it says it has no answer
        # recorded rather than claiming the gate is still waiting.
        rc, text = self.poll(
            {"item_id": STORE_ITEM_ID, "state": "answered", "decision": "allow"}
        )
        self.assertEqual(rc, 0)
        self.assertIn("NOT_OPERATOR_ANSWERED", text)
        self.assertNotIn("OPEN", text)

    # --- `--answered-at` is opt-in and the default output is byte-identical ---
    #
    # The flag exists for `claude-wrapper fleet-keeper`, which bounds how long an answered
    # resume may wait from when the OPERATOR answered rather than from when the
    # keeper first noticed. Every existing consumer (`pod-attention.py`,
    # `answered-attribution.py`, the hooks) reads the default output, so the
    # contract is that `ANSWERED_AT:` appears only when the flag is passed.
    #
    # ⚠️ **The gate is pinned at two layers, and neither layer alone is enough.**
    # The function-level pair fails if the flag is ignored (zero lines where one
    # is expected) and if it is made the default inside `cmd_poll` (a line where
    # none is expected) — but it never touches argparse, so flipping the
    # `--answered-at` default or breaking the `answered_at=args.answered_at`
    # wiring would leave it green. `test_cli_wires_the_flag_through` closes that
    # half.

    def test_default_poll_prints_no_answered_at_line(self):
        # The contract the opt-in gate exists to keep: an answered item polled
        # without the flag renders exactly as it did before the flag existed.
        rc, text = self.poll(ANSWERED_ITEM)
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: option: the board", text)
        self.assertEqual(answered_at_lines(text), [])

    def test_answered_at_flag_prints_exactly_one_rfc3339_line(self):
        # And with the flag, exactly one line -- not zero (flag ignored) and not
        # two (a duplicated print).
        rc, text = self.poll(ANSWERED_ITEM, answered_at=True)
        self.assertEqual(rc, 0)
        lines = answered_at_lines(text)
        self.assertEqual(len(lines), 1, text)
        self.assertEqual(lines[0], "ANSWERED_AT: 2026-11-11T21:52:03+01:00")

    def test_answered_at_flag_prints_nothing_when_the_item_carries_no_timestamp(self):
        # The flag gates a field, not the terminal: an answered item with no
        # `answered_at` must not gain an empty `ANSWERED_AT:` line. The ATTRIBUTED
        # terminal is asserted too, so a classification regression cannot make
        # this pass by rendering some other terminal.
        item = dict(ANSWERED_ITEM)
        item.pop("answered_at")
        rc, text = self.poll(item, answered_at=True)
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: option: the board", text)
        self.assertEqual(answered_at_lines(text), [])

    def test_cli_wires_the_flag_through(self):
        # The half the function-level tests cannot see: argparse's default and
        # the `answered_at=args.answered_at` call site. A flip of either leaves
        # every test above green while every CLI caller gets the wrong output.
        seen = []

        def record(item_id, out=None, answered_at=False, target=False):
            seen.append((item_id, answered_at, target))
            return 0

        with mock.patch.object(ask, "cmd_poll", record):
            ask.main(["poll", STORE_ITEM_ID])
            ask.main(["poll", STORE_ITEM_ID, "--answered-at"])
            ask.main(["poll", STORE_ITEM_ID, "--target"])
        self.assertEqual(
            seen,
            [
                (STORE_ITEM_ID, False, False),
                (STORE_ITEM_ID, True, False),
                (STORE_ITEM_ID, False, True),
            ],
        )

    def poll_error(self, code, body=b""):
        # fetch_item passes a Request to urlopen (it carries the auth header), so
        # the fake takes one and hands it straight back as the HTTPError's url.
        def fake(url, timeout=None, **kwargs):
            raise urllib.error.HTTPError(url, code, "err", None, io.BytesIO(body))

        with mock.patch.object(ask.urllib.request, "urlopen", fake):
            out = io.StringIO()
            rc = ask.cmd_poll(STORE_ITEM_ID, out=out)
        return rc, out.getvalue()

    def test_missing_item_names_the_item(self):
        rc, text = self.poll_error(404)
        self.assertEqual(rc, 1)
        self.assertIn(f"no such item {STORE_ITEM_ID}", text)

    def test_store_error_names_the_item_and_carries_the_detail(self):
        # A poll runs unattended on a loop tick, so a bare "store returned 500"
        # naming no item is not something a manager can act on.
        rc, text = self.poll_error(500, b'{"error":"boom"}')
        self.assertEqual(rc, 1)
        self.assertIn(STORE_ITEM_ID, text)
        self.assertIn("boom", text)

    # --- the id-shape guard -------------------------------------------------
    #
    # The control has to be two-sided. Before the guard, a short id and an
    # unknown full id both printed `FAILED: no such item <id>` and differed only
    # by the echoed id, so any assertion that the output merely *changed* passed
    # on the unfixed code. What discriminates is the pair below: a short id is
    # refused without the store being asked, and a well-formed id the store does
    # not hold still reads as absence (the 404 tests above, which now carry a
    # real 32-hex id).

    def test_a_short_id_is_refused_before_the_store_is_asked(self):
        # The store is mocked to blow up if it is reached at all: a refusal that
        # still issued the request would be a message change, not a guard.
        # `70eb5521` is the tick-127 id from the incident, verbatim.
        def explode(url, timeout=None, **kwargs):
            raise AssertionError(f"poll reached the store with {url!r}")

        with mock.patch.object(ask.urllib.request, "urlopen", explode):
            out = io.StringIO()
            rc = ask.cmd_poll("70eb5521", out=out)
        text = out.getvalue()
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", text)
        # The false negative the guard exists to remove: this must not be
        # readable as the item having gone away.
        self.assertNotIn("no such item", text)
        self.assertIn("NEITHER MEANS", text)

    def test_the_ledger_display_id_is_refused_too(self):
        # `open-items.py` mints its own 8-char id (`uuid.uuid4().hex[:8]`) and
        # `cmd_list` renders it. It is NOT a truncation of a store id -- it is
        # an unrelated uuid -- and it is equally unpollable, so the refusal has
        # to cover it without claiming it was truncated.
        def explode(url, timeout=None, **kwargs):
            raise AssertionError(f"poll reached the store with {url!r}")

        with mock.patch.object(ask.urllib.request, "urlopen", explode):
            out = io.StringIO()
            rc = ask.cmd_poll("8e1854a7", out=out)
        self.assertEqual(rc, 2)
        self.assertIn("REFUSED", out.getvalue())

    def test_a_well_formed_id_still_reaches_the_store(self):
        # The positive control: the guard refuses a shape, not everything. Every
        # other test in this class leans on it, since they all poll STORE_ITEM_ID.
        rc, text = self.poll({"item_id": STORE_ITEM_ID, "state": "open"})
        self.assertEqual(rc, 0)
        self.assertIn("OPEN", text)


class TransportFailureReportingTest(unittest.TestCase):
    """A timeout is a timeout, and it is not a claim about reachability.

    ⚠️ The two-sided control is the point of this class. A test that only checked
    the new wording appears would pass on a blanket relabel of *every* transport
    failure — which fixes the reported symptom while destroying the message in
    the one case it was written for (a genuinely refused connection). So every
    positive case below is paired with a refused-connection negative, and the
    pair is what discriminates.

    Measured 2026-10-12 against a listener that accepts and never answers: the
    old code printed `FAILED: attention store unreachable at
    http://127.0.0.1:18099 (timed out)` — a reachable store blamed for a network
    fault, because `socket.timeout` is an `OSError` and shared one clause with it.
    """

    def post(self, error):
        def explode(req, timeout=None, **kwargs):
            raise error

        with mock.patch.object(ask.urllib.request, "urlopen", explode):
            out = io.StringIO()
            rc = ask.cmd_post(post_args(), out=out)
        return rc, out.getvalue()

    def poll(self, error):
        # `fetch_item` passes a URL string, not a Request — the same asymmetry
        # `PollTest.poll_error` documents.
        def explode(url, timeout=None, **kwargs):
            raise error

        with mock.patch.object(ask.urllib.request, "urlopen", explode):
            out = io.StringIO()
            rc = ask.cmd_poll(STORE_ITEM_ID, out=out)
        return rc, out.getvalue()

    def test_a_post_timeout_names_the_timeout_and_its_value(self):
        rc, text = self.post(TimeoutError("timed out"))
        self.assertEqual(rc, 1)
        self.assertIn("did not answer within", text)
        self.assertIn(f"{ask.STORE_TIMEOUT:g}s", text)
        self.assertNotIn("unreachable at", text)

    def test_a_wrapped_post_timeout_is_read_from_the_url_error_reason(self):
        """The second spelling of the same fact, and it is not hypothetical.

        `urlopen` wraps an `OSError` raised around the request write, so a
        connect that timed out arrives as `URLError(reason=TimeoutError)` while a
        response read that timed out raises a bare `TimeoutError` past the
        wrapper. Both were reproduced on 2026-10-12 — the black hole gave the
        bare form, an unroutable host (`10.255.255.1`) the wrapped one.
        """
        rc, text = self.post(urllib.error.URLError(TimeoutError("timed out")))
        self.assertEqual(rc, 1)
        self.assertIn("did not answer within", text)
        self.assertNotIn("unreachable at", text)

    def test_a_post_timeout_states_the_item_may_exist_and_names_the_retry(self):
        """The half that matters, and it is measured rather than assumed.

        The store may have committed the card before the client gave up, so a
        bare "failed" reads as "nothing happened" while a live card sits on the
        board. Measured 2026-10-12: at a 0.15 s timeout against a store whose
        create path takes ~0.13 s, the client printed `FAILED` and the store had
        committed the item.
        """
        _, text = self.post(TimeoutError("timed out"))
        self.assertIn("UNKNOWN", text)
        self.assertIn("--dedup-key", text)

    def test_a_poll_timeout_does_not_claim_the_item_may_exist(self):
        """A poll writes nothing, so the same timeout carries no ambiguity.

        The caveat is a fact about the CALLER, not about the failure — which is
        why it is a parameter. A poll that claimed it would be telling the
        operator to re-post something it never posted.
        """
        rc, text = self.poll(TimeoutError("timed out"))
        self.assertEqual(rc, 1)
        self.assertIn("did not answer within", text)
        self.assertNotIn("unreachable at", text)
        self.assertNotIn("--dedup-key", text)

    def test_a_refused_post_still_reads_as_unreachable(self):
        rc, text = self.post(
            urllib.error.URLError(ConnectionRefusedError(61, "Connection refused"))
        )
        self.assertEqual(rc, 1)
        self.assertIn("unreachable at", text)
        self.assertNotIn("did not answer within", text)

    def test_a_refused_poll_still_reads_as_unreachable(self):
        rc, text = self.poll(
            urllib.error.URLError(ConnectionRefusedError(61, "Connection refused"))
        )
        self.assertEqual(rc, 1)
        self.assertIn("unreachable at", text)
        self.assertNotIn("did not answer within", text)

    def test_a_non_timeout_oserror_keeps_the_unreachable_wording(self):
        """The split is on the exception, not on "something went wrong"."""
        rc, text = self.post(OSError("broken pipe"))
        self.assertEqual(rc, 1)
        self.assertIn("unreachable at", text)
        self.assertNotIn("did not answer within", text)

    def test_the_shipped_default_is_ten_seconds(self):
        """Read from the FILE, not from `ask.STORE_TIMEOUT`.

        ⚠️ The module attribute is whatever the ambient environment made it at
        import, so asserting it would pass on a developer's
        `ATTENTION_STORE_TIMEOUT=10` shell and fail in CI — or, worse, pass in CI
        on a default that was never shipped. The default is a property of the
        source, so the source is what this reads.

        The raise to 10 s is the mitigation for an O(items) create path that
        queues on one BoltDB write lock: measured 2.26 s peak under 20 concurrent
        readers against a 3 s default, under 1.5x headroom.
        """
        with open(_SCRIPT, encoding="utf-8") as handle:
            source = handle.read()
        found = re.search(
            r'STORE_TIMEOUT\s*=\s*float\(\s*'
            r'os\.environ\.get\(\s*"ATTENTION_STORE_TIMEOUT"\s*,\s*"([^"]+)"',
            source,
        )
        self.assertIsNotNone(
            found, "the STORE_TIMEOUT default is no longer a literal this test can read"
        )
        self.assertEqual(found.group(1), "10")


class RecordPostedCloserTest(unittest.TestCase):
    """The opt-in record that lets the hook and the feed decline a closer echo.

    The write is best-effort and must never turn a successful post into a
    failure, so most of these cases assert that nothing happened rather than
    that something did.
    """

    def setUp(self):
        self._dir = tempfile.mkdtemp()
        self._orig = ask.STATE_DIR
        ask.STATE_DIR = self._dir

    def tearDown(self):
        ask.STATE_DIR = self._orig
        shutil.rmtree(self._dir, ignore_errors=True)

    def _names(self):
        return sorted(os.listdir(self._dir))

    def test_an_empty_closer_writes_nothing_and_creates_no_state_dir(self):
        shutil.rmtree(self._dir)
        ask.record_posted_closer("session-a", "", "k")
        self.assertFalse(os.path.exists(self._dir))

    def test_a_non_string_closer_writes_nothing(self):
        # `post_args` builds a Mock, so an unset `--closer` arrives as a TRUTHY
        # Mock rather than as "". The type check is the only thing standing
        # between this suite and the operator's real state dir.
        ask.record_posted_closer("session-a", mock.Mock(), "k")
        self.assertEqual(self._names(), [])

    def test_writes_one_record_named_for_the_producer(self):
        with mock.patch.object(ask, "resolved_session_id", return_value=""):
            ask.record_posted_closer("session-a", "pick — 1. x · 2. y", "k")
        self.assertEqual(self._names(), ["session-a.posted.json"])

    def test_writes_a_second_record_named_for_the_session_when_it_differs(self):
        # The hook keys the record by session_id and the feed keys it by the
        # store item's producer_id. An explicit --producer-id makes those differ,
        # so a single key would write the record where nothing looks.
        with mock.patch.object(ask, "resolved_session_id", return_value="session-b"):
            ask.record_posted_closer("session-a", "pick — 1. x · 2. y", "k")
        self.assertEqual(
            self._names(), ["session-a.posted.json", "session-b.posted.json"]
        )

    def test_records_the_closer_its_dedup_key_and_a_timestamp(self):
        with mock.patch.object(ask, "resolved_session_id", return_value=""):
            ask.record_posted_closer("session-a", "pick — 1. x · 2. y", "cap-1")
        with open(
            os.path.join(self._dir, "session-a.posted.json"), encoding="utf-8"
        ) as f:
            rec = json.load(f)
        self.assertEqual(rec["closer"], "pick — 1. x · 2. y")
        self.assertEqual(rec["dedup_key"], "cap-1")
        self.assertGreater(rec["ts"], 0)

    def test_records_the_posted_item_id_when_given(self):
        with mock.patch.object(ask, "resolved_session_id", return_value=""):
            ask.record_posted_closer("session-a", "pick — card abc12345…", "k", "abc12345deadbeef")
        with open(
            os.path.join(self._dir, "session-a.posted.json"), encoding="utf-8"
        ) as f:
            rec = json.load(f)
        self.assertEqual(rec["item_id"], "abc12345deadbeef")

    def test_omits_item_id_when_not_given(self):
        with mock.patch.object(ask, "resolved_session_id", return_value=""):
            ask.record_posted_closer("session-a", "pick — 1. x · 2. y", "k")
        with open(
            os.path.join(self._dir, "session-a.posted.json"), encoding="utf-8"
        ) as f:
            rec = json.load(f)
        self.assertNotIn("item_id", rec)

    def test_a_failed_write_leaves_no_tmp_and_does_not_raise(self):
        with mock.patch.object(ask, "resolved_session_id", return_value=""):
            with mock.patch.object(ask.os, "replace", side_effect=OSError("boom")):
                ask.record_posted_closer("session-a", "pick — 1. x · 2. y", "k")
        self.assertEqual([n for n in self._names() if n.endswith(".tmp")], [])


class MechanismTest(unittest.TestCase):
    """`--mechanism` at the script boundary: the body it sends, and what it refuses.

    ⚠️ **`ack` exists so a card can report a condition and ask nothing.** It is
    the shape the re-registered-park arm posts for a session parked on a prompt
    in its own pane, where a board answer cannot release anything. The store
    rejects `options` on an `ack` item, so the refusal has to land HERE — as a
    bad argument — rather than as a 400 the caller reads as a store fault.

    ⚠️ `permission` is deliberately not offered. A permission gate is released
    only by an answer carrying `resolved_by`, which only an arm writes and the
    board never sends, so a card minted by this script could not release one.
    That refusal is asserted here rather than left to `choices=` alone.
    """

    def _post(self, **overrides):
        captured = {}

        def fake_urlopen(req, timeout=None, **kwargs):
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        out = io.StringIO()
        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen):
            rc = ask.cmd_post(post_args(**overrides), out=out)
        return rc, captured.get("body"), out.getvalue()

    def test_an_ack_post_carries_the_mechanism_and_no_options(self):
        rc, body, _ = self._post(mechanism="ack", payload="answer it in the pane")
        self.assertEqual(rc, 0)
        self.assertEqual(body["answer_mechanism"], "ack")
        self.assertNotIn("options", body,
                         "the schema gives an ack item no choices; an empty "
                         "list is a present field the store rejects")

    def test_an_ack_post_refuses_options(self):
        rc, body, text = self._post(mechanism="ack", option=["allow", "deny"])
        self.assertEqual(rc, 2)
        self.assertIsNone(body, "nothing may be posted on a refusal")
        self.assertIn("REFUSED", text)
        self.assertIn("asks nothing", text)

    def test_an_ack_post_refuses_a_recommendation(self):
        rc, body, text = self._post(mechanism="ack", recommend="allow")
        self.assertEqual(rc, 2)
        self.assertIsNone(body)
        self.assertIn("REFUSED", text)

    def test_the_default_is_still_a_message_card(self):
        rc, body, _ = self._post()
        self.assertEqual(rc, 0)
        self.assertEqual(body["answer_mechanism"], "message")

    def test_permission_is_not_a_postable_mechanism(self):
        self.assertNotIn("permission", ask.POSTABLE_MECHANISMS,
                         "a card minted here could not release a permission "
                         "gate — the release path reads resolved_by, which only "
                         "an arm writes and the board never sends")
        self.assertIn("ack", ask.POSTABLE_MECHANISMS)

    def test_a_real_string_outside_the_set_is_refused(self):
        # ⚠️ Not defaulted. argparse already rejects typed values, so reaching
        # here with one means a programmatic caller — and silently downgrading
        # `"ack "` to `message` posts exactly the misleading question card this
        # change exists to remove, with no error anywhere.
        rc, body, text = self._post(mechanism="ack ")
        self.assertEqual(rc, 2)
        self.assertIsNone(body)
        self.assertIn("REFUSED", text)
        self.assertIn("not one of", text)

    def test_a_non_string_placeholder_takes_the_default(self):
        # A mock/namespace caller carries a non-string here; that is a fixture,
        # not a request, so it must not be refused.
        rc, body, _ = self._post(mechanism=mock.Mock())
        self.assertEqual(rc, 0)
        self.assertEqual(body["answer_mechanism"], "message")


_REPO = os.path.dirname(_SCRIPTS_DIR)


def _load_script(name, filename):
    """Import a sibling script by path, the way this file imports `attention-ask.py`."""
    spec = importlib.util.spec_from_file_location(
        name, os.path.join(_SCRIPTS_DIR, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class ManagerCallSitesPassTheKindTest(unittest.TestCase):
    """Every manager-loop posting site must pass `--producer-kind manager`.

    ⚠️ **`--producer-kind` DEFAULTS to `session`**, so a call site that omits the
    flag keeps emitting `session` silently — the omission is the failure mode,
    not a neutral default. That makes a reverted flag invisible to every other
    test in this suite: the enum still accepts `manager`, the store still
    accepts the post, and only the board's grouping is wrong. Each site is
    pinned here for that reason.
    """

    def _captured_argv(self, module, call):
        captured = {}

        def fake_run(cmd, **kwargs):
            captured["cmd"] = list(cmd)
            return mock.Mock(
                returncode=0,
                stdout="ITEM_ID: %s\n" % STORE_ITEM_ID,
                stderr="",
            )

        with mock.patch.object(module.subprocess, "run", fake_run):
            call()
        self.assertIn("cmd", captured, "the call site never shelled out")
        return captured["cmd"]

    def assert_manager_kind(self, cmd, site):
        self.assertIn("--producer-kind", cmd, f"{site} omits --producer-kind")
        self.assertEqual(
            "manager",
            cmd[cmd.index("--producer-kind") + 1],
            f"{site} does not pass manager",
        )

    def test_open_items_posts_its_ledger_cards_as_manager(self):
        module = _load_script("open_items_under_test", "open-items.py")
        item = {"id": "abc", "text": "a question", "card_options": ["one", "two"]}
        cmd = self._captured_argv(
            module,
            lambda: module.post_card(item, "sid-1", script_dir=_SCRIPTS_DIR),
        )
        self.assert_manager_kind(cmd, "scripts/open-items.py post_card")

    def test_propose_managers_posts_as_manager(self):
        module = _load_script("propose_managers_under_test", "propose-managers.py")
        card = {
            "dedup_key": "key",
            "payload": "a question",
            "context": "why",
            "recommend": "start manager",
            "options": ["start manager", "not now"],
        }
        cmd = self._captured_argv(module, lambda: module.post(card))
        self.assert_manager_kind(cmd, "scripts/propose-managers.py post")

    def test_every_manager_command_posting_site_carries_the_flag(self):
        # The markdown call sites are prose, so they cannot be argv-captured.
        #
        # ⚠️ **Per INVOCATION, not per file.** A file-level `assertIn` passes as
        # soon as ONE of a file's posting sites carries the flag, which is how
        # `commands/steps/goal-gates.md` shipped with its second site (the
        # `waiting-approval` `post-batch`) still defaulting to `session`. Both
        # `goal-gates.md` and `agents/goal-drive.md` carry more than one.
        #
        # A bare `attention-ask.py post` in backticks is a PROSE reference to the
        # verb, not an invocation, so the closing backtick is excluded — otherwise
        # "in the order `attention-ask.py post` takes them" reads as a call site.
        # `commands/steps/covered-subject-invariant.md` is deliberately ABSENT: as
        # of the cron-poster-owns-the-ask change it posts nothing at all (the
        # attention-controller `sweep-gate-notify-job` raises that card as
        # `sweep-gate`/`cron`), so it is no longer a posting site and has no
        # invocation to carry the flag. Listing it here would pin the retired
        # second asker in place.
        # `commands/open.md` is deliberately ABSENT as of the thin-caller rewrite
        # (2026-11-20): it posts no attention card of its own any more — it resolves a name,
        # sends rows to the wrapper's open endpoint and renders verdicts, and the readiness
        # card a held row raises is P3's, raised by the caller's own `attention-ask.py post`
        # only on the paths that still hold a row. Listing it here would pin an invocation
        # that no longer exists.
        sites = [
            "agents/goal-drive.md",
            "commands/steps/drive.md",
            "commands/steps/goal-gates.md",
            "commands/steps/goal-under-target.md",
            "commands/steps/needs-input.md",
            "commands/steps/readings.md",
        ]
        invocation = re.compile(r"attention-ask\.py\s+(post-batch|post)(?!`)")
        seen = 0
        for site in sites:
            with self.subTest(site=site):
                with open(os.path.join(_REPO, site), encoding="utf-8") as handle:
                    body = handle.read()
                matches = list(invocation.finditer(body))
                self.assertTrue(matches, f"{site} has no posting invocation")
                for match in matches:
                    seen += 1
                    window = body[match.start():match.start() + 400]
                    self.assertIn(
                        "--producer-kind manager",
                        window,
                        f"{site}: the invocation at offset {match.start()} does "
                        "not pass --producer-kind manager",
                    )
        # 9 until 2026-11-20, when `commands/open.md` left the list with the thin-caller
        # rewrite (it posts no card of its own); 7 since `commands/steps/round-tail.md` left
        # it — the wake job raises that class now, so a card there would double-post. The
        # floor drops by exactly one each time, so a silently emptied list still trips here.
        self.assertGreaterEqual(seen, 7, "the site list stopped covering the tree")


class StoreTokenTest(unittest.TestCase):
    """`$ATTENTION_STORE_TOKEN` reaches the request only when it is set.

    Four cases, and the last two are the ones a regression misses: `fetch_item`
    was converted from a bare URL string to a `Request` solely to carry this
    header, so the GET is pinned separately from the POST. The unset cases are
    the backwards-compatibility claim — an unauthenticated store must see exactly
    the request it saw before this change.
    """

    def _auth_header(self, token, invoke):
        seen = {}

        def fake(request, timeout=None, **kwargs):
            seen["auth"] = request.get_header("Authorization")
            return FakeResponse({"item_id": STORE_ITEM_ID, "state": "open"})

        with mock.patch.object(ask, "TOKEN", token):
            with mock.patch.object(ask.urllib.request, "urlopen", fake):
                invoke()
        return seen.get("auth")

    def _post(self):
        ask.post_question(
            producer_id="p",
            producer_kind="session",
            liveness_ref="heartbeat:/tmp/none",
            dedup_key="k",
            interrupt_class="pick",
            risk="",
            payload="x",
            context="",
            options=[],
            expires_at="",
        )

    def test_post_carries_the_token_when_set(self):
        self.assertEqual(
            self._auth_header("secret-token", self._post), "Bearer secret-token"
        )

    def test_post_carries_no_header_when_unset(self):
        self.assertIsNone(self._auth_header("", self._post))

    def test_poll_carries_the_token_when_set(self):
        self.assertEqual(
            self._auth_header("secret-token", lambda: ask.fetch_item(STORE_ITEM_ID)),
            "Bearer secret-token",
        )

    def test_poll_carries_no_header_when_unset(self):
        self.assertIsNone(self._auth_header("", lambda: ask.fetch_item(STORE_ITEM_ID)))


class SslContextTest(unittest.TestCase):
    """A python.org build trusts nothing, so HTTPS needs a bundle from somewhere.

    `ssl.get_default_verify_paths()` returns None for both `cafile` and `capath`
    on that build, and `urlopen` then rejects every certificate with
    `CERTIFICATE_VERIFY_FAILED` before the request is sent. The store's chain is
    fine — `curl` and `openssl` both validate it — so the failure reads as a bad
    server certificate and is a missing trust store.

    The first case is the backwards-compatibility claim: a machine whose
    interpreter already carries a bundle keeps its own default untouched, and
    every other case pins one step of the resolution order.
    """

    def _resolve(
        self,
        *,
        default_roots=("root",),
        env=None,
        certifi=None,
        existing=(),
        unreadable=(),
        certless=(),
    ):
        """Run `_ssl_context()` against a fake filesystem and a fake ssl.

        `default_roots` is what the interpreter's own default context loads —
        an empty tuple models the python.org build, whose compiled-in bundle is
        reported but absent. Returns `(context_or_None, tried)`, where `tried`
        is every `cafile` handed to `create_default_context`, in order; the
        sequence is the resolution order the fall-through cases assert on.
        """
        tried = []

        def fake_create(cafile=None):
            if cafile is None:  # the probe of the interpreter's own default
                return mock.Mock(get_ca_certs=lambda: list(default_roots))
            tried.append(cafile)
            if cafile in unreadable:
                raise OSError("cannot read bundle")
            loaded = [] if cafile in certless else ["root"]
            return mock.Mock(get_ca_certs=lambda: loaded)

        env = dict(env or {})
        env.setdefault("SSL_CERT_FILE", "")
        modules = {"certifi": None}
        if certifi is not None:
            modules["certifi"] = mock.Mock(where=lambda: certifi)

        with mock.patch.dict(os.environ, env, clear=False):
            with mock.patch.object(ask.ssl, "create_default_context", fake_create):
                with mock.patch.object(
                    ask.os.path, "exists", lambda p: p in existing
                ):
                    with mock.patch.dict(sys.modules, modules):
                        result = ask._ssl_context()
        return result, tried

    def test_a_working_default_is_left_alone(self):
        result, tried = self._resolve(default_roots=("root",))
        self.assertIsNone(result)
        self.assertEqual(tried, [])

    def test_a_reported_but_rootless_default_falls_through(self):
        """The python.org macOS trap: a default that is *reported*, not working.

        `get_default_verify_paths()` names the compiled-in OpenSSL bundle, which
        on that build does not exist until `Install Certificates.command` runs.
        Trusting the report would return the default, `urlopen` would use the
        same dead path, and the original `CERTIFICATE_VERIFY_FAILED` would
        persist with no sign the fix did nothing.
        """
        result, tried = self._resolve(
            default_roots=(), existing=("/etc/ssl/cert.pem",)
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/etc/ssl/cert.pem"])

    def test_ssl_cert_file_wins_over_every_other_source(self):
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/custom/bundle.pem"},
            certifi="/certifi/cacert.pem",
            existing=("/custom/bundle.pem", "/etc/ssl/cert.pem"),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/custom/bundle.pem"])

    def test_certifi_is_used_when_the_caller_sets_nothing(self):
        result, tried = self._resolve(
            default_roots=(),
            certifi="/certifi/cacert.pem",
            existing=("/certifi/cacert.pem", "/etc/ssl/cert.pem"),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/certifi/cacert.pem"])

    def test_the_platform_bundle_is_the_last_resort(self):
        result, tried = self._resolve(
            default_roots=(), existing=("/etc/ssl/cert.pem",)
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/etc/ssl/cert.pem"])

    def test_no_bundle_anywhere_keeps_the_loud_failure(self):
        result, tried = self._resolve(default_roots=())
        self.assertIsNone(result)
        self.assertEqual(tried, [])

    def test_a_stale_ssl_cert_file_falls_through_to_the_platform_bundle(self):
        """An env var naming a path that is not there must not become the answer.

        `create_default_context(cafile=...)` raises on a missing file, and the
        caller catches `OSError` and reports a transport failure — so a stale
        variable would turn a working machine into a failing one. Falling
        through keeps the resolver's promise: the caller named a preference, not
        a requirement.
        """
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/gone/bundle.pem"},
            existing=("/etc/ssl/cert.pem",),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/etc/ssl/cert.pem"])

    def test_a_bundle_that_parses_to_zero_roots_falls_through(self):
        """An existing bundle with no certificates is a silent no-op, not a fix.

        This is the failure the existence check cannot see: the path is there,
        `create_default_context` succeeds, and the context carries no trust
        anchors — so the original `CERTIFICATE_VERIFY_FAILED` persists and looks
        exactly like the bug this change was written to cure.
        """
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/empty/bundle.pem"},
            existing=("/empty/bundle.pem", "/etc/ssl/cert.pem"),
            certless=("/empty/bundle.pem",),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/empty/bundle.pem", "/etc/ssl/cert.pem"])

    def test_an_unreadable_bundle_falls_through(self):
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/locked/bundle.pem"},
            existing=("/locked/bundle.pem", "/etc/ssl/cert.pem"),
            unreadable=("/locked/bundle.pem",),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/locked/bundle.pem", "/etc/ssl/cert.pem"])


CONTEXT_SENTINEL = object()


class UrlopenContextWiringTest(unittest.TestCase):
    """`context=` must actually reach `urlopen`, or the fix is dead code.

    Widening every fake to `**kwargs` is what let this argument disappear
    quietly: the fakes accept `context` and none inspects it, so deleting the
    kwarg from either call site left the whole suite green — a fix that could
    not fail. These two assertions are what make that deletion a red run.
    """

    def _captured_context(self, invoke):
        seen = {}

        def fake(request, timeout=None, **kwargs):
            seen["context"] = kwargs.get("context")
            return FakeResponse({"item_id": STORE_ITEM_ID, "state": "open"})

        with mock.patch.object(ask, "_ssl_context", lambda: CONTEXT_SENTINEL):
            with mock.patch.object(ask.urllib.request, "urlopen", fake):
                invoke()
        return seen.get("context")

    def test_post_passes_the_context_to_urlopen(self):
        self.assertIs(
            self._captured_context(
                lambda: ask.post_question(
                    producer_id="p",
                    producer_kind="session",
                    liveness_ref="heartbeat:/tmp/none",
                    dedup_key="k",
                    interrupt_class="pick",
                    risk="",
                    payload="x",
                    context="",
                    options=[],
                    expires_at="",
                )
            ),
            CONTEXT_SENTINEL,
        )

    def test_poll_passes_the_context_to_urlopen(self):
        self.assertIs(
            self._captured_context(lambda: ask.fetch_item(STORE_ITEM_ID)),
            CONTEXT_SENTINEL,
        )


class PaneAskRefusalTest(unittest.TestCase):
    """A card that asks the operator to type into a pane is refused.

    ⚠️ Both pane states refuse, and the refusal names the action the posting
    session must take itself. A live pane is still not the operator's to poke —
    the keystroke is the session's own (`wezterm cli send-text`) — and a dead
    pane has nothing to poke at all. Measured 2026-11-19: a card carried
    "you run: type anything in pane 229 and press Enter" for a pane that no
    longer existed.
    """

    def test_refuses_type_anything_in_pane(self):
        self.assertIsNotNone(ask.pane_ask_refusal(
            "you run: type anything in pane 229 and press Enter"))

    def test_refuses_type_something_into_pane(self):
        self.assertIsNotNone(ask.pane_ask_refusal("type something into pane 12"))

    def test_refusal_names_the_send_text_action(self):
        refusal = ask.pane_ask_refusal("type something into pane 12")
        self.assertIn("wezterm cli send-text --pane-id 12", refusal)

    def test_refuses_the_same_instruction_in_the_context(self):
        self.assertIsNotNone(
            ask.pane_ask_refusal("do the thing", "type this in pane 5"))

    def test_allows_an_ordinary_card(self):
        self.assertIsNone(ask.pane_ask_refusal("Approve the dev deploy?"))
        self.assertIsNone(ask.pane_ask_refusal("", ""))


class ManagerDeclinePostTest(unittest.TestCase):
    """SC1 at the `cmd_post` level: fetch, verify, then POST instead of refusing.

    The predicate and the four gate arms are pinned elsewhere; this pins the JOIN
    between them — that `--manager-declined` reaches `fetch_item`, its verdict
    reaches `manager_first_verdict`, and the accepted gate posts the card rather
    than taking the refuse-and-route path. The negative control is the same call
    with no flag: identical setup, and it must refuse.
    """

    CARD_ID = "7fa7e14bafea9025a8f663631e885d51"
    CARD = {
        "item_id": CARD_ID,
        "producer_id": "session-a",
        "dedup_key": "command-approval:abc123",
        "target": "goal:Some Goal",
        "answered_by": "supervisor:gate-answerer",
        "resolved_by": "0817a46b-2367-4186-9455-dcc8a8a28b02",
        "answer": {"kind": "text", "value": "no"},
    }

    def setUp(self):
        self.tmp = tempfile.mkdtemp()
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def run_post(self, cited=""):
        captured, refused = {}, {}

        def fake_urlopen(req, timeout=None, **kwargs):
            # `fetch_item` GETs the cited card; the post PUTs a new one.
            if req.full_url.rstrip("/").endswith(self.CARD_ID):
                return FakeResponse(self.CARD)
            captured["body"] = json.loads(req.data.decode())
            return FakeResponse({"item_id": STORE_ITEM_ID})

        def fake_refuse(*args, **kwargs):
            refused["called"] = True
            return 2

        out = io.StringIO()
        with mock.patch.object(ask.urllib.request, "urlopen", fake_urlopen), \
             mock.patch.object(ask, "is_worker_poster", return_value=True), \
             mock.patch.object(ask, "_self_goals", return_value=["Goal A"]), \
             mock.patch.object(ask, "resolve_vault", return_value="/vault"), \
             mock.patch.object(ask, "_keeper", return_value=("goal", "mgr")), \
             mock.patch.object(ask, "STATE_DIR", self.tmp), \
             mock.patch.object(ask, "_refuse_and_route", fake_refuse):
            rc = ask.cmd_post(
                post_args(manager_declined=cited,
                          dedup_key=self.CARD["dedup_key"]), out=out)
        return rc, out.getvalue(), captured, refused

    def test_a_verified_decline_posts_instead_of_refusing(self):
        rc, text, captured, refused = self.run_post(self.CARD_ID)
        self.assertEqual(rc, 0)
        self.assertNotIn("called", refused)
        self.assertEqual(captured["body"]["dedup_key"],
                         self.CARD["dedup_key"])
        self.assertEqual(captured["body"]["payload"], "Which surface?")
        self.assertIn(f"ITEM_ID: {STORE_ITEM_ID}", text)

    def test_the_repost_is_operator_only_so_it_cannot_loop_back(self):
        # ⚠️ The defect this pins: `--manager-declined` was ACCEPTED and the card
        # still resolved to `goal:<the manager that declined it>`, because the
        # store derives `target` from the producer and the payload and this
        # payload is not operator-only by form. Measured 2026-12-08 — re-post
        # `733550bb…` carried `target: goal:Only Operator-Worthy…`. The arm must
        # therefore send the store's own lever, not rely on derivation.
        _, _, captured, _ = self.run_post(self.CARD_ID)
        self.assertIs(captured["body"]["operator_only"], True)

    def test_without_the_flag_the_gate_refuses_and_routes(self):
        # The control: the same live manager, the same card in the store — only
        # the flag is missing. A test that passed this too would not be reading
        # the flag at all.
        rc, _, _, refused = self.run_post()
        self.assertEqual(rc, 2)
        self.assertIn("called", refused)


if __name__ == "__main__":
    unittest.main()