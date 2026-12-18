#!/usr/bin/env python3
"""Tests for `attention-ask.py poll`'s `ON_BOARD:` flag.

`OPEN` says the store still holds the ask unanswered. It does not say the
operator can see it: the board withholds an operator-targeted open row in four
documented cases, and the answered twin withholds one INDEFINITELY — its
suppression is keyed on dedup key + payload against a durable index that
outlives the twin's own record. A manager polling such a re-raise read `OPEN` on
every tick and waited on a card that was never rendered. Measured 2026-12-13:
4 of 108 operator-targeted open items were withheld this way.

The flag exists to separate "not answered yet" from "cannot be seen". Four
cases, and the last two are the ones a regression misses — a `goal:` card is
withheld BY DESIGN (reporting it would fire on every manager card), and a board
read that FAILS must never render as absence (a 404 is the ordinary case on a
remote store, where the board route is not mounted at all).

Run: python3 -m unittest discover -s scripts/tests -p 'test_attention_ask_poll_unseen.py' -v
"""

import importlib.util
import io
import json
import os
import sys
import unittest
import urllib.error
from unittest import mock

_SCRIPTS_DIR = os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
_SCRIPT = os.path.join(_SCRIPTS_DIR, "attention-ask.py")

_spec = importlib.util.spec_from_file_location("attention_ask_poll_unseen", _SCRIPT)
ask = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(ask)

#: A store item id: 32 lowercase hex characters, the shape the store mints.
#: `poll` refuses any other shape before it reaches the store.
STORE_ITEM_ID = "0123456789abcdef0123456789abcdef"
OTHER_ITEM_ID = "fedcba9876543210fedcba9876543210"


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


def open_item(target="operator"):
    """An open, unanswered item — the record shape `cmd_poll` reads."""
    item = {
        "item_id": STORE_ITEM_ID,
        "state": "open",
        "producer_id": "p",
        "payload": "a question",
        "options": [],
    }
    if target is not None:
        item["target"] = target
    return item


class BoardAwareStore:
    """A urlopen fake that answers the item read and the board read apart.

    `board` is either a list of board rows, or an exception instance to raise on
    the board read.
    """

    def __init__(self, item, board):
        self.item = item
        self.board = board
        self.board_calls = 0

    def __call__(self, req, timeout=None, **kwargs):
        url = req if isinstance(req, str) else req.full_url
        if url.rstrip("/").endswith("/api/1.0/attention/board"):
            self.board_calls += 1
            if isinstance(self.board, Exception):
                raise self.board
            return FakeResponse(self.board)
        return FakeResponse(self.item)


def poll(item, board):
    store = BoardAwareStore(item, board)
    with mock.patch.object(ask.urllib.request, "urlopen", store):
        out = io.StringIO()
        rc = ask.cmd_poll(STORE_ITEM_ID, out=out)
    return rc, out.getvalue(), store


class PollOnBoardFlagTest(unittest.TestCase):
    def test_absent_from_the_board_reports_on_board_no(self):
        """The defect this flag exists for: open in the store, not rendered."""
        rc, text, store = poll(open_item(), [{"item_id": OTHER_ITEM_ID}])
        self.assertEqual(rc, 0)
        self.assertIn("OPEN", text.splitlines())
        self.assertIn("ON_BOARD: no", text)
        self.assertEqual(store.board_calls, 1)

    def test_present_on_the_board_prints_only_open(self):
        """The positive control: a rendered card must not be reported absent."""
        rc, text, store = poll(open_item(), [{"item_id": STORE_ITEM_ID}])
        self.assertEqual(rc, 0)
        self.assertIn("OPEN", text.splitlines())
        self.assertNotIn("ON_BOARD", text)
        self.assertEqual(store.board_calls, 1)

    def test_goal_targeted_card_is_never_reported_absent(self):
        """A `goal:`/`topic:` card is withheld by design, so this must not fire.

        It also must not read the board at all — the check is scoped before the
        read, so a manager card costs no extra request.
        """
        rc, text, store = poll(open_item(target="goal:some goal"), [{"item_id": OTHER_ITEM_ID}])
        self.assertEqual(rc, 0)
        self.assertIn("OPEN", text.splitlines())
        self.assertNotIn("ON_BOARD", text)
        self.assertEqual(store.board_calls, 0)

    def test_unreadable_board_is_not_absence(self):
        """A failed board read must never render as `ON_BOARD: no`.

        The 404 is the ordinary case: the board route is mounted on the
        host-local router only, so a remote `ATTENTION_STORE_URL` answers 404
        for a path that exists. Reading that as "absent" would call every card
        on the machine missing.
        """
        for failure in (
            urllib.error.HTTPError("u", 404, "not found", None, io.BytesIO(b"")),
            urllib.error.URLError("unreachable"),
            TimeoutError("timed out"),
            ValueError("bad json"),
        ):
            with self.subTest(failure=type(failure).__name__):
                rc, text, store = poll(open_item(), failure)
                self.assertEqual(rc, 0)
                self.assertIn("OPEN", text.splitlines())
                self.assertNotIn("ON_BOARD", text)
                self.assertEqual(store.board_calls, 1)


class PollHeldCardTest(unittest.TestCase):
    """A HELD card (state open + answered_at) is the operator's live answer
    awaiting delivery — poll must print ANSWERED, not OPEN. A card reopened
    after a failed delivery (answer_delivery failed_returned) stays OPEN."""

    def test_held_card_prints_answered(self):
        held = {
            "item_id": STORE_ITEM_ID,
            "state": "open",
            "answered_at": "2026-12-17T18:43:11Z",
            "answered_by": "operator",
            "answered_client": {
                "user_agent": "Mozilla/5.0",
                "remote_addr": "127.0.0.1:1",
                "automation": False,
            },
            "answer": {"kind": "option", "value": "run it"},
            "target": "operator",
        }
        rc, text, store = poll(held, [])
        self.assertEqual(rc, 0)
        self.assertIn("ANSWERED: option: run it", text)
        self.assertNotIn("OPEN", text.splitlines())

    def test_reopened_card_prints_open(self):
        reopened = {
            "item_id": STORE_ITEM_ID,
            "state": "open",
            "answer_delivery": "failed_returned",
            "answered_at": "2026-12-17T18:43:11Z",
            "answered_by": "operator",
            "target": "operator",
        }
        rc, text, store = poll(reopened, [{"item_id": STORE_ITEM_ID}])
        self.assertEqual(rc, 0)
        self.assertIn("OPEN", text.splitlines())


if __name__ == "__main__":
    unittest.main()
