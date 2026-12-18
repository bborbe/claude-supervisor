#!/usr/bin/env python3
"""Capture the parity fixture for `cause-resolve` from the PYTHON, before deletion.

`cause-resolve` reads exactly two inputs — the target session's own `events.jsonl` and a
state ledger — so `--sessions-root` and `--ledger` pin every case. The cases are the
Python test's own, plus the shapes it does not cover: an absent events file, an empty one,
a non-JSON line, a `message` that is a plain string, the short/full session-id match in
both directions, and a ledger with no matching record.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch20.py

Writes testdata/cmdhelpers/cause_resolve.json. The fixture is the oracle and is never
regenerated from the Go.
"""

import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "cause-resolve.py"
FIXTURES = REPO / "scripts" / "tests" / "fixtures" / "cause-resolve"
OUT = REPO / "testdata" / "cmdhelpers" / "cause_resolve.json"

TARGET = "aaaaaaaa-1111-2222-3333-444444444444"
SIBLING = "bbbbbbbb-1111-2222-3333-444444444444"


def run(root, argv):
    proc = subprocess.run(
        [sys.executable, str(SCRIPT)] + argv,
        capture_output=True,
        text=True,
        check=False,
        cwd=str(REPO),
    )
    return {
        "stdout": proc.stdout.replace(str(root), "<ROOT>"),
        "stderr": proc.stderr.replace(str(root), "<ROOT>"),
        "exit": proc.returncode,
    }


def install(root, sid, fixture):
    target = root / "sessions" / sid
    target.mkdir(parents=True, exist_ok=True)
    shutil.copyfile(FIXTURES / fixture, target / "events.jsonl")


def case(name, setup, argv):
    root = pathlib.Path(tempfile.mkdtemp(prefix="cause-resolve-"))
    try:
        ledger = root / "ledger.jsonl"
        shutil.copyfile(FIXTURES / "ledger.jsonl", ledger)
        setup(root)
        full = argv(root)
        record = {"name": name, "argv": [a.replace(str(root), "<ROOT>") for a in full]}
        record.update(run(root, full))
        # The whole tree, so the Go replay rebuilds exactly what the Python read rather
        # than re-deriving each case's setup from its name.
        files = {}
        for path in sorted(root.rglob("*")):
            if path.is_file():
                files[str(path.relative_to(root))] = path.read_text(encoding="utf-8")
        record["files"] = files
        return record
    finally:
        shutil.rmtree(root, True)


def base_args(root, sid=TARGET, json_out=True, ledger=True):
    args = ["--session", sid, "--sessions-root", str(root / "sessions")]
    if ledger:
        args += ["--ledger", str(root / "ledger.jsonl")]
    if json_out:
        args.append("--json")
    return args


def write_events(root, sid, lines):
    target = root / "sessions" / sid
    target.mkdir(parents=True, exist_ok=True)
    (target / "events.jsonl").write_text("\n".join(lines) + "\n", encoding="utf-8")


def main():
    cases = []

    def one(name, setup, argv):
        cases.append(case(name, setup, argv))

    # The Python test's five verdict cases, JSON and text.
    for fixture, label in [
        ("01-own-log-asserts.jsonl", "own log asserts"),
        ("02-target-silent.jsonl", "sibling log is never borrowed"),
        ("03-names-but-does-not-assert.jsonl", "names but does not assert"),
        ("04-refusal-outcome.jsonl", "refusal outcome is not a cause"),
        ("05-nested-block.jsonl", "nested content block"),
    ]:
        def setup(root, fixture=fixture):
            install(root, TARGET, fixture)
            if fixture == "02-target-silent.jsonl":
                install(root, SIBLING, "02-sibling-asserts-target.jsonl")

        one(label + " (json)", setup, lambda root: base_args(root))
        one(label + " (text)", setup, lambda root: base_args(root, json_out=False))

    # Absent session directory.
    one("absent session directory (json)", lambda root: None, lambda root: base_args(root))
    one("absent session directory (text)", lambda root: None, lambda root: base_args(root, json_out=False))

    # Session directory present, events.jsonl absent.
    def dir_only(root):
        (root / "sessions" / TARGET).mkdir(parents=True, exist_ok=True)

    one("session directory without an events file (json)", dir_only, lambda root: base_args(root))

    # Empty events file.
    def empty_events(root):
        write_events(root, TARGET, [])

    one("empty events file (json)", empty_events, lambda root: base_args(root))

    # A non-JSON line is still scanned.
    def non_json(root):
        write_events(
            root,
            TARGET,
            [
                "not json at all",
                '{"message": "idle-reaper-tick session=%s verb=reap outcome=closed"}' % TARGET,
            ],
        )

    one("a non-JSON line does not stop the scan (json)", non_json, lambda root: base_args(root))

    # A message that is a plain string.
    def plain_message(root):
        write_events(
            root,
            TARGET,
            ['{"message": "job=idle-reaper action=closed sid=%s idle=15m"}' % TARGET],
        )

    one("a plain string message is scanned (json)", plain_message, lambda root: base_args(root))

    # Short id in the log, full id from the caller.
    def short_id_log(root):
        short = TARGET[:8]
        write_events(
            root,
            TARGET,
            ['{"message": "job=idle-reaper action=closed sid=%s idle=15m"}' % short],
        )

    one("a short id in the log matches the full id (json)", short_id_log, lambda root: base_args(root))

    # Full id in the log, short id from the caller. The session directory is named by the
    # caller's short id (the resolver joins sessions_root / sid), so this is the only shape
    # that exercises `_sid_matches(candidate=full, target=short)`.
    def full_id_log(root):
        write_events(
            root,
            TARGET[:8],
            ['{"message": "job=idle-reaper action=closed sid=%s idle=15m"}' % TARGET],
        )

    one(
        "a short id from the caller matches the full id in the log (json)",
        full_id_log,
        lambda root: base_args(root, sid=TARGET[:8]),
    )

    # Ledger with no matching record.
    def foreign_ledger(root):
        (root / "ledger.jsonl").write_text(
            '{"kind": "transition", "sid": "%s", "state": "closed", "reason": "absent-from-sources", "recorded_at": "2026-12-10T00:00:00Z"}\n'
            % SIBLING,
            encoding="utf-8",
        )
        install(root, TARGET, "02-target-silent.jsonl")

    one("a ledger without a matching record (json)", foreign_ledger, lambda root: base_args(root))

    # Ledger file absent.
    def missing_ledger(root):
        install(root, TARGET, "02-target-silent.jsonl")

    one(
        "an absent ledger file (json)",
        missing_ledger,
        lambda root: [
            "--session",
            TARGET,
            "--sessions-root",
            str(root / "sessions"),
            "--ledger",
            str(root / "nope.jsonl"),
            "--json",
        ],
    )

    # A drain line alongside a real assertion: the assertion wins.
    def both(root):
        write_events(
            root,
            TARGET,
            [
                '{"message": "drain: session %s at turn boundary (state idle)"}' % TARGET,
                '{"message": "job=idle-reaper action=closed sid=%s idle=15m"}' % TARGET,
            ],
        )

    one("an assertion outranks a drain line (json)", both, lambda root: base_args(root))

    # Missing --session is an argparse refusal.
    one("missing --session (usage)", lambda root: None, lambda root: ["--sessions-root", str(root / "sessions")])

    # An unknown flag is refused.
    one(
        "an unknown flag (usage)",
        lambda root: None,
        lambda root: ["--session", TARGET, "--sessions-rooot", str(root / "sessions")],
    )

    OUT.write_text(json.dumps(cases, indent=2) + "\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
