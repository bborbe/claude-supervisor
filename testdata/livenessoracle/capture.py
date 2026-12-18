#!/usr/bin/env python3
"""Capture `liveness-oracle.py`'s CLI behaviour into fixtures.

Two files are written, because the two paths read different sources:

* `fixtures.json` — the five `--check` cases, driven by a fixture oracle endpoint
  (`WRAPPER_LIVENESS_ORACLE_URL`). The merged script's `_oracle_check` asks that endpoint
  first and only falls back to the store for an `unknown` verdict.
* `list-fixtures.json` — the `--list` / `--list --json` cases, driven by a fixture
  attention store (the `/api/1.0/session-heartbeat` and `/api/1.0/session-ledger`
  endpoints) and a fixture identity registry directory passed with `--dir`.

The `--list` fixture's identity records use `pid: 1` with no `procStart`, so
`session-identity.py` reads `alive: None` (the pid is occupied but identity cannot be
proved) — the same shape `_list_payload` includes. The dead record uses a pid no process
holds, so it reads `alive: False` and is excluded. Both are deterministic on any host.

Usage:
    python3 testdata/livenessoracle/capture.py
"""

import http.server
import json
import os
import subprocess
import sys
import tempfile
import threading

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "liveness-oracle.py")

LIVE = "aaaaaaaa-0000-0000-0000-000000000001"
NOT_LIVE = "bbbbbbbb-0000-0000-0000-000000000002"
MALFORMED = "cccccccc-0000-0000-0000-000000000003"
TWIN_A = "dddddddd-0000-0000-0000-000000000004"
TWIN_B = "dddddddd-0000-0000-0000-000000000005"

#: The oracle answers one row per id it knows, and a verdict for every id asked.
ROWS = [
    {"session_id": LIVE, "state": "live", "message": LIVE},
    {"session_id": NOT_LIVE, "state": "not-live", "message": "no heartbeat"},
    {"session_id": MALFORMED, "state": "malformed", "message": "not a session id"},
    {"session_id": TWIN_A, "state": "live", "message": TWIN_A},
    {"session_id": TWIN_B, "state": "live", "message": TWIN_B},
]

#: (name, argv) — one case per verdict the shim maps, plus the argparse refusal.
CASES = [
    ("live", ["--check", LIVE]),
    ("not-live", ["--check", NOT_LIVE]),
    ("malformed", ["--check", MALFORMED]),
    ("ambiguous", ["--check", "dddddddd"]),
    ("refusal-missing-check-value", ["--check"]),
]

# --- `--list` fixture inputs -------------------------------------------------------------

LIST_SID_LIVE = "11111111-0000-0000-0000-000000000001"
LIST_SID_STALE = "22222222-0000-0000-0000-000000000002"
LIST_SID_DEAD = "33333333-0000-0000-0000-000000000003"
LIST_SID_ENDPOINT = "44444444-0000-0000-0000-000000000004"

#: `/api/1.0/session-heartbeat` rows: one stamped, one endpoint-only, one dead.
LIST_HEARTBEAT = [
    {
        "session_id": LIST_SID_LIVE,
        "live": True,
        "source": "heartbeat",
        "state": "idle",
        "age_seconds": 3,
    },
    {
        "session_id": LIST_SID_ENDPOINT,
        "live": True,
        "source": "cluster",
        "state": "busy",
        "age_seconds": 12,
    },
    {
        "session_id": LIST_SID_DEAD,
        "live": False,
        "source": "heartbeat",
        "state": "idle",
        "age_seconds": 4000,
    },
]

#: `/api/1.0/session-ledger` rows — empty, so no ledger worker is expected to stamp.
LIST_LEDGER = []

#: Identity registry records. `pid: 1` with no `procStart` reads `alive: None`; the
#: dead record's pid is held by no process, so it reads `alive: False` and is excluded.
LIST_REGISTRY = [
    {
        "sessionId": LIST_SID_LIVE,
        "pid": 1,
        "status": "busy",
        "name": "worker-live",
        "formerNames": [],
        "cwd": "/tmp/live",
        "nameSource": "peer",
    },
    {
        "sessionId": LIST_SID_STALE,
        "pid": 1,
        "status": "idle",
        "name": "worker-stale",
        "formerNames": ["old-name"],
        "cwd": "/tmp/stale",
        "nameSource": "peer",
    },
    {
        "sessionId": LIST_SID_DEAD,
        "pid": 999999,
        "status": "idle",
        "name": "worker-dead",
        "formerNames": [],
        "cwd": "/tmp/dead",
        "nameSource": "peer",
    },
]

#: (name, flags, heartbeat, ledger, registry) — `registry` None means the directory does
#: not exist, so the default (missing) registry path is used.
LIST_CASES = [
    ("list", ["--list"], LIST_HEARTBEAT, LIST_LEDGER, LIST_REGISTRY),
    ("list-json", ["--list", "--json"], LIST_HEARTBEAT, LIST_LEDGER, LIST_REGISTRY),
    ("list-empty", ["--list"], [], [], []),
    ("list-json-empty", ["--list", "--json"], [], [], []),
    ("list-refusal-missing-registry", ["--list"], [], [], None),
]


class Oracle(http.server.BaseHTTPRequestHandler):
    """Serves ROWS at any path, honouring the `?session=` filter the shim may send."""

    def do_GET(self):
        rows = ROWS
        if "?" in self.path:
            wanted = {
                part.split("=", 1)[1]
                for part in self.path.split("?", 1)[1].split("&")
                if part.startswith("session=")
            }
            wanted = {value.replace("%2D", "-").lower() for value in wanted}
            rows = [row for row in ROWS if row["session_id"] in wanted]
        body = json.dumps(rows).encode("utf-8")
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass


class Store(http.server.BaseHTTPRequestHandler):
    """Serves the heartbeat and ledger endpoints the `--list` path reads."""

    heartbeat = []
    ledger = []

    def do_GET(self):
        if self.path == "/api/1.0/session-heartbeat":
            body = json.dumps(Store.heartbeat).encode("utf-8")
        elif self.path == "/api/1.0/session-ledger":
            body = json.dumps(Store.ledger).encode("utf-8")
        else:
            self.send_response(404)
            self.end_headers()
            return
        self.send_response(200)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *_args):
        pass


def capture(name, argv, url, home):
    proc = subprocess.run(
        [sys.executable, SCRIPT, *argv],
        capture_output=True,
        text=True,
        env=dict(
            os.environ,
            WRAPPER_LIVENESS_ORACLE_URL=url,
            PYTHONHASHSEED="0",
            # Keep the store fallback away from the operator's real state dir.
            HOME=home,
            ATTENTION_STORE_URL="http://127.0.0.1:9",
        ),
    )
    return {
        "name": name,
        "args": argv,
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
    }


def capture_list(name, flags, heartbeat, ledger, registry, url, home):
    argv = list(flags)
    registry_dir = None
    if registry is not None:
        registry_dir = os.path.join(home, "sessions-" + name)
        os.makedirs(registry_dir, exist_ok=True)
        for index, record in enumerate(registry):
            path = os.path.join(registry_dir, "entry-%d.json" % index)
            with open(path, "w", encoding="utf-8") as fh:
                json.dump(record, fh)
        argv += ["--dir", registry_dir]
    argv += ["--endpoint", url]
    Store.heartbeat = heartbeat
    Store.ledger = ledger
    proc = subprocess.run(
        [sys.executable, SCRIPT, *argv],
        capture_output=True,
        text=True,
        env=dict(
            os.environ,
            PYTHONHASHSEED="0",
            # Keep the identity registry default and the start cache out of the real home.
            HOME=home,
            SUPERVISOR_SESSIONS_DIR="",
            SESSIONS_DIR="",
            SUPERVISOR_START_CACHE=os.path.join(home, "starts.json"),
            ATTENTION_STORE_URL="http://127.0.0.1:9",
        ),
    )
    return {
        "name": name,
        "args": list(flags),
        "heartbeat": heartbeat,
        "ledger": ledger,
        "registry": registry,
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
    }


def main():
    server = http.server.HTTPServer(("127.0.0.1", 0), Oracle)
    url = "http://127.0.0.1:%d/api/1.0/liveness/oracle" % server.server_port
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory() as home:
            fixtures = [capture(name, argv, url, home) for name, argv in CASES]
    finally:
        server.shutdown()
        server.server_close()

    out = os.path.join(HERE, "fixtures.json")
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for case in fixtures:
        print("%-28s exit=%d stdout=%d bytes" % (case["name"], case["exit"], len(case["stdout"])))

    store = http.server.HTTPServer(("127.0.0.1", 0), Store)
    store_url = "http://127.0.0.1:%d" % store.server_port
    thread = threading.Thread(target=store.serve_forever, daemon=True)
    thread.start()
    try:
        with tempfile.TemporaryDirectory() as home:
            list_fixtures = [
                capture_list(name, flags, heartbeat, ledger, registry, store_url, home)
                for name, flags, heartbeat, ledger, registry in LIST_CASES
            ]
    finally:
        store.shutdown()
        store.server_close()

    list_out = os.path.join(HERE, "list-fixtures.json")
    with open(list_out, "w", encoding="utf-8") as fh:
        json.dump(list_fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for case in list_fixtures:
        print(
            "%-28s exit=%d stdout=%d bytes"
            % (case["name"], case["exit"], len(case["stdout"]))
        )
    return 0


if __name__ == "__main__":
    sys.exit(main())
