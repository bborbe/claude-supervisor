#!/usr/bin/env python3
"""Fixtures for `scripts/tests/snapshot-at.py` — the point-in-time store reconstruction.

The live store answers "what is open now"; a replay of a recorded transcript needs what was
open *then*. The reconstruction is the only thing standing between the replay and a positive
control that fails for the wrong reason, so its two edge cases are pinned here: an item closed
before the cutoff is out, an item closed after it is still in.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import importlib.util
import json
import os
import tempfile
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(_HERE, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


snap = _load("snapshot_at", "snapshot-at.py")

OPEN_BEFORE = "aaaa1111222233334444555566667777"
OPEN_AFTER = "bbbb1111222233334444555566667777"
CLOSED_BEFORE = "cccc1111222233334444555566667777"
CLOSED_AFTER = "dddd1111222233334444555566667777"
SESSION = "712a1385-4bf3-4922-bd14-d1aabe192247"

CUTOFF = 1796000000.0  # 2026-12-01-ish, as an epoch float like the real records carry


def write_item(state_dir, item_id, opened):
    """One `.open.json` per item — the reader loads one JSON object per file, not a stream."""
    path = os.path.join(state_dir, "%s.open.json" % item_id)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(json.dumps({"item_id": item_id, "session_id": SESSION, "ts": opened}))


def write_close(state_dir, item_id, when):
    path = os.path.join(state_dir, "%s.events.jsonl" % SESSION)
    with open(path, "a", encoding="utf-8") as handle:
        handle.write(json.dumps({"item_id": item_id, "session_id": SESSION,
                                 "ts": when, "closed_by": "operator"}) + "\n")


class Reconstruction(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        d = self.tmp.name
        write_item(d, OPEN_BEFORE, CUTOFF - 100)
        write_item(d, OPEN_AFTER, CUTOFF + 100)
        write_item(d, CLOSED_BEFORE, CUTOFF - 200)
        write_item(d, CLOSED_AFTER, CUTOFF - 300)
        write_close(d, CLOSED_BEFORE, CUTOFF - 50)
        write_close(d, CLOSED_AFTER, CUTOFF + 50)

    def ids(self):
        return sorted(it["item_id"] for it in snap.snapshot(self.tmp.name, CUTOFF))

    def test_item_opened_before_the_cutoff_and_still_open_is_in(self):
        self.assertIn(OPEN_BEFORE, self.ids())

    def test_item_opened_after_the_cutoff_is_out(self):
        self.assertNotIn(OPEN_AFTER, self.ids())

    def test_item_closed_before_the_cutoff_is_out(self):
        self.assertNotIn(CLOSED_BEFORE, self.ids())

    def test_item_closed_after_the_cutoff_is_still_in(self):
        self.assertIn(CLOSED_AFTER, self.ids())

    def test_epoch_float_timestamps_parse(self):
        """The records carry float epochs; an ISO-only parser yields an empty snapshot."""
        self.assertEqual(len(self.ids()), 2)

    def test_output_matches_the_store_item_shape(self):
        first = snap.snapshot(self.tmp.name, CUTOFF)[0]
        self.assertEqual(sorted(first.keys()), ["item_id", "producer_id", "state"])
        self.assertEqual(first["state"], "open")


if __name__ == "__main__":
    unittest.main()
