#!/usr/bin/env python3
"""The restart-worker hold reader keeps a legacy read for the pre-move store."""

import importlib.util
import json
import os
import tempfile
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)
_spec = importlib.util.spec_from_file_location(
    "restart_worker", os.path.join(_SCRIPTS, "restart-worker.py")
)
rw = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(rw)


class LegacyHoldFallback(unittest.TestCase):
    def test_read_holds_falls_back_to_legacy_store(self):
        with tempfile.TemporaryDirectory() as d:
            legacy = os.path.join(d, "legacy.json")
            with open(legacy, "w", encoding="utf-8") as handle:
                json.dump({"version": 1, "holds": {"sid-1": {"reason": "operator"}}}, handle)
            missing = os.path.join(d, "missing.json")
            saved = (rw.HOLDS_PATH, rw._DEFAULT_HOLDS_PATH, rw.LEGACY_HOLDS_PATH)
            try:
                rw.HOLDS_PATH = missing
                rw._DEFAULT_HOLDS_PATH = missing
                rw.LEGACY_HOLDS_PATH = legacy
                self.assertIn("sid-1", rw.read_holds())
            finally:
                rw.HOLDS_PATH, rw._DEFAULT_HOLDS_PATH, rw.LEGACY_HOLDS_PATH = saved

    def test_explicit_path_never_falls_back(self):
        with tempfile.TemporaryDirectory() as d:
            legacy = os.path.join(d, "legacy.json")
            with open(legacy, "w", encoding="utf-8") as handle:
                json.dump({"version": 1, "holds": {"sid-1": {"reason": "operator"}}}, handle)
            explicit = os.path.join(d, "explicit.json")
            saved = (rw.HOLDS_PATH, rw._DEFAULT_HOLDS_PATH, rw.LEGACY_HOLDS_PATH)
            try:
                rw.HOLDS_PATH = explicit
                rw._DEFAULT_HOLDS_PATH = os.path.join(d, "default.json")
                rw.LEGACY_HOLDS_PATH = legacy
                self.assertEqual(rw.read_holds(), {})
            finally:
                rw.HOLDS_PATH, rw._DEFAULT_HOLDS_PATH, rw.LEGACY_HOLDS_PATH = saved


if __name__ == "__main__":
    unittest.main()
