#!/usr/bin/env python3
"""Capture `attention-ask.py`'s `poll` subcommand into `fixtures.json`.

Run before the Python is ported.

## ⚠️ This is the `poll` half only — `post` is a separate, much larger capture

`attention-ask.py` is 2,641 lines and 68 functions. Its two live consumers need two
different subcommands:

| subcommand | transitive closure | needed by |
|---|---|---|
| `poll` | **12 of 68 functions** | `scripts/pane-wake.py:103` |
| `post` | **58 of 68 functions** | `scripts/drive-escalate.py:311` |
| `post-batch` | 47 | nothing here |
| `decline` | 5 | nothing here |

`post` alone is 85% of the script, so it is a cluster to slice, not a leaf to capture.
This file pins `poll`, which is bounded and is the one `pane-wake` needs.

## The store is a fixture HTTP server

`STORE` is read from `ATTENTION_STORE_URL` at import, so the capture points the real
script at an in-process server and exercises the real `fetch_item` / `_headers` path
rather than stubbing the transport.

Usage:
    python3 testdata/attentionask/capture.py
"""

import http.server
import json
import os
import subprocess
import sys
import threading

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "attention-ask.py")

ITEM = "0123456789abcdef0123456789abcdef"
MISSING = "fedcba9876543210fedcba9876543210"

OPEN_ITEM = {
    "item_id": ITEM,
    "state": "open",
    "payload": "Which option?",
    "producer_id": "worker-1",
}

ANSWERED_ITEM = {
    "item_id": ITEM,
    "state": "answered",
    "answered_at": "2026-12-12T10:00:00Z",
    "answered_by": "operator",
    "answer": {"kind": "option", "value": "1"},
    "payload": "Which option?",
}

#: The same answer WITH a dict `answered_client` — the field `attribution.classify` needs
#: before it will attribute the record at all. Without it the record reads
#: `UNATTRIBUTED`, a different terminal for the same visible content. A non-dict is
#: treated as absent (`answered-attribution.py:104`), so a string does not count.
ANSWERED_OPERATOR = dict(ANSWERED_ITEM, answered_client={"user_agent": "Mozilla/5.0"})
ANSWERED_AUTOMATED = dict(ANSWERED_ITEM, answered_client={"automation": True})

#: (name, served items by id, argv)
CASES = [
    ("open-item", {ITEM: OPEN_ITEM}, ["poll", ITEM]),
    ("answered-unattributed", {ITEM: ANSWERED_ITEM}, ["poll", ITEM]),
    ("answered-operator", {ITEM: ANSWERED_OPERATOR}, ["poll", ITEM]),
    ("answered-automated", {ITEM: ANSWERED_AUTOMATED}, ["poll", ITEM]),
    ("answered-at-flag", {ITEM: ANSWERED_OPERATOR}, ["poll", ITEM, "--answered-at"]),
    ("not-found", {}, ["poll", MISSING]),
    ("refused-short-id", {}, ["poll", "abc123"]),
    ("refused-empty-id", {}, ["poll", ""]),
]


class Store(http.server.BaseHTTPRequestHandler):
    items = {}

    def do_GET(self):
        prefix = "/api/1.0/attention/"
        if not self.path.startswith(prefix):
            self.send_error(404)
            return
        item = self.items.get(self.path[len(prefix):])
        if item is None:
            body = json.dumps({"error": "no such item"}).encode()
            self.send_response(404)
        else:
            body = json.dumps(item).encode()
            self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass


def capture(name, items, argv, url):
    Store.items = items
    proc = subprocess.run(
        [sys.executable, SCRIPT, *argv],
        capture_output=True,
        text=True,
        env=dict(
            os.environ,
            ATTENTION_STORE_URL=url,
            PYTHONHASHSEED="0",
            # Keep the carrier/state dirs out of the operator's real ~/.claude.
            HOME=os.environ.get("TMPDIR", "/tmp"),
        ),
    )
    return {
        "name": name,
        "items": items,
        "argv": argv,
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
    }


def main():
    server = http.server.HTTPServer(("127.0.0.1", 0), Store)
    url = "http://127.0.0.1:%d" % server.server_port
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        fixtures = [capture(name, items, argv, url) for name, items, argv in CASES]
    finally:
        server.shutdown()
        server.server_close()

    out = os.path.join(HERE, "fixtures.json")
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for case in fixtures:
        print(
            "%-20s exit=%d stdout=%r"
            % (case["name"], case["exit"], case["stdout"].splitlines()[:1])
        )
    return 0


if __name__ == "__main__":
    sys.exit(main())
