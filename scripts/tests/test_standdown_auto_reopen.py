#!/usr/bin/env python3
"""The subject stand-down marker has ONE Python read; the open queue moved to Go.

`/supervisor:stop` writes `<branch>--<slug>.stopped` in the sweep-gate state dir. The
open queue (`scripts/open-queue.py`) read that marker for the goal and topic tiers; it is
`claude-wrapper open-queue` (`pkg/openqueue`) now, and its probes moved to Go with the
port — `pkg/openqueue/openqueue_test.go` and the parity fixture capture the same
scenarios (a flagged row opens under a stopped goal, an unflagged one is skipped
`subject stood down`, the topic tier through the body `## Goals`, the collision case,
`managed_by`, and the marker keyed by slug not task title).

What stays here is the structural half: no Python file may define a second predicate,
and `adopt-orphans.py` still reads the Go `manager-liveness --json` `stopped` field.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import glob
import os
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPTS = os.path.dirname(_HERE)


class OneResolverTest(unittest.TestCase):
    """SC6 — the marker read is one function, and the Python consumer calls it."""

    def test_no_python_definition_and_the_consumer_references_the_go_field(self):
        # The predicate has ONE implementation: the Go `manager-liveness --json`
        # `stopped` field. The Python `def is_subject_stopped` that used to mirror it
        # was deleted with `scripts/manager-liveness.py`, so no Python file may define
        # it any more — the consumer delegates to the Go binary rather than calling one.
        hits = []
        for path in glob.glob(os.path.join(SCRIPTS, "*.py")):
            with open(path, encoding="utf-8") as handle:
                if "def is_subject_stopped" in handle.read():
                    hits.append(os.path.basename(path))

        self.assertEqual(hits, [], "the Python predicate is gone; the Go field is its only home")

        for consumer in ("adopt-orphans.py",):
            with open(os.path.join(SCRIPTS, consumer), encoding="utf-8") as handle:
                body = handle.read()
                self.assertIn("manager-liveness", body, consumer)
                self.assertIn('"stopped"', body, consumer)


if __name__ == "__main__":
    unittest.main()
