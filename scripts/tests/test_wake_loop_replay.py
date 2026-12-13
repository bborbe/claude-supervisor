#!/usr/bin/env python3
"""Fixtures for `scripts/tests/wake-loop-replay.py` — the two-build differential DoD2 rests on.

The point of the driver is that the SAME transcript and the SAME driver produce different
dispatch counts on two trees, and that the difference is the guard's. A driver that refused
on a missing script would make both runs identical; one that counted prints rather than
dispatches would score a print-only implementation as correct.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import json
import os
import tempfile
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)
_REPO = os.path.dirname(_SCRIPTS)

#: The tree that carries the guard is the checkout this test lives in.
POST_GUARD_TREE = _REPO

SESSION = "712a1385-4bf3-4922-bd14-d1aabe192247"
ITEM = "aaaa1111222233334444555566667777"
UNKNOWN = "deadbeef"


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


replay = _load("wake_loop_replay", "wake-loop-replay.py")


def fixture(tmp):
    """A transcript, a one-item store snapshot and a one-session registry under `tmp`."""
    transcript = os.path.join(tmp, "transcript.txt")
    with open(transcript, "w", encoding="utf-8") as handle:
        handle.write("attention gate: %s (%s): label one\n" % (ITEM, SESSION[:8]))
        handle.write("attention gate: %s (%s): label two\n" % (UNKNOWN, SESSION[:8]))
        handle.write("attention cleared: %s\n" % SESSION[:8])
    items = os.path.join(tmp, "items.json")
    with open(items, "w", encoding="utf-8") as handle:
        json.dump([{"item_id": ITEM, "producer_id": SESSION, "state": "open"}], handle)
    registry = os.path.join(tmp, "registry")
    os.makedirs(registry)
    with open(os.path.join(registry, "1.json"), "w", encoding="utf-8") as handle:
        json.dump({"sessionId": SESSION}, handle)
    return transcript, items, registry


def run(transcript, tree, items, registry):
    out = io.StringIO()
    with contextlib.redirect_stdout(out):
        replay.main(["--transcript", transcript, "--tree", tree,
                     "--items", items, "--registry", registry])
    lines = out.getvalue().strip().splitlines()
    body, summary = lines[:-1], lines[-1]
    counts = dict(part.split("=") for part in summary.split() if "=" in part)
    dispatched = [ln.split(None, 1)[1] for ln in body if ln.startswith("dispatch")]
    skipped = [ln.split(None, 1)[1] for ln in body if ln.startswith("skip")]
    return counts, dispatched, skipped


class TwoBuilds(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.transcript, self.items, self.registry = fixture(self.tmp.name)

    def test_only_gate_lines_are_tokens(self):
        self.assertEqual(replay.tokens_from(self.transcript), [ITEM, UNKNOWN])

    def test_pre_guard_tree_dispatches_everything(self):
        """A tree with no admission command is the pre-guard build: every line dispatches."""
        empty = os.path.join(self.tmp.name, "pre")
        os.makedirs(empty)
        counts, dispatched, skipped = run(self.transcript, empty, self.items, self.registry)
        self.assertEqual((counts["tokens"], counts["dispatches"]), ("2", "2"))
        self.assertEqual(dispatched, [ITEM, UNKNOWN])
        self.assertEqual(skipped, [])

    def test_post_guard_tree_skips_the_phantom(self):
        """Identity, not just the count: an inverted guard would score the same totals."""
        counts, dispatched, skipped = run(self.transcript, POST_GUARD_TREE, self.items, self.registry)
        self.assertEqual((counts["tokens"], counts["dispatches"], counts["skipped"]), ("2", "1", "1"))
        self.assertEqual(dispatched, [ITEM])
        self.assertEqual(skipped, [UNKNOWN])

    def test_the_differential_is_the_guard(self):
        """Same transcript, same driver, two trees — only the guard separates the outcomes."""
        empty = os.path.join(self.tmp.name, "pre")
        os.makedirs(empty)
        _, before, _ = run(self.transcript, empty, self.items, self.registry)
        _, after, _ = run(self.transcript, POST_GUARD_TREE, self.items, self.registry)
        self.assertEqual(before, [ITEM, UNKNOWN])
        self.assertEqual(after, [ITEM])


if __name__ == "__main__":
    unittest.main()
