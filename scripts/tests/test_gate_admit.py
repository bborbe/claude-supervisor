#!/usr/bin/env python3
"""Fixtures for `scripts/gate-admit.py` — the pre-dispatch admission in front of the gate answerer.

Every case here is a wake line a manager would otherwise dispatch on. The file exists for a pair
of properties that pull in opposite directions: a phantom line must cost nothing, and a session
token that DOES name open items must still get through. Narrowing the expansion back to an
item-id membership test satisfies the first and silently breaks the second — that is the
2026-11-29 regression, measured then as 231 of 239 woken manager-tier gates never evaluated.

The wake loop below is the harness the task's DoD2 replays: it runs the admission program per
line and counts stub dispatches and answer attempts. `test_removing_the_guard_dispatches_phantoms`
is the red-on-deletion proof — it substitutes a pass-through admission and shows the phantom
lines dispatching, so the green run above it cannot be a no-op.

Run: python3 -m unittest discover -s scripts/tests -v
"""

import contextlib
import importlib.util
import io
import os
import unittest

_SCRIPTS = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))


def _load(name, filename):
    spec = importlib.util.spec_from_file_location(name, os.path.join(_SCRIPTS, filename))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


ga = _load("gate_admit", "gate-admit.py")

#: A session that DOES hold an open item.
SESSION = "712a1385-4bf3-4922-bd14-d1aabe192247"
#: A session the registry lists with nothing open.
IDLE_SESSION = "476751ff-62d8-45e5-9398-dfa8ce428e18"
ITEM = "0005cb010bf706af3416ea399735f08c"
OTHER_ITEM = "1f0b9c7a5e3d2b4a8c6f0e1d2a3b4c5d"
#: 8 hex, session-SHAPED, and not a session anywhere.
UNKNOWN = "deadbeef"


def item(item_id=ITEM, producer_id=SESSION, state="open"):
    return {"item_id": item_id, "producer_id": producer_id, "state": state}


def wake_loop(tokens, items, sessions, admit_fn=None):
    """The manager's wake loop: admit each line, then dispatch a counted stub.

    `admit_fn` is the seam the red-on-deletion test uses. The real program is the default;
    a pass-through stands in for "the guard was never wired in".
    """
    admit_fn = admit_fn or ga.admit
    dispatches, answers = [], []
    for token in tokens:
        if admit_fn(token, items, sessions) != "admit":
            continue
        dispatches.append(token)
        answers.append(token)  # one answer attempt per admitted line
    return dispatches, answers


class Phantom(unittest.TestCase):
    """A line whose token names nothing open must cost nothing."""

    def test_unknown_id_is_skipped(self):
        self.assertEqual(ga.admit(UNKNOWN, [item()], {IDLE_SESSION}), "skip | not a store item")

    def test_unknown_id_costs_no_dispatch(self):
        dispatches, answers = wake_loop([UNKNOWN], [item()], {IDLE_SESSION})
        self.assertEqual(dispatches, [])
        self.assertEqual(answers, [])

    def test_session_with_zero_open_items_skips(self):
        self.assertEqual(ga.admit(IDLE_SESSION, [item()], {IDLE_SESSION}),
                         "skip | session has no open items")

    def test_zero_item_session_verdict_differs_from_unknown(self):
        """The two phantom classes must be distinguishable, or a three-case test is a two-case one.

        On the unchanged checker both fall through to the same `skip | not a store item`
        (as `pkg/gateanswercheck` does), so this assertion is what keeps the branches apart.
        """
        zero = ga.admit(IDLE_SESSION, [item()], {IDLE_SESSION})
        unknown = ga.admit(UNKNOWN, [item()], {IDLE_SESSION})
        self.assertNotEqual(zero, unknown)

    def test_minted_during_test_id_is_skipped(self):
        """An id absent from every fixture and constant — a hardcoded allowlist cannot cover it."""
        minted = "9c1e4f7a2b8d6035"
        self.assertEqual(ga.admit(minted, [item()], {IDLE_SESSION}), "skip | not a store item")

    def test_registry_unreadable_refuses(self):
        """An unreadable registry must refuse, not fall back to shape alone."""
        self.assertEqual(ga.admit(IDLE_SESSION, [item()], None), "skip | registry unreadable")

    def test_unreadable_store_refuses(self):
        out = io.StringIO()
        with contextlib.redirect_stdout(out):
            rc = ga.main([ITEM, "--items", "/nonexistent/fixture.json"])
        self.assertEqual(rc, 1)
        self.assertEqual(out.getvalue().strip(), "skip | store unreadable")

    def test_closed_item_is_not_open(self):
        """Only `state: open` counts — a closed card is not a gate."""
        self.assertEqual(ga.admit(ITEM, [item(state="answered")], set()),
                         "skip | not a store item")


class Admitted(unittest.TestCase):
    """A token with an open item behind it must get through — the positive control."""

    def test_open_item_id_admits(self):
        self.assertEqual(ga.admit(ITEM, [item()], set()), "admit")

    def test_session_with_one_open_item_admits(self):
        self.assertEqual(ga.admit(SESSION, [item()], {SESSION}), "admit")

    def test_session_prefix_admits(self):
        """The 8-hex prefix a wake line actually carries resolves to the same session."""
        self.assertEqual(ga.admit(SESSION[:8], [item()], {SESSION}), "admit")

    def test_positive_control_dispatches_once(self):
        dispatches, answers = wake_loop([ITEM], [item()], set())
        self.assertEqual(dispatches, [ITEM])
        self.assertEqual(answers, [ITEM])

    def test_hst_prefixed_item_admits(self):
        """The rule names `hst:<item-id>` as well as a bare id; the prefix must not lose the gate."""
        self.assertEqual(ga.admit("hst:" + ITEM, [item()], set()), "admit")

    def test_hst_prefixed_unknown_still_skips(self):
        self.assertEqual(ga.admit("hst:" + UNKNOWN, [item()], set()), "skip | not a store item")

    def test_main_admits_end_to_end(self):
        """The CLI path, not just the function — a wiring break would otherwise pass every case."""
        import json
        import tempfile
        with tempfile.TemporaryDirectory() as tmp:
            items_path = os.path.join(tmp, "items.json")
            with open(items_path, "w", encoding="utf-8") as handle:
                json.dump([item()], handle)
            out = io.StringIO()
            with contextlib.redirect_stdout(out):
                rc = ga.main([ITEM, "--items", items_path])
        self.assertEqual(rc, 0)
        self.assertEqual(out.getvalue().strip(), "admit")


class SetRelation(unittest.TestCase):
    """Membership is judged against the item set for THIS pass, not a constant."""

    def test_flip_moves_skip_to_admit(self):
        token = OTHER_ITEM
        before = ga.admit(token, [item()], set())
        after = ga.admit(token, [item(), item(item_id=OTHER_ITEM)], set())
        self.assertEqual((before, after), ("skip | not a store item", "admit"))

    def test_hardcoded_allowlist_fails_the_flip(self):
        """A constant decision cannot move with the set — that is the flip's whole point."""
        token = OTHER_ITEM
        allowlisted = lambda t, i, s: "admit" if t == OTHER_ITEM else "skip | not a store item"
        self.assertEqual(allowlisted(token, [item()], set()), "admit")
        self.assertEqual(ga.admit(token, [item()], set()), "skip | not a store item")


class RedOnDeletion(unittest.TestCase):
    """Removing the admission call must make the phantom lines dispatch."""

    def test_removing_the_guard_dispatches_phantoms(self):
        tokens = [UNKNOWN, IDLE_SESSION, ITEM]
        guarded, _ = wake_loop(tokens, [item()], {IDLE_SESSION})
        unguarded, _ = wake_loop(tokens, [item()], {IDLE_SESSION},
                                 admit_fn=lambda t, i, s: "admit")
        self.assertEqual(guarded, [ITEM])
        self.assertEqual(unguarded, tokens)


if __name__ == "__main__":
    unittest.main()
