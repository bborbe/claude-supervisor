#!/usr/bin/env python3
"""Tests for scripts/send-delivery-drill.py's wrapper-route transport.

The drill used to shell out to `wezterm cli`; it now reads and writes through the
claude-wrapper pane routes. These pin the three calls it makes — the scrollback
text read, the pane-exists listing and the type-and-enter POST — and the loopback
guard on `SUPERVISOR_WRAPPER_URL`.

Run: python3 -m unittest scripts.tests.test_send_delivery_drill -v
"""

import importlib.util
import json
import os
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(_SCRIPTS, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


drill = _load("send_delivery_drill", "send-delivery-drill.py")


class SendDeliveryDrillWrapperTest(unittest.TestCase):
    def test_pane_text_reads_the_scrollback_route(self):
        seen = []

        def fake_get(path, timeout=None):
            seen.append(path)
            return 200, json.dumps({"text": "line one\nline two\n"})

        with mock.patch.object(drill, "_wrapper_get", fake_get):
            text = drill.pane_text(5, scrollback=200)
        self.assertEqual(text, "line one\nline two\n")
        self.assertEqual(seen, ["/api/1.0/panes/5/text?scrollback=200"])

    def test_pane_text_is_none_on_failure(self):
        with mock.patch.object(drill, "_wrapper_get", lambda *_a, **_k: (500, "")):
            self.assertIsNone(drill.pane_text(5))

    def test_pane_exists_reads_the_pane_listing(self):
        body = '{"panes": [{"pane_id": 5, "title": "t", "tty_name": "/dev/ttys001"}]}'
        with mock.patch.object(drill, "_wrapper_get", lambda *_a, **_k: (200, body)):
            self.assertTrue(drill.pane_exists(5))
            self.assertFalse(drill.pane_exists(6))

    def test_type_and_enter_posts_the_text_with_a_carriage_return(self):
        seen = []

        def fake_post(path, body=None, timeout=None):
            seen.append((path, body))
            return 200, '{"status":"typed"}'

        with mock.patch.object(drill, "_wrapper_post", fake_post):
            res = drill.type_and_enter(5, "hello")
        self.assertEqual(res.returncode, 0)
        self.assertEqual(seen, [("/api/1.0/panes/5/text", {"text": "hello\r"})])

    def test_type_and_enter_reports_a_route_failure(self):
        with mock.patch.object(drill, "_wrapper_post", lambda *_a, **_k: (500, "")):
            self.assertEqual(drill.type_and_enter(5, "hello").returncode, 1)

    def test_wrapper_base_accepts_loopback_and_rejects_remote(self):
        with mock.patch.dict(os.environ, {"SUPERVISOR_WRAPPER_URL": "http://127.0.0.1:19999"}):
            self.assertEqual(drill._wrapper_base(), "http://127.0.0.1:19999")
        with mock.patch.dict(os.environ, {"SUPERVISOR_WRAPPER_URL": "http://evil.example:18090"}):
            self.assertEqual(drill._wrapper_base(), "http://localhost:18090")
        with mock.patch.dict(os.environ, {"SUPERVISOR_WRAPPER_URL": "not-a-url"}):
            self.assertEqual(drill._wrapper_base(), "http://localhost:18090")


if __name__ == "__main__":
    unittest.main()
