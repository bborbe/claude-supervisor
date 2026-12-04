#!/usr/bin/env python3
"""Tests for scripts/pending-wake-drain.py.

The hook runs on every session's `Stop`, so the properties worth pinning are
about what it must NOT do as much as what it must:

- a controller that is down costs the session nothing — exit 0, no output;
- a session with no queued wake costs nothing — exit 0, no output;
- a replayed hook does not re-deliver — `stop_hook_active` returns before the
  endpoint is called at all;
- a queued wake IS delivered, as exit 2 with the items on stderr, because that
  is how a `Stop` hook continues the turn;
- the request is a POST, because the drain deletes what it returns.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import unittest
import urllib.error
from pathlib import Path
from unittest import mock

SCRIPT = Path(__file__).resolve().parents[1] / "pending-wake-drain.py"


def load_module():
    spec = importlib.util.spec_from_file_location("pending_wake_drain", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


class Response:
    def __init__(self, body):
        self._body = body

    def read(self):
        return json.dumps(self._body).encode("utf-8")

    def __enter__(self):
        return self

    def __exit__(self, *exc):
        return False


class PendingWakeDrainTest(unittest.TestCase):
    def setUp(self):
        self.module = load_module()

    def run_hook(self, payload, urlopen):
        stdin = io.StringIO(json.dumps(payload))
        stderr = io.StringIO()
        with mock.patch("urllib.request.urlopen", urlopen):
            with mock.patch("sys.stdin", stdin):
                with contextlib.redirect_stderr(stderr):
                    code = self.module.main()
        return code, stderr.getvalue()

    def test_unreachable_store_is_fail_open(self):
        def urlopen(request, timeout=None):
            raise urllib.error.URLError("connection refused")

        code, stderr = self.run_hook({"session_id": "s-1"}, urlopen)
        self.assertEqual(code, 0)
        self.assertEqual(stderr, "")

    def test_no_queued_wake_exits_zero(self):
        def urlopen(request, timeout=None):
            return Response({"items": []})

        code, stderr = self.run_hook({"session_id": "s-1"}, urlopen)
        self.assertEqual(code, 0)
        self.assertEqual(stderr, "")

    def test_queued_wake_is_delivered_as_exit_two(self):
        def urlopen(request, timeout=None):
            return Response(
                {
                    "items": [
                        {
                            "item_id": "abc123",
                            "producer_id": "session-9",
                            "payload": "deploy prod?",
                        }
                    ]
                }
            )

        code, stderr = self.run_hook({"session_id": "s-1"}, urlopen)
        self.assertEqual(code, 2)
        self.assertIn("abc123", stderr)
        self.assertIn("deploy prod?", stderr)

    def test_replayed_hook_does_not_call_the_endpoint(self):
        calls = []

        def urlopen(request, timeout=None):
            calls.append(request)
            return Response({"items": [{"item_id": "abc123"}]})

        code, stderr = self.run_hook(
            {"session_id": "s-1", "stop_hook_active": True}, urlopen
        )
        self.assertEqual(code, 0)
        self.assertEqual(stderr, "")
        self.assertEqual(calls, [])

    def test_missing_session_does_not_call_the_endpoint(self):
        calls = []

        def urlopen(request, timeout=None):
            calls.append(request)
            return Response({"items": [{"item_id": "abc123"}]})

        code, _ = self.run_hook({}, urlopen)
        self.assertEqual(code, 0)
        self.assertEqual(calls, [])

    def test_the_drain_is_a_post(self):
        seen = []

        def urlopen(request, timeout=None):
            seen.append(request)
            return Response({"items": []})

        self.run_hook({"session_id": "s-1"}, urlopen)
        self.assertEqual(len(seen), 1)
        self.assertEqual(seen[0].get_method(), "POST")
        self.assertIn("/api/1.0/pending-wakes/drain", seen[0].full_url)
        self.assertIn("session=s-1", seen[0].full_url)


class InstructionTest(unittest.TestCase):
    """What this session should DO with a card, per the card's own target.

    ⚠️ The defect this pins: one unconditional "handle them now, before the
    operator answers" told a manager to decide an operator-targeted card it had
    no business answering. Measured 2026-12-03 — the Fleet Manager answered six
    cards inside their escalation window, two of them task approvals whose own
    text said the approval was the operator's alone.

    ⚠️ Only an EXPLICIT `operator` relays. A missing target reads as `unknown`
    and is handled: the controller's `keeps()` already drops an operator-targeted
    card, so treating "field absent" as "the operator's" would silence a manager
    for every card rather than protect it from one.
    """

    def setUp(self):
        self.pwd = load_module()

    def test_operator_card_relays(self):
        self.assertIn("RELAY", self.pwd.instruction_for("operator"))
        self.assertNotIn("handle it now", self.pwd.instruction_for("operator"))

    def test_own_subject_card_is_handled_now(self):
        self.assertIn("handle it now", self.pwd.instruction_for("goal:mine"))

    def test_foreign_tier_card_is_handled_now(self):
        # The controller never delivers one — `keeps()` drops a card whose target
        # is not the receiver's tier. If one arrives anyway, handling it is the
        # pre-change behaviour and the direction that cannot silence the manager.
        self.assertIn("handle it now", self.pwd.instruction_for("topic:other"))

    def test_missing_target_is_unknown_and_is_handled(self):
        self.assertIn("handle it now", self.pwd.instruction_for("unknown"))


class RenderTest(unittest.TestCase):
    """The rendered wake: one instruction per item, never one for the batch."""

    def setUp(self):
        self.pwd = load_module()

    def test_three_item_fixture_states_each_instruction_separately(self):
        items = [
            {
                "item_id": "own1",
                "producer_id": "sess-a",
                "target": "goal:mine",
                "interrupt_class": "pick",
                "payload": "Pick a deploy target",
            },
            {
                "item_id": "op1",
                "producer_id": "sess-b",
                "target": "operator",
                "interrupt_class": "approve",
                "payload": "Approve the prod deploy",
            },
            {
                "item_id": "for1",
                "producer_id": "sess-c",
                "target": "topic:other",
                "interrupt_class": "ack",
                "payload": "Acknowledge the topic update",
            },
        ]
        text = self.pwd.render(items)

        header = text.splitlines()[0]
        self.assertNotIn("handle them now", header)
        self.assertNotIn("before the operator answers", header)

        for expected in (
            'target="goal:mine" class="pick"',
            'target="operator" class="approve"',
            'target="topic:other" class="ack"',
        ):
            self.assertIn(expected, text)

        own_line = next(line for line in text.splitlines() if "own1" in line)
        op_line = next(line for line in text.splitlines() if "op1" in line)
        for_line = next(line for line in text.splitlines() if "for1" in line)
        self.assertIn("handle it now", own_line)
        self.assertIn("RELAY", op_line)
        self.assertNotIn("handle it now", op_line)
        self.assertIn("handle it now", for_line)

    def test_the_instruction_is_the_last_thing_on_the_line(self):
        # A relay line that ended with the card's question would leave a model
        # reading an ask it was just told not to answer.
        text = self.pwd.render(
            [{"item_id": "op1", "target": "operator", "payload": "Approve prod"}]
        )
        line = next(l for l in text.splitlines() if "op1" in l)
        self.assertTrue(line.rstrip().endswith("do not answer it."))
        self.assertIn("Approve prod", line)

    def test_missing_target_and_class_are_stated_not_omitted(self):
        text = self.pwd.render([{"item_id": "x1", "producer_id": "s", "payload": "p"}])
        self.assertIn('target="unknown"', text)
        self.assertIn('class="unknown"', text)
        self.assertIn("handle it now", text)

    def test_non_dict_items_are_skipped_and_not_counted(self):
        text = self.pwd.render(["not-a-dict", {"item_id": "x1", "payload": "p"}])
        self.assertIn("1 gate(s)", text)
        self.assertIn("x1", text)
        self.assertNotIn("not-a-dict", text)


if __name__ == "__main__":
    unittest.main()
