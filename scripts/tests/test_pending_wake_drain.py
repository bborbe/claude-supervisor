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


if __name__ == "__main__":
    unittest.main()
