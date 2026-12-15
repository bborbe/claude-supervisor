#!/usr/bin/env python3
"""Tests for scripts/deliver-message.py — the session-id-addressed delivery path.

Two defects shipped silently from v0.335.0 and both lived in the MCP call this suite pins:

  * the tool name was `send_message`, which no daemon serves (`unknown tool`);
  * the arguments were assumed, not read — `agent_id` is a roster handle that equals the
    session uuid on only some rows, and the body key is `text`, which the live
    `tools/list` inputSchema marks required.

So the properties under test are the ones that would have caught them: the handle is
resolved from the roster rather than assumed, the tool name and argument keys are pinned
against a recorder, and an unresolvable handle refuses instead of calling with a value that
reaches nobody.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import io
import json
import os
import sys
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
SESSION = "11111111-2222-3333-4444-555555555555"
# The foreign/rehydrated handle shape measured on 16 of 74 live roster rows (2026-11-18).
FOREIGN_HANDLE = SESSION + "~11111111"


def load():
    spec = importlib.util.spec_from_file_location(
        "deliver_message", os.path.join(os.path.dirname(_HERE), "deliver-message.py")
    )
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def roster_payload(rows):
    """The MCP result shape `list_agents` answers: one content block holding JSON."""
    return {"content": [{"type": "text", "text": json.dumps(rows)}]}


class ResolveAgentHandleTest(unittest.TestCase):
    def setUp(self):
        self.mod = load()

    def test_foreign_handle_is_returned_verbatim(self):
        """A `<uuid>~<sid8>` row must yield that handle, never the bare uuid."""
        rows = [{"agent_id": FOREIGN_HANDLE, "session_id": SESSION}]
        with mock.patch.object(self.mod, "mcp_call",
                               return_value=(roster_payload(rows), None, False)) as call:
            handle, why = self.mod.resolve_agent_handle(SESSION)
        self.assertEqual(handle, FOREIGN_HANDLE)
        self.assertIsNone(why)
        self.assertEqual(call.call_args[0][0], "list_agents")

    def test_identical_handle_and_session_id_are_returned(self):
        """The daemon-created shape, where the two values coincide."""
        rows = [{"agent_id": SESSION, "session_id": SESSION}]
        with mock.patch.object(self.mod, "mcp_call",
                               return_value=(roster_payload(rows), None, False)):
            handle, why = self.mod.resolve_agent_handle(SESSION)
        self.assertEqual(handle, SESSION)
        self.assertIsNone(why)

    def test_absent_row_refuses_and_names_the_id(self):
        """No row means no delivery — the call must not be made with the raw uuid."""
        with mock.patch.object(self.mod, "mcp_call",
                               return_value=(roster_payload([]), None, False)):
            handle, why = self.mod.resolve_agent_handle(SESSION)
        self.assertIsNone(handle)
        self.assertIn(SESSION, why)

    def test_transport_failure_refuses(self):
        with mock.patch.object(self.mod, "mcp_call", return_value=(None, None, True)):
            handle, why = self.mod.resolve_agent_handle(SESSION)
        self.assertIsNone(handle)
        self.assertTrue(why)

    def test_unreadable_roster_refuses(self):
        broken = {"content": [{"type": "text", "text": "not json"}]}
        with mock.patch.object(self.mod, "mcp_call", return_value=(broken, None, False)):
            handle, why = self.mod.resolve_agent_handle(SESSION)
        self.assertIsNone(handle)
        self.assertTrue(why)


class McpDeliveryVerdictTest(unittest.TestCase):
    """A non-error hand-back is not a delivery — the shape that printed `delivered: true`
    for a message that reached nobody."""

    def setUp(self):
        self.mod = load()

    def _verdict(self, payload):
        text = json.dumps(payload) if not isinstance(payload, str) else payload
        return self.mod._mcp_delivery_verdict({"content": [{"type": "text", "text": text}]})

    def test_explicit_sent_true_is_delivered(self):
        self.assertEqual(self._verdict({"sent": True}), "delivered")

    def test_explicit_delivered_true_is_delivered(self):
        self.assertEqual(self._verdict({"delivered": True}), "delivered")

    def test_sent_false_is_a_refusal_not_a_delivery(self):
        """The headless hand-back: `sent: false` plus the registry name."""
        self.assertEqual(self._verdict({"sent": False, "name": "agent-x"}), "refused")

    def test_delivered_false_wins_over_sent_true(self):
        """The pane hand-back: `sent: true` beside `delivered: false` is a stranding."""
        self.assertEqual(self._verdict({"sent": True, "delivered": False}), "refused")

    def test_delivered_true_wins_over_sent_false(self):
        self.assertEqual(self._verdict({"sent": False, "delivered": True}), "delivered")

    def test_unverified_string_beside_sent_true_is_not_a_delivery(self):
        """`delivered: 'unverified'` is the wrapper's documented unconfirmed-submit state.

        It must not fall through to `sent: true` — reading it as delivered is the false
        success this function exists to remove, pointing the wrong way.
        """
        self.assertEqual(
            self._verdict({"sent": True, "delivered": "unverified"}), "unknown"
        )

    def test_delivered_string_true_is_delivered(self):
        self.assertEqual(self._verdict({"delivered": "true"}), "delivered")

    def test_delivered_string_refused_is_a_refusal(self):
        self.assertEqual(self._verdict({"delivered": "refused"}), "refused")

    def test_hand_back_without_a_signal_is_unknown(self):
        self.assertEqual(self._verdict({"name": "agent-x"}), "unknown")

    def test_unparseable_hand_back_is_unknown(self):
        self.assertEqual(self._verdict("not json"), "unknown")


class DeliveryCallShapeTest(unittest.TestCase):
    """The exact JSON-RPC arguments, pinned — this is the shape both shipped defects sat in."""

    def setUp(self):
        self.mod = load()
        self.calls = []

    def _record(self, name, arguments):
        self.calls.append((name, arguments))
        if name == "list_agents":
            rows = [{"agent_id": FOREIGN_HANDLE, "session_id": SESSION}]
            return roster_payload(rows), None, False
        return {"content": [{"type": "text", "text": json.dumps({"sent": True})}]}, None, False

    def _run(self, argv):
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(self.mod, "mcp_call", side_effect=self._record), \
                mock.patch.object(self.mod, "post",
                                  return_value=(202, {"status": "sent"}, False)), \
                mock.patch.object(self.mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(self.mod, "roster_row",
                                  return_value=({"controls": ["message"]}, None)), \
                mock.patch.object(sys, "argv", ["deliver-message.py"] + argv), \
                redirect_stdout(out), redirect_stderr(err):
            code = self.mod.main()
        return code, out.getvalue(), err.getvalue()

    def test_delivers_over_send_agent_message_with_agent_id_and_text(self):
        code, out, _ = self._run(["--session-id", SESSION, "--text", "hello"])
        self.assertEqual(code, 0, out)
        names = [c[0] for c in self.calls]
        self.assertIn("send_agent_message", names)
        self.assertNotIn("send_message", names)
        args = [c[1] for c in self.calls if c[0] == "send_agent_message"][0]
        self.assertEqual(args["agent_id"], FOREIGN_HANDLE)
        self.assertEqual(args["text"], "hello")
        self.assertNotIn("message", args)

    def test_headless_hand_back_reports_not_delivered(self):
        """`sent: false` from the tool must exit non-zero and print `delivered: false`."""

        def record(name, arguments):
            if name == "list_agents":
                rows = [{"agent_id": FOREIGN_HANDLE, "session_id": SESSION}]
                return roster_payload(rows), None, False
            return {"content": [{"type": "text",
                                 "text": json.dumps({"sent": False, "name": "agent-x"})}]}, None, False

        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(self.mod, "mcp_call", side_effect=record), \
                mock.patch.object(self.mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(self.mod, "roster_row",
                                  return_value=({"controls": ["message"]}, None)), \
                mock.patch.object(sys, "argv",
                                  ["deliver-message.py", "--session-id", SESSION,
                                   "--text", "hi"]), \
                redirect_stdout(out), redirect_stderr(err):
            code = self.mod.main()
        self.assertEqual(code, 1, out.getvalue())
        self.assertIn('"delivered": false', out.getvalue())

    def test_nudge_keeps_the_rest_route_and_calls_no_tool(self):
        code, out, _ = self._run(["--session-id", SESSION, "--text", "hello", "--nudge"])
        self.assertEqual(code, 0, out)
        self.assertEqual([c[0] for c in self.calls], [])


class RosterFallbackTest(unittest.TestCase):
    """A session absent from the wrapper roster but present in `list_agents` is delivered.

    Measured 2026-12-04: the wrapper's `GET /api/1.0/sessions` held 37 rows with no
    manager, while the daemon's MCP `list_agents` held 52 including the goal manager
    `d8f4586e`. The two are different rosters, so the old refusal was terminal for a live
    tab manager. These four cases pin the second lookup: the wrapper row keeps the first
    source, a roster-less session is delivered only on a positive hand-back, a session in
    neither roster refuses, and a `sent: false` hand-back is a refusal rather than a
    delivery.
    """

    def _run(self, roster_row_value, hand_back, daemon_rows=None):
        mod = load()
        calls = []
        rows = daemon_rows if daemon_rows is not None else [
            {"agent_id": FOREIGN_HANDLE, "session_id": SESSION}]

        def record(name, arguments):
            calls.append((name, arguments))
            if name == "list_agents":
                return roster_payload(rows), None, False
            return {"content": [{"type": "text", "text": json.dumps(hand_back)}]}, None, False

        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(mod, "mcp_call", side_effect=record), \
                mock.patch.object(mod, "post",
                                  return_value=(202, {"status": "sent"}, False)), \
                mock.patch.object(mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(mod, "roster_row", return_value=roster_row_value), \
                mock.patch.object(sys, "argv",
                                  ["deliver-message.py", "--session-id", SESSION,
                                   "--text", "hi"]), \
                redirect_stdout(out), redirect_stderr(err):
            code = mod.main()
        return code, out.getvalue(), err.getvalue(), calls

    def test_wrapper_row_still_delivers_through_the_first_source(self):
        """A roster row still delivers, and the wrapper's own gate is what admits it."""
        code, out, _, _ = self._run(({"controls": ["message"]}, None), {"sent": True})
        self.assertEqual(code, 0, out)
        self.assertEqual(json.loads(out.strip().splitlines()[-1])["delivery"], "delivered")

    def test_wrapper_row_without_the_message_control_still_refuses(self):
        """The wrapper roster stays first and authoritative — its control gate still applies."""
        code, _, err, calls = self._run(({"controls": []}, None), {"sent": True})
        self.assertEqual(code, 1, err)
        self.assertIn("offers no message control", err)
        self.assertNotIn("send_agent_message", [c[0] for c in calls])

    def test_roster_less_session_is_delivered_through_list_agents(self):
        code, out, _, calls = self._run((None, None), {"sent": True, "pane_id": "559"})
        self.assertEqual(code, 0, out)
        payload = json.loads(out.strip().splitlines()[-1])
        self.assertEqual(payload["channel"], "send_agent_message")
        self.assertEqual(payload["delivery"], "delivered")
        self.assertIn("send_agent_message", [c[0] for c in calls])

    def test_roster_less_session_in_neither_roster_refuses(self):
        code, _, err, calls = self._run((None, None), {"sent": True}, daemon_rows=[])
        self.assertEqual(code, 1, err)
        self.assertIn("REFUSED:", err)
        self.assertNotIn("send_agent_message", [c[0] for c in calls])

    def test_roster_less_session_with_sent_false_refuses(self):
        code, out, _, _ = self._run((None, None), {"sent": False, "name": "agent-x"})
        self.assertEqual(code, 1, out)
        self.assertIn('"delivered": false', out)

    def test_nudge_still_refuses_a_roster_less_session(self):
        """`--nudge` is the REST arm and has no fallback, so it must still refuse."""
        mod = load()
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(mod, "roster_row", return_value=(None, None)), \
                mock.patch.object(sys, "argv",
                                  ["deliver-message.py", "--session-id", SESSION,
                                   "--text", "hi", "--nudge"]), \
                redirect_stdout(out), redirect_stderr(err):
            code = mod.main()
        self.assertEqual(code, 1, err.getvalue())
        self.assertIn("the wrapper holds no row", err.getvalue())


    def _dry_run(self, roster_row_value, daemon_rows):
        mod = load()

        def record(name, arguments):
            if name == "list_agents":
                return roster_payload(daemon_rows), None, False
            return {"content": [{"type": "text", "text": json.dumps({"sent": True})}]}, None, False

        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(mod, "mcp_call", side_effect=record), \
                mock.patch.object(mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(mod, "roster_row", return_value=roster_row_value), \
                mock.patch.object(sys, "argv",
                                  ["deliver-message.py", "--session-id", SESSION,
                                   "--text", "hi", "--dry-run"]), \
                redirect_stdout(out), redirect_stderr(err):
            code = mod.main()
        return code, out.getvalue(), err.getvalue()

    def test_dry_run_reports_the_handle_for_a_roster_less_session(self):
        """The dry-run resolves the channel, so a reachable session reports its handle."""
        code, out, _ = self._dry_run(
            (None, None), [{"agent_id": FOREIGN_HANDLE, "session_id": SESSION}])
        self.assertEqual(code, 0, out)
        self.assertEqual(json.loads(out.strip())["agent_id"], FOREIGN_HANDLE)

    def test_dry_run_refuses_a_session_in_neither_roster(self):
        """A channel reported for a session in neither roster would promise a delivery that cannot happen."""
        code, _, err = self._dry_run((None, None), [])
        self.assertEqual(code, 1, err)
        self.assertIn("REFUSED:", err)


class PaneResolutionTest(unittest.TestCase):
    """session id -> registry pid -> tty -> WezTerm pane, with no guessing."""

    def _census(self, panes, ttys):
        return mock.Mock(wezterm_panes=lambda: panes, _pid_ttys=lambda pids: ttys)

    def test_registry_pid_tty_join_resolves_the_pane(self):
        mod = load()
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            with open(os.path.join(d, "32936.json"), "w", encoding="utf-8") as fh:
                json.dump({"sessionId": SESSION, "pid": 32936}, fh)
            pane, why = mod.find_pane(
                SESSION,
                census=self._census({"0": {"tty": "/dev/ttys000"}}, {32936: "ttys000"}),
                sessions_dir=d)
        self.assertEqual((pane, why), ("0", ""))

    def test_no_registry_entry_resolves_none(self):
        mod = load()
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            pane, why = mod.find_pane(SESSION, census=self._census({}, {}), sessions_dir=d)
        self.assertEqual((pane, why), ("", "no-registry-entry"))

    def test_wezterm_unreadable_is_retried_then_reported(self):
        mod = load()
        sleeps = []
        import tempfile
        with tempfile.TemporaryDirectory() as d:
            pane, why = mod.pane_for_session(
                SESSION, census=self._census(None, {}), sessions_dir=d,
                sleep=sleeps.append)
        self.assertEqual((pane, why), ("", "wezterm-unreadable"))
        self.assertEqual(len(sleeps), mod.PANE_ATTEMPTS - 1)


class PaneDeliveryTest(unittest.TestCase):
    """Typing into the pane is confirmed by the pane's own screen, never the send exit."""

    def _census(self, ready):
        return mock.Mock(pane_is_ready=ready, _plain=lambda s: s)

    def _clock(self):
        ticks = [0.0]

        def now():
            ticks[0] += 1.0
            return ticks[0]

        return now

    def test_echoed_message_with_prompt_below_is_delivered(self):
        mod = load()
        sent = []
        screens = iter(["❯\n", "❯ hello\n❯\n"])
        verdict, detail = mod.pane_deliver(
            "0", "hello",
            census=self._census(lambda s: "hello" not in s),
            read=lambda pane: next(screens, "❯ hello\n❯\n"),
            send=lambda pane, payload: (sent.append(payload) or (True, "")),
            sleep=lambda d: None, now=self._clock())
        self.assertEqual(verdict, "delivered", detail)
        self.assertEqual(sent[:2], ["hello", "\r"])

    def test_composer_holding_typed_text_is_refused(self):
        mod = load()
        verdict, detail = mod.pane_deliver(
            "0", "hello",
            census=self._census(lambda s: False),
            read=lambda pane: "❯ operator draft",
            send=lambda pane, payload: (True, ""),
            sleep=lambda d: None, now=self._clock())
        self.assertEqual(verdict, "refused")
        self.assertIn("composer not empty", detail)

    def test_unconfirmed_submit_is_unknown_not_delivered(self):
        mod = load()
        verdict, detail = mod.pane_deliver(
            "0", "hello",
            census=self._census(lambda s: True),
            read=lambda pane: "❯\n",
            send=lambda pane, payload: (True, ""),
            sleep=lambda d: None, now=self._clock())
        self.assertEqual(verdict, "unknown")
        self.assertIn("never showed the message as submitted", detail)

    def test_submission_confirmed_needs_a_prompt_glyph_below_the_echo(self):
        mod = load()
        census = mock.Mock(_plain=lambda s: s)
        self.assertTrue(mod._submission_confirmed("❯ hello\n❯\n", "hello", census))
        self.assertFalse(mod._submission_confirmed("❯\n", "hello", census))


class PaneFallbackDeliveryTest(unittest.TestCase):
    """A live local tab the daemon holds no ledger row for — the operator-kept Fleet
    Manager — is delivered through its WezTerm pane when send_agent_message refuses."""

    def _run(self, argv, mcp_error="agent \"x\" is not one this daemon created",
             pane=("0", ""), pane_verdict=("delivered", "")):
        mod = load()
        out, err = io.StringIO(), io.StringIO()

        def record(name, arguments):
            if name == "list_agents":
                rows = [{"agent_id": SESSION, "session_id": SESSION}]
                return roster_payload(rows), None, False
            return None, mcp_error, False

        with mock.patch.object(mod, "mcp_call", side_effect=record), \
                mock.patch.object(mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(mod, "roster_row", return_value=(None, None)), \
                mock.patch.object(mod, "pane_for_session", return_value=pane), \
                mock.patch.object(mod, "pane_deliver", return_value=pane_verdict), \
                mock.patch.object(sys, "argv", ["deliver-message.py"] + argv), \
                redirect_stdout(out), redirect_stderr(err):
            code = mod.main()
        return code, out.getvalue(), err.getvalue()

    def test_refused_send_agent_message_delivers_through_the_pane(self):
        code, out, _ = self._run(["--session-id", SESSION, "--text", "hello"])
        self.assertEqual(code, 0, out)
        payload = json.loads(out.strip().splitlines()[-1])
        self.assertEqual(payload["channel"], "pane")
        self.assertEqual(payload["pane_id"], "0")
        self.assertEqual(payload["delivery"], "delivered")

    def test_composer_busy_mcp_error_is_unknown_and_never_retried_through_the_pane(self):
        """The daemon's unconfirmed-submit error may already have delivered the message.

        Retrying through the pane would type and submit the same question twice, so it
        is delivery unknown (exit 2) and the pane fallback must not run.
        """
        mod = load()
        out, err = io.StringIO(), io.StringIO()
        busy = {"isError": True, "content": [{"type": "text",
                "text": "pane 42 never showed the message as submitted after 2 send "
                        "attempts — the keystrokes reached the pty but the message did not "
                        "run, so it must not be reported as delivered"}]}

        def record(name, arguments):
            if name == "list_agents":
                rows = [{"agent_id": SESSION, "session_id": SESSION}]
                return roster_payload(rows), None, False
            return None, busy, False

        with mock.patch.object(mod, "mcp_call", side_effect=record), \
                mock.patch.object(mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(mod, "roster_row", return_value=(None, None)), \
                mock.patch.object(mod, "pane_for_session",
                                  side_effect=AssertionError("pane fallback used")), \
                mock.patch.object(sys, "argv",
                                  ["deliver-message.py", "--session-id", SESSION,
                                   "--text", "hello"]), \
                redirect_stdout(out), redirect_stderr(err):
            code = mod.main()
        self.assertEqual(code, 2, out.getvalue())
        payload = json.loads(out.getvalue().strip().splitlines()[-1])
        self.assertIsNone(payload["delivered"])
        self.assertEqual(payload["delivery"], "unknown")

    def test_unconfirmed_pane_submit_is_delivery_unknown_exit_2(self):
        """A typed-but-unconfirmed pane submit may have landed — exit 2, never exit 1.

        Exit 1 would invite attention-ask.py's retry and could deliver the question twice;
        the script's contract is 2 for delivery unknown, `delivered: null`.
        """
        code, out, err = self._run(
            ["--session-id", SESSION, "--text", "hello"],
            pane_verdict=("unknown", "never showed the message as submitted"))
        self.assertEqual(code, 2, out)
        payload = json.loads(out.strip().splitlines()[-1])
        self.assertIsNone(payload["delivered"])
        self.assertEqual(payload["delivery"], "unknown")
        self.assertEqual(payload["channel"], "pane")
        self.assertIn("delivery unknown", err)

    def test_refused_pane_fallback_refuses_exit_1(self):
        code, out, err = self._run(
            ["--session-id", SESSION, "--text", "hello"],
            pane_verdict=("refused", "composer not empty — pane not idle at a prompt"))
        self.assertEqual(code, 1, out)
        self.assertIn('"delivered": false', out)
        self.assertIn("fallback did not deliver", err)

    def test_answer_never_uses_the_pane_fallback(self):
        mod = load()
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(mod, "roster_row", return_value=(None, None)), \
                mock.patch.object(mod, "pane_for_session",
                                  side_effect=AssertionError("pane fallback used")), \
                mock.patch.object(sys, "argv",
                                  ["deliver-message.py", "--session-id", SESSION,
                                   "--answer", "req-1", "--behavior", "allow"]), \
                redirect_stdout(out), redirect_stderr(err):
            code = mod.main()
        self.assertEqual(code, 1, err.getvalue())
        self.assertIn("the wrapper holds no row", err.getvalue())

    def test_transport_unknown_does_not_retry_through_the_pane(self):
        mod = load()
        out, err = io.StringIO(), io.StringIO()

        def record(name, arguments):
            if name == "list_agents":
                rows = [{"agent_id": SESSION, "session_id": SESSION}]
                return roster_payload(rows), None, False
            return None, None, True

        with mock.patch.object(mod, "mcp_call", side_effect=record), \
                mock.patch.object(mod, "liveness", return_value=("LIVE", "stub")), \
                mock.patch.object(mod, "roster_row", return_value=(None, None)), \
                mock.patch.object(mod, "pane_for_session",
                                  side_effect=AssertionError("pane fallback used")), \
                mock.patch.object(sys, "argv",
                                  ["deliver-message.py", "--session-id", SESSION,
                                   "--text", "hello"]), \
                redirect_stdout(out), redirect_stderr(err):
            code = mod.main()
        self.assertEqual(code, 2, out.getvalue())


if __name__ == "__main__":
    unittest.main()
