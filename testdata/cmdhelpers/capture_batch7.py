#!/usr/bin/env python3
"""Capture parity fixtures for `worker-sessions.py` (the seventh helper batch).

    python3 -I testdata/cmdhelpers/capture_batch7.py <repo-root> <out-dir>

Both inputs are HTTP: the spawn ledger and the session-heartbeat endpoint. Each
case serves a fixed payload from a local server and records the endpoint as
`<ENDPOINT>`, which the Go test substitutes with its own test server.

Two environment redirects make the capture deterministic, and both are
load-bearing rather than tidy:

  * `SUPERVISOR_SESSIONS_DIR` points the identity registry at an empty temp
    directory. The registry is a real liveness channel on a real host — left
    alone it would contribute whatever sessions happen to be running on the
    capturing machine, and the fixtures would differ per host.
  * `XDG_STATE_HOME` isolates the count cache. `--count` falls back to the last
    successful count when a store read fails, so an inherited cache would turn
    the two `unreadable_*` cases from exit 2 into a stale success.

The oracle is the Python, captured BEFORE any deletion; the Go tests are
asserted against this file and never regenerate it.
"""
import importlib.util
import json
import os
import re
import subprocess
import sys
import tempfile

#: Distinctive ids so a case can assert which row reached stdout.
W1 = "11111111-1111-4111-8111-111111111111"
W2 = "22222222-2222-4222-8222-222222222222"
W3 = "33333333-3333-4333-8333-333333333333"
W4 = "44444444-4444-4444-8444-444444444444"
W5 = "55555555-5555-4555-8555-555555555555"
MGR = "99999999-9999-4999-8999-999999999999"


def load_endpoint_fixture(scripts):
    path = os.path.join(scripts, "tests", "endpoint_fixture.py")
    spec = importlib.util.spec_from_file_location("endpoint_fixture", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def normalise(text, endpoint):
    """Strip the two non-deterministic values the readers put on stderr.

    A read failure line carries its own elapsed time (`after 14 ms`), and the
    UNKNOWN message repeats the endpoint URL. Both differ per run and per port,
    so neither can be asserted byte-for-byte by a Go test.
    """
    text = re.sub(r"after \d+ ms", "after <MS> ms", text)
    return text.replace(endpoint, "<ENDPOINT>")


def run(script, args, endpoint, sessions_dir, state_dir):
    env = {
        **os.environ,
        "ATTENTION_STORE_URL": endpoint,
        "SUPERVISOR_SESSIONS_DIR": sessions_dir,
        "XDG_STATE_HOME": state_dir,
    }
    proc = subprocess.run(
        [sys.executable, "-I", script] + args,
        capture_output=True,
        text=True,
        env=env,
    )
    return {
        "args": [arg.replace(endpoint, "<ENDPOINT>") for arg in args],
        "stdout": proc.stdout,
        "stderr": normalise(proc.stderr, endpoint),
        "exit": proc.returncode,
    }


def capture(fixture, script, sessions_dir):
    lrow = fixture.ledger_row
    hrow = fixture.row

    # (name, ledger_rows, ledger_status, heartbeat_rows, list_status, args)
    scenarios = [
        ("count_one_worker", [lrow(W1)], 200, [hrow(W1)], 200, ["--count"]),
        ("count_excludes_ledger_only", [lrow(W1)], 200, [], 200, ["--count"]),
        ("count_excludes_ghost_row", [lrow(W1)], 200, [hrow(W1, state="")], 200, ["--count"]),
        ("count_excludes_manager", [lrow(MGR, role="manager")], 200, [hrow(MGR)], 200,
         ["--count"]),
        ("count_role_absent_is_worker", [lrow(W1, role=None)], 200, [hrow(W1)], 200,
         ["--count"]),
        ("count_resumed_worker", [lrow(W1, resumed_from="deadbeef")], 200, [hrow(W1)], 200,
         ["--count"]),
        ("count_two_workers", [lrow(W1), lrow(W2)], 200, [hrow(W1), hrow(W2)], 200,
         ["--count"]),
        ("list_sorted_by_label", [lrow(W1, label="zulu"), lrow(W2, label="alpha")], 200,
         [hrow(W1), hrow(W2)], 200, ["--list"]),
        ("list_empty_fleet", [], 200, [], 200, ["--list"]),
        ("list_uses_heartbeat_source", [lrow(W1)], 200, [hrow(W1, source="cluster")], 200,
         ["--list"]),
        ("populations_split", [
            lrow(W1, mode="interactive"),
            lrow(W2, mode="headless"),
            lrow(W3, mode="cluster"),
            lrow(W4, mode="a2a"),
            lrow(MGR, role="manager"),
        ], 200, [hrow(W1), hrow(W2), hrow(W3), hrow(W4), hrow(MGR)], 200, ["--populations"]),
        ("populations_unknown_mode_is_interactive", [lrow(W1, mode="")], 200, [hrow(W1)],
         200, ["--populations"]),
        ("unreadable_ledger", [], 500, [], 200, ["--count"]),
        ("unreadable_heartbeat", [lrow(W1)], 200, [], 500, ["--count"]),
        ("ignored_flags_warn", [lrow(W1)], 200, [hrow(W1)], 200,
         ["--count", "--ledger-dir", "/tmp/ignored-ledger",
          "--dir", "/tmp/ignored-registry", "--heartbeat-dir", "/tmp/ignored-heartbeat"]),
    ]

    cases = []
    for name, ledger_rows, ledger_status, heartbeat_rows, list_status, args in scenarios:
        server = fixture.FixtureEndpoint(
            rows=heartbeat_rows, list_status=list_status,
            ledger_rows=ledger_rows, ledger_status=ledger_status,
        )
        try:
            # A FRESH state dir per case: `--count` falls back to the last
            # successful count when a read fails, so a dir shared across cases
            # would let an earlier success turn the two `unreadable_*` cases
            # from exit 2 into a stale success.
            with tempfile.TemporaryDirectory() as state_dir:
                cases.append({
                    "name": name,
                    "ledger": ledger_rows,
                    "ledger_status": ledger_status,
                    "heartbeat": heartbeat_rows,
                    "list_status": list_status,
                    "run": run(script, args, server.url, sessions_dir, state_dir),
                })
        finally:
            server.server.shutdown()
    return cases


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    root, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    scripts = os.path.join(root, "scripts")
    fixture = load_endpoint_fixture(scripts)
    with tempfile.TemporaryDirectory() as sessions_dir:
        cases = capture(fixture, os.path.join(scripts, "worker-sessions.py"),
                        sessions_dir)
    with open(os.path.join(outdir, "worker_sessions.json"), "w", encoding="utf-8") as handle:
        # Compact on purpose: the fixture is data, and the repo's PR cut counts lines.
        json.dump(cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
