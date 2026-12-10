#!/usr/bin/env python3
"""Capture parity fixtures for `check-spawn-ledger.py` (the sixth helper batch).

    python3 -I testdata/cmdhelpers/capture_batch6.py <repo-root> <out-dir>

The ledger is read over HTTP, so each case serves a fixed payload from a local server
and records the endpoint as `<ENDPOINT>`, which the Go test substitutes with its own
test server. The `unreadable_dead` case records a port nothing listens on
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

#: A fixed "now" so the window assertions never depend on the wall clock.
NOW = "2026-09-25T12:00:00Z"

#: Distinctive, because one case asserts the offending row is NAMED on stdout.
SID = "aaaaaaaa-1111-4111-8111-aaaaaaaaaaaa"
SID_TWO = "bbbbbbbb-2222-4222-8222-bbbbbbbbbbbb"


def load_endpoint_fixture(scripts):
    path = os.path.join(scripts, "tests", "endpoint_fixture.py")
    spec = importlib.util.spec_from_file_location("endpoint_fixture", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def at(hours_ago):
    import datetime

    return (
        datetime.datetime.fromisoformat(NOW.replace("Z", "+00:00"))
        - datetime.timedelta(hours=hours_ago)
    ).isoformat()


def normalise_timing(text):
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
    row = fixture.ledger_row

    def absent_role(**fields):
        value = row(SID, **fields)
        del value["role"]
        return value

    scenarios = [
        ("decided_new_worker", [row(SID, role="human", mode="interactive",
                                    mode_source="argument", resumed_from=None,
                                    spawned_at=at(1))], 200, False),
        ("config_sourced_new_worker", [row(SID, mode="interactive", mode_source="config",
                                           resumed_from=None, spawned_at=at(1))], 200, False),
        ("resume_row", [row(SID, mode="headless", mode_source="config",
                            resumed_from="deadbeef", spawned_at=at(1))], 200, False),
        ("out_of_window_config_row", [row(SID, mode="interactive", mode_source="config",
                                          resumed_from=None, spawned_at=at(72))], 200, False),
        ("missing_mode_source", [row(SID, role="human", mode="interactive",
                                     resumed_from=None, spawned_at=at(1))], 200, False),
        ("undated_record", [row(SID, mode="interactive", mode_source="config",
                                resumed_from=None, spawned_at=None)], 200, False),
        ("non_object_row", [None, row(SID, role="human", mode="interactive",
                                      mode_source="argument", resumed_from=None,
                                      spawned_at=at(1))], 200, False),
        ("unreadable_dead", [], 200, True),
        ("agent_row_interactive", [row(SID, role="agent", mode="interactive",
                                       mode_source="argument", resumed_from=None,
                                       spawned_at=at(1))], 200, False),
        ("human_row_interactive", [row(SID, role="human", mode="interactive",
                                       mode_source="argument", resumed_from=None,
                                       spawned_at=at(1))], 200, False),
        ("agent_row_headless", [row(SID, role="agent", mode="headless",
                                    mode_source="argument", resumed_from=None,
                                    spawned_at=at(1))], 200, False),
        ("role_absent", [absent_role(mode="interactive", mode_source="argument",
                                     resumed_from=None, spawned_at=at(1))], 200, False),
        ("blank_role", [row(SID, role="", mode="interactive", mode_source="argument",
                            resumed_from=None, spawned_at=at(1))], 200, False),
        ("resumed_agent_interactive", [row(SID, role="agent", mode="interactive",
                                           mode_source="argument", resumed_from="deadbeef",
                                           spawned_at=at(1))], 200, False),
        ("both_classes", [row(SID, role="agent", mode="interactive", mode_source="config",
                              resumed_from=None, spawned_at=at(1))], 200, False),
        ("two_offenders_sorted", [
            row(SID_TWO, mode="interactive", mode_source="config", resumed_from=None,
                spawned_at=at(2)),
            row(SID, mode="interactive", mode_source="config", resumed_from=None,
                spawned_at=at(1)),
        ], 200, False),
    ]

    cases = []
    for name, rows, status, dead in scenarios:
        if dead:
            endpoint = fixture.dead_url()
            cases.append({"name": name, "ledger": rows, "status": status, "dead": True,
                          "run": run(script, ["--now", NOW], endpoint)})
            continue
        server = fixture.FixtureEndpoint(ledger_rows=rows, ledger_status=status)
        try:
            cases.append({"name": name, "ledger": rows, "status": status,
                          "run": run(script, ["--now", NOW], server.url)})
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
    cases = capture(fixture, os.path.join(scripts, "check-spawn-ledger.py"))
    with open(os.path.join(outdir, "check_spawn_ledger.json"), "w", encoding="utf-8") as handle:
        # Compact on purpose: the fixture is data, and the repo's PR cut counts lines.
        json.dump(cases, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
