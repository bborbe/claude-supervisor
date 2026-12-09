#!/usr/bin/env python3
"""Capture parity fixtures for the second batch of command helpers.

    python3 -I testdata/cmdhelpers/capture_batch2.py <scripts-dir> <out-dir>

Covers `spawn-ledger.py` and `own-park-check.py`. The ledger is read over HTTP, so
each case serves a fixed payload from a local server and records the endpoint as
`<ENDPOINT>`, which the Go test substitutes with its own test server.

The oracle is the Python, captured BEFORE any deletion; the Go tests are asserted
against these files and never regenerate them.
"""
import http.server
import json
import os
import re
import subprocess
import sys
import threading


def serve(payload, status=200):
    """Serve one fixed body at every path; returns (server, base_url)."""
    body = payload if isinstance(payload, bytes) else json.dumps(payload).encode("utf-8")

    class Handler(http.server.BaseHTTPRequestHandler):
        def do_GET(self):
            self.send_response(status)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *args):
            pass

    server = http.server.HTTPServer(("127.0.0.1", 0), Handler)
    threading.Thread(target=server.serve_forever, daemon=True).start()
    return server, "http://127.0.0.1:%d" % server.server_address[1]


def normalise_timing(text):
    """The read's elapsed milliseconds vary; pin their shape, not their value."""
    return re.sub(r"after \d+ ms", "after <MS> ms", text)


def run(script, args, endpoint):
    proc = subprocess.run(
        [sys.executable, "-I", script] + args,
        capture_output=True,
        text=True,
        env={**os.environ, "ATTENTION_STORE_URL": endpoint},
    )
    return {
        "args": [arg.replace(endpoint, "<ENDPOINT>") for arg in args],
        "stdout": proc.stdout,
        "stderr": normalise_timing(proc.stderr),
        "exit": proc.returncode,
    }


LEDGER = [
    {"session_id": "sess-own-1", "label": "Own Worker", "spawner_session_id": "self-1",
     "role": "agent", "resumed_from": "", "spawned_at": "2026-12-08T10:00:00Z"},
    {"session_id": "sess-other-2", "label": "Other Worker", "spawner_session_id": "other-9",
     "role": "agent", "resumed_from": ""},
    {"session_id": "sess-legacy-3", "label": "Legacy Row", "parent_session": "self-1"},
    {"session_id": "sess-orphan-4", "label": "No Spawner"},
    {"session_id": "", "label": "No Id"},
    "not-a-row",
]


def capture_spawn_ledger(script):
    cases = []
    for name, payload, status in [
        ("ok", LEDGER, 200),
        ("empty", [], 200),
        ("not_found", {"error": "not found"}, 404),
        ("not_array", {"rows": LEDGER}, 200),
    ]:
        server, endpoint = serve(payload, status)
        try:
            cases.append({"name": name, "ledger": payload, "status": status,
                          "run": run(script, ["--json"], endpoint)})
        finally:
            server.shutdown()
    return cases


def capture_own_park_check(script):
    cases = []
    scenarios = [
        ("own_and_others", LEDGER, 200,
         ["--self", "self-1", "--session", "sess-own-1", "--session", "sess-other-2",
          "--session", "sess-legacy-3", "--session", "sess-orphan-4", "--session", "missing"]),
        ("no_self", LEDGER, 200, ["--self", "", "--session", "sess-own-1"]),
        ("unreadable", {"error": "not found"}, 404, ["--self", "self-1", "--session", "sess-own-1"]),
        ("empty_store", [], 200, ["--self", "self-1", "--session", "sess-own-1"]),
    ]
    for name, payload, status, args in scenarios:
        server, endpoint = serve(payload, status)
        try:
            cases.append({"name": name, "ledger": payload, "status": status,
                          "run": run(script, args, endpoint)})
        finally:
            server.shutdown()
    return cases


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    scripts, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    os.makedirs(outdir, exist_ok=True)
    fixtures = {
        "spawn_ledger.json": capture_spawn_ledger(os.path.join(scripts, "spawn-ledger.py")),
        "own_park_check.json": capture_own_park_check(os.path.join(scripts, "own-park-check.py")),
    }
    for name, payload in fixtures.items():
        with open(os.path.join(outdir, name), "w", encoding="utf-8") as handle:
            json.dump(payload, handle, indent=2, sort_keys=True)
            handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
