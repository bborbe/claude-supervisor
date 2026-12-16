#!/usr/bin/env python3
"""Capture `liveness-oracle.py`'s verdict mapping into `fixtures.json`.

⚠️ **This script is a 227-line shim over a 1,822-line one.** It loads
`session-liveness.py`, replaces that module's `check()` with a call to the Go
oracle endpoint, and hands the rest of the CLI — `--list`, `--list --json`, the
`--endpoint` / `--dir` / `--heartbeat-dir` overrides — to the original `main()`.

So this capture pins the only behaviour the shim itself owns: mapping an oracle
row's `state` to the original's exit code, and the ambiguous / malformed
branches. Everything else is `session-liveness.py`'s contract, and capturing it
needs a fixture attention store — a separate harness, not this file.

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
    return 0


if __name__ == "__main__":
    sys.exit(main())
