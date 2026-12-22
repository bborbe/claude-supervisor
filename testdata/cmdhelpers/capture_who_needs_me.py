#!/usr/bin/env python3
"""Capture the parity fixture for `who-needs-me --jump` from the PYTHON.

Runs the real `scripts/who-needs-me.py` against a local HTTP server standing in
for the claude-wrapper pane-activate route
(`POST /api/1.0/panes/<pane>/activate`), with `CLAUDE_WRAPPER_BIN` pointing at a
shim that prints nothing (so `ca-bundle` resolves no CA file and the interpreter's
default TLS context is kept).

The only live-caller argument form is `--jump <PANE>` (flag inventory recorded in
the task's `# Results`); the other six argparse flags have no live caller and are
dropped from the Go port, so they are not captured.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_who_needs_me.py

Writes testdata/cmdhelpers/who_needs_me.json. Never regenerated from the Go.
"""
import json
import os
import pathlib
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parent.parent
SCRIPT = ROOT / "scripts" / "who-needs-me.py"
OUT = HERE / "who_needs_me.json"

CLAUDE_WRAPPER_SHIM = """#!/bin/sh
# `ca-bundle` prints nothing, so the script keeps its default TLS context.
exit 1
"""


class ActivateServer:
    """Serves one captured response for POST /api/1.0/panes/<pane>/activate."""

    def __init__(self, status, body):
        self.status = status
        self.body = body.encode("utf-8")
        self.requests = []
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_POST(self):
                length = int(self.headers.get("Content-Length") or 0)
                payload = self.rfile.read(length) if length else b""
                outer.requests.append({
                    "method": "POST",
                    "path": self.path,
                    "body": payload.decode("utf-8", "replace"),
                })
                self.send_response(outer.status)
                self.send_header("Content-Type", "text/plain")
                self.send_header("Content-Length", str(len(outer.body)))
                self.end_headers()
                self.wfile.write(outer.body)

            def log_message(self, *args):
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    @property
    def url(self):
        return f"http://127.0.0.1:{self.server.server_port}"

    def close(self):
        self.server.shutdown()
        self.server.server_close()


def run_case(name, argv, store=None, held_out=False):
    with tempfile.TemporaryDirectory(prefix="wnm-capture-") as tmp:
        root = pathlib.Path(tmp).resolve()
        (root / "bin").mkdir()
        shim = root / "bin" / "claude-wrapper"
        shim.write_text(CLAUDE_WRAPPER_SHIM, encoding="utf-8")
        os.chmod(shim, 0o755)

        server = None
        if store is not None:
            server = ActivateServer(store["status"], store["body"])
            url = server.url
        else:
            url = "http://127.0.0.1:1"
        try:
            env = {
                "HOME": str(root / "home"),
                "PATH": str(root / "bin") + ":/usr/bin:/bin",
                "TZ": "UTC",
                "LC_ALL": "C.UTF-8",
                "PYTHONIOENCODING": "utf-8",
                "CLAUDE_WRAPPER_BIN": str(shim),
                "SUPERVISOR_WRAPPER_URL": url,
            }
            proc = subprocess.run(
                [sys.executable, str(SCRIPT)] + argv,
                capture_output=True,
                text=True,
                check=False,
                cwd=str(root),
                env=env,
                timeout=60,
            )
        finally:
            if server is not None:
                server.close()

        def scrub(text):
            text = text.replace(str(root), "<ROOT>")
            text = text.replace(url, "<STORE>")
            text = text.replace("who-needs-me.py", "who-needs-me")
            return text

        fixture_env = {
            "HOME": "<ROOT>/home",
            "PATH": "<ROOT>/bin:/usr/bin:/bin",
            "TZ": "UTC",
            "LC_ALL": "C.UTF-8",
            "PYTHONIOENCODING": "utf-8",
            "CLAUDE_WRAPPER_BIN": "<ROOT>/bin/claude-wrapper",
            "SUPERVISOR_WRAPPER_URL": "<STORE>" if store is not None else url,
        }
        case = {
            "name": name,
            "argv": argv,
            "env": fixture_env,
            "stdout": scrub(proc.stdout),
            "stderr": scrub(proc.stderr),
            "exit": proc.returncode,
            "held_out": held_out,
        }
        if store is not None:
            case["store"] = store
            case["requests"] = server.requests
        return case


# (name, argv, store response or None for an unreachable wrapper, held_out)
CASES = [
    # live-caller form: `--jump <PANE>` -> POST /api/1.0/panes/<pane>/activate
    ("jump-ok", ["--jump", "5"], {"status": 200, "body": ""}, False),
    ("jump-ok-with-body", ["--jump", "12"], {"status": 200, "body": '{"ok":true}\n'}, False),
    ("jump-not-found", ["--jump", "9"], {"status": 404, "body": "pane 9 not found\n"}, False),
    ("jump-server-error", ["--jump", "7"], {"status": 500, "body": "  mux down \n"}, True),
    ("jump-non-numeric", ["--jump", "abc"], {"status": 404, "body": "invalid pane id\n"}, False),
    ("jump-unreachable", ["--jump", "5"], None, False),
    # argparse surface of the one retained flag
    ("usage-missing-value", ["--jump"], None, False),
    ("usage-unknown", ["--unknown"], None, False),
]


def main():
    cases = [run_case(name, argv, store, held_out) for name, argv, store, held_out in CASES]
    fixture = {
        "script": "scripts/who-needs-me.py",
        "script_blob": "2fe50491e44afccf46d684c200615ce942b5b6ed",
        "source_revision": "d4a236884",
        "reference_revisions": ["bda4163ae", "694d790d1"],
        "cases": cases,
    }
    OUT.write_text(json.dumps(fixture, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(f"wrote {len(cases)} cases to {OUT.relative_to(ROOT)}")


if __name__ == "__main__":
    main()
