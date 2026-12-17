#!/usr/bin/env python3
"""Capture `restart-precheck.py`'s decision functions into `fixtures.json`.

Run before the Python is ported. This script has **three live `load_sibling` sites** —
`scripts/close-idle-tab.py:75`, `scripts/close-worker.py:1320`,
`scripts/reap-idle-headless.py:100` — so its consumers call functions, never a
subcommand. The fixture records function returns and printed output, and the Go parity
test compares against those.

⚠️ **Every store-touching function takes an injectable `get`,** and that is what makes
this capturable at all: the real `store_get` talks to a live attention store, but
`card_is_live_channel`, `gate_is_answerable` and `has_open_own_card` accept a `get` and
call it by path. The capture supplies a fixture `get` and pins the decision, not the
transport.

Usage:
    python3 testdata/restartprecheck/capture.py
"""

import contextlib
import importlib.util
import io
import json
import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "restart-precheck.py")

ITEM = "0123456789abcdef0123456789abcdef"


def load_script():
    spec = importlib.util.spec_from_file_location("restart_precheck", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def make_get(payloads):
    """A `get` that serves `payloads` by path; anything absent answers None."""
    def get(path):
        return payloads.get(path)
    return get


#: (name, payloads) for `card_is_live_channel`.
CARD_CASES = [
    (
        "open-reaches-headless",
        {f"/api/1.0/attention/{ITEM}": {"state": "open", "answer_mechanism": "poll"}},
    ),
    (
        "open-message-mechanism",
        {f"/api/1.0/attention/{ITEM}": {"state": "open", "answer_mechanism": "message"}},
    ),
    (
        "answered-delivered",
        {
            f"/api/1.0/attention/{ITEM}": {"state": "answered", "answered_at": "2026-12-12T10:00:00Z"},
            f"/api/1.0/attention/{ITEM}/attempt": {"status": "delivered"},
        },
    ),
    (
        "answered-not-delivered",
        {
            f"/api/1.0/attention/{ITEM}": {"state": "answered", "answered_at": "2026-12-12T10:00:00Z"},
            f"/api/1.0/attention/{ITEM}/attempt": {"status": "failed"},
        },
    ),
    (
        "answered-no-delivery-report",
        {f"/api/1.0/attention/{ITEM}": {"state": "answered", "answered_at": "2026-12-12T10:00:00Z"}},
    ),
    ("closed-without-answer", {f"/api/1.0/attention/{ITEM}": {"state": "closed"}}),
    ("absent", {}),
]


def card_cases(module):
    out = []
    for name, payloads in CARD_CASES:
        get = make_get(payloads)
        try:
            result, error = module.card_is_live_channel(ITEM, get), None
        except module.StoreUnreadable as exc:
            result, error = None, str(exc)
        out.append({"name": name, "payloads": payloads, "result": result, "error": error})
    return out


def gate_cases(module):
    """⚠️ The listing path carries `?limit=`, and a first version of this capture used
    the bare `/api/1.0/attention` — which answered `None`, raised `StoreUnreadable`, and
    was swallowed by `gate_is_answerable`'s deliberately broad `except`, so all four
    cases returned True. A non-discriminating fixture that looks like a passing one."""
    listing = "/api/1.0/attention?limit=%d" % module.OPEN_LIST_LIMIT
    cases = [
        (
            "pane-session-always-answerable",
            {"entrypoint": "cli", "sessionId": "s1"},
            "⏰ Next: nothing",
            {},
        ),
        (
            "headless-with-open-own-card",
            {"entrypoint": "sdk-cli", "sessionId": "s1"},
            "⏰ Next: nothing",
            {listing: [{"state": "open", "producer_id": "s1"}]},
        ),
        (
            "headless-with-live-card-id",
            {"entrypoint": "sdk-cli", "sessionId": "s1"},
            f"approve: run it ({ITEM})",
            {
                listing: [],
                f"/api/1.0/attention/{ITEM}": {"state": "open", "answer_mechanism": "poll"},
            },
        ),
        (
            "headless-with-dead-card-id",
            {"entrypoint": "sdk-cli", "sessionId": "s1"},
            f"approve: run it ({ITEM})",
            {
                listing: [],
                f"/api/1.0/attention/{ITEM}": {"state": "open", "answer_mechanism": "message"},
            },
        ),
        (
            "headless-unreadable-store-fails-closed",
            {"entrypoint": "sdk-cli", "sessionId": "s1"},
            "⏰ Next: nothing",
            {},
        ),
    ]
    out = []
    for name, rec, closer, payloads in cases:
        get = make_get(payloads)
        out.append(
            {
                "name": name,
                "record": rec,
                "closer": closer,
                "payloads": payloads,
                "result": module.gate_is_answerable(rec, closer, get),
            }
        )
    return out


def reach_cases(module):
    out = []
    for name, item in [
        ("poll-mechanism", {"answer_mechanism": "poll"}),
        ("message-mechanism", {"answer_mechanism": "message"}),
        ("no-mechanism", {}),
    ]:
        out.append({"name": name, "item": item, "result": module.reaches_headless(item)})
    return out


def refuse_cases(module):
    out = []
    for reason, detail in [
        ("gate-held", "the session is headless and its card is gone"),
        ("worktree-dirty", "3 tracked files differ"),
    ]:
        buf = io.StringIO()
        with contextlib.redirect_stdout(buf):
            code = module.refuse(reason, detail)
        out.append(
            {"name": reason, "detail": detail, "stdout": buf.getvalue(), "exit": code}
        )
    return out


def occupant_cases(module):
    """`pid_is_alive` is exercised only with pids whose answer cannot vary:
    1 is always there, and 0 / a negative is rejected before any syscall."""
    entries = [
        ("a", {"cwd": "/w", "sessionId": "s1", "pid": 1}),
        ("b", {"cwd": "/w", "sessionId": "s2", "pid": 1}),
        ("c", {"cwd": "/w", "sessionId": "s3", "pid": 0}),
        ("d", {"cwd": "/other", "sessionId": "s4", "pid": 1}),
    ]
    return [
        {
            "name": "counts-live-others-in-same-cwd",
            "entries": [[k, v] for k, v in entries],
            "cwd": "/w",
            "sid": "s1",
            "result": module.other_occupants(entries, "/w", "s1"),
        },
        {
            "name": "no-cwd-is-zero",
            "entries": [[k, v] for k, v in entries],
            "cwd": "",
            "sid": "s1",
            "result": module.other_occupants(entries, "", "s1"),
        },
        {
            "name": "pid-zero-is-not-alive",
            "entries": [],
            "cwd": "/w",
            "sid": "s9",
            "result": module.pid_is_alive(0),
        },
        {
            "name": "negative-pid-is-not-alive",
            "entries": [],
            "cwd": "/w",
            "sid": "s9",
            "result": module.pid_is_alive(-1),
        },
    ]


def worktree_cases(module):
    """Only the `not-a-repo` arm — a plain temp dir, which cannot vary."""
    with tempfile.TemporaryDirectory() as root:
        return [
            {
                "name": "not-a-repo",
                "result": list(module.worktree_probe(root)),
            }
        ]


def main():
    module = load_script()
    fixtures = {
        "card_is_live_channel": card_cases(module),
        "gate_is_answerable": gate_cases(module),
        "reaches_headless": reach_cases(module),
        "refuse": refuse_cases(module),
        "occupants": occupant_cases(module),
        "worktree": worktree_cases(module),
    }
    out = os.path.join(HERE, "fixtures.json")
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for name, rows in fixtures.items():
        print("%-24s %d cases" % (name, len(rows)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
