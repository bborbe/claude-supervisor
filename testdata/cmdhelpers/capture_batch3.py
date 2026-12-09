#!/usr/bin/env python3
"""Capture parity fixtures for `opened-recently.py` (the third command-helper batch).

    python3 -I testdata/cmdhelpers/capture_batch3.py <repo-root> <out-dir>

The ledger is read over HTTP, so each case serves a fixed payload from a local
server and records the endpoint as `<ENDPOINT>`, which the Go test substitutes with
its own test server. The `unreadable_dead` case records a port nothing listens on
(`"dead": true`) so the Go test can substitute a closed listener of its own.

The oracle is the Python, captured BEFORE any deletion; the Go tests are asserted
against this file and never regenerate it.
"""
import importlib.util
import json
import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))

#: A fixed "now", so the window assertions never depend on the wall clock.
NOW = "2026-11-07T12:00:00Z"

#: Distinctive, because one case asserts the row's id is NAMED on stdout.
SID = "cccccccc-3333-4333-8333-cccccccccccc"
SID_NEWER = "eeeeeeee-5555-4555-8555-eeeeeeeeeeee"


def load_endpoint_fixture(scripts):
    """Load `scripts/tests/endpoint_fixture.py` by path — it is not a package."""
    path = os.path.join(scripts, "tests", "endpoint_fixture.py")
    spec = importlib.util.spec_from_file_location("endpoint_fixture", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def at(minutes_ago):
    import datetime

    return (
        datetime.datetime.fromisoformat(NOW.replace("Z", "+00:00"))
        - datetime.timedelta(minutes=minutes_ago)
    ).isoformat()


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


def capture(fixture, script):
    cases = []
    scenarios = [
        # name, ledger rows, ledger status, extra args, dead
        ("opened_inside_window",
         [fixture.ledger_row(SID, label="a task", spawned_at=at(10))], 200, [], False),
        ("outside_window",
         [fixture.ledger_row(SID, label="a task", spawned_at=at(120))], 200, [], False),
        ("different_subject",
         [fixture.ledger_row(SID, label="another task", spawned_at=at(5))], 200, [], False),
        ("glyph_and_suffix",
         [fixture.ledger_row(SID, label="⚙ a task (2)", spawned_at=at(5))], 200, [], False),
        ("resume_row",
         [fixture.ledger_row(SID, label="a task", spawned_at=at(5),
                             resumed_from="dddddddd-4444-4444-8444-dddddddddddd")],
         200, [], False),
        ("newest_wins",
         [fixture.ledger_row(SID, label="a task", spawned_at=at(50)),
          fixture.ledger_row(SID_NEWER, label="a task", spawned_at=at(5))],
         200, [], False),
        ("no_stamp",
         [{"session_id": SID, "label": "a task"}], 200, [], False),
        ("empty_ledger", [], 200, [], False),
        ("json", [fixture.ledger_row(SID, label="a task", spawned_at=at(10),
                                     mode="interactive", resumed_from="")],
         200, ["--json"], False),
        ("unreadable_404", {"error": "not found"}, 404, [], False),
        ("unreadable_dead", [], 200, [], True),
    ]
    for name, rows, status, extra, dead in scenarios:
        if dead:
            endpoint = fixture.dead_url()
            cases.append({"name": name, "ledger": rows, "status": status, "dead": True,
                          "run": run(script, ["--subject", "a task", "--now", NOW] + extra,
                                     endpoint)})
            continue
        server = fixture.FixtureEndpoint(ledger_rows=rows, ledger_status=status)
        try:
            endpoint = server.url
            cases.append({"name": name, "ledger": rows, "status": status,
                          "run": run(script, ["--subject", "a task", "--now", NOW] + extra,
                                     endpoint)})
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
    cases = capture(fixture, os.path.join(scripts, "opened-recently.py"))
    with open(os.path.join(outdir, "opened_recently.json"), "w", encoding="utf-8") as handle:
        json.dump(cases, handle, indent=2, sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
