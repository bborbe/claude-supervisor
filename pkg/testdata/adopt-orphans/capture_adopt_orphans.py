#!/usr/bin/env python3
"""Capture the `scripts/adopt-orphans.py` helper parity fixture from the Python.

Run from the repo root, with `scripts/adopt-orphans.py` still present:

    python3 pkg/testdata/adopt-orphans/capture_adopt_orphans.py

Writes two files beside this script:

  * `golden.jsonl` — one JSON object per line, the fixture table the Go parity
    test replays: the helper (`fn`), its input, and the Python's own answer.
  * `held_out.json` — a JSON array of cases captured the same way, kept out of
    the golden table so a fixture-keyed stub that replays recorded outputs
    cannot pass.

The helpers captured are the three `pkg/adopt_tick.go` ports:
`stranded_workers`, `already_owned` and `resolve_adopter`. The values are the
Python's own answers — the Go test replays every row against them.

`resolve_adopter` reads its subjects from `<subjects_dir>/<sid>.json`, so each
case carries a `subjects` map the capture writes into a temp directory and the
Go test supplies through the `subjectOf` callback.

Source: scripts/adopt-orphans.py at the commit recorded in README.md.
"""
import importlib.util
import json
import os
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "adopt-orphans.py")

spec = importlib.util.spec_from_file_location("adopt_orphans", SCRIPT)
ao = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ao)


def ledger_of(rows):
    """The fixture's row list as the Python ledger dict, preserving order."""
    return {row["session_id"]: row for row in rows}


def call_stranded_workers(input_row):
    ledger = ledger_of(input_row["ledger"])
    live = set(input_row["live"])
    return ao.stranded_workers(ledger, live)


def call_already_owned(input_row):
    return ao.already_owned(
        input_row["worker"], input_row["claims"], set(input_row["live"]))


def call_resolve_adopter(input_row):
    with tempfile.TemporaryDirectory(prefix="adopt-orphans-parity-") as subjects_dir:
        for session_id, subject in input_row["subjects"].items():
            with open(os.path.join(subjects_dir, session_id + ".json"), "w",
                      encoding="utf-8") as handle:
                json.dump({"subject": subject}, handle)
        adopter, how = ao.resolve_adopter(
            input_row["exited"],
            set(input_row["live"]),
            input_row["self_id"],
            subjects_dir,
        )
    return [adopter, how]


CALLERS = {
    "stranded_workers": call_stranded_workers,
    "already_owned": call_already_owned,
    "resolve_adopter": call_resolve_adopter,
}


def row(name, fn, input_row):
    got = CALLERS[fn](input_row)
    return {"name": name, "fn": fn, "input": input_row, "got": got}


#: The recorded fixture table.
GOLDEN = [
    # --- stranded_workers ---------------------------------------------------
    row("stranded_workers:live-worker-under-exited-manager", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "w1", "spawner_session_id": "m1"},
        ],
        "live": ["w1"],
    }),
    row("stranded_workers:worker-under-live-manager", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "w1", "spawner_session_id": "m1"},
        ],
        "live": ["w1", "m1"],
    }),
    row("stranded_workers:spawner-absent-from-ledger", "stranded_workers", {
        "ledger": [
            {"session_id": "w1", "spawner_session_id": "ghost"},
        ],
        "live": ["w1"],
    }),
    row("stranded_workers:spawner-is-worker-without-role", "stranded_workers", {
        "ledger": [
            {"session_id": "p1"},
            {"session_id": "w1", "spawner_session_id": "p1"},
        ],
        "live": ["w1"],
    }),
    row("stranded_workers:duplicate-session-id-last-record-wins", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "w1", "spawner_session_id": "m1"},
            {"session_id": "w1", "spawner_session_id": "m1"},
        ],
        "live": ["w1"],
    }),
    row("stranded_workers:duplicate-manager-last-record-wins", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "m1"},
            {"session_id": "w1", "spawner_session_id": "m1"},
        ],
        "live": ["w1"],
    }),
    row("stranded_workers:dead-worker", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "w1", "spawner_session_id": "m1"},
        ],
        "live": [],
    }),
    row("stranded_workers:worker-with-no-spawner", "stranded_workers", {
        "ledger": [
            {"session_id": "w1"},
        ],
        "live": ["w1"],
    }),
    row("stranded_workers:legacy-parent-session-key", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "w1", "parent_session": "m1"},
        ],
        "live": ["w1"],
    }),
    row("stranded_workers:workers-sorted", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "w2", "spawner_session_id": "m1"},
            {"session_id": "w1", "spawner_session_id": "m1"},
        ],
        "live": ["w1", "w2"],
    }),
    row("stranded_workers:manager-spawned-by-manager", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "m2", "role": "manager", "spawner_session_id": "m1"},
        ],
        "live": ["m2"],
    }),
    row("stranded_workers:two-managers-each-stranded", "stranded_workers", {
        "ledger": [
            {"session_id": "m1", "role": "manager"},
            {"session_id": "m2", "role": "manager"},
            {"session_id": "a1", "spawner_session_id": "m1"},
            {"session_id": "b1", "spawner_session_id": "m2"},
        ],
        "live": ["a1", "b1"],
    }),

    # --- already_owned ------------------------------------------------------
    row("already_owned:holder-live", "already_owned", {
        "worker": "w1", "claims": {"w1": "m1"}, "live": ["m1"],
    }),
    row("already_owned:holder-gone", "already_owned", {
        "worker": "w1", "claims": {"w1": "m1"}, "live": [],
    }),
    row("already_owned:unclaimed", "already_owned", {
        "worker": "w1", "claims": {}, "live": ["m1"],
    }),
    row("already_owned:empty-holder", "already_owned", {
        "worker": "w1", "claims": {"w1": ""}, "live": ["m1"],
    }),
    row("already_owned:claimed-by-other", "already_owned", {
        "worker": "w1", "claims": {"w2": "m1"}, "live": ["m1"],
    }),

    # --- resolve_adopter ----------------------------------------------------
    row("resolve_adopter:unique-successor", "resolve_adopter", {
        "exited": "m1", "live": ["m2"], "self_id": "self",
        "subjects": {"m1": "Subj A", "m2": "subj a"},
    }),
    row("resolve_adopter:ambiguous-successor", "resolve_adopter", {
        "exited": "m1", "live": ["m2", "m3"], "self_id": "self",
        "subjects": {"m1": "Subj A", "m2": "subj a", "m3": "SUBJ A"},
    }),
    row("resolve_adopter:no-successor", "resolve_adopter", {
        "exited": "m1", "live": ["m2"], "self_id": "self",
        "subjects": {"m1": "Subj A", "m2": "other"},
    }),
    row("resolve_adopter:no-subject-file", "resolve_adopter", {
        "exited": "m1", "live": ["m2"], "self_id": "self",
        "subjects": {},
    }),
    row("resolve_adopter:exited-itself-live-not-counted", "resolve_adopter", {
        "exited": "m1", "live": ["m1"], "self_id": "self",
        "subjects": {"m1": "Subj A"},
    }),
    row("resolve_adopter:subject-folded", "resolve_adopter", {
        "exited": "m1", "live": ["m2"], "self_id": "self",
        "subjects": {"m1": "  Manager   Layer ", "m2": "manager layer"},
    }),
]

#: Held-out cases — captured the same way, NOT in the golden table.
HELD_OUT = [
    row("held_out:stranded_workers:live-worker-under-exited-manager", "stranded_workers", {
        "ledger": [
            {"session_id": "mg", "role": "manager"},
            {"session_id": "wk", "spawner_session_id": "mg"},
        ],
        "live": ["wk"],
    }),
    row("held_out:stranded_workers:spawner-absent-from-ledger", "stranded_workers", {
        "ledger": [
            {"session_id": "wq", "spawner_session_id": "gone"},
        ],
        "live": ["wq"],
    }),
    row("held_out:stranded_workers:duplicate-session-id-last-record-wins", "stranded_workers", {
        "ledger": [
            {"session_id": "mg", "role": "manager"},
            {"session_id": "wk", "spawner_session_id": "mg"},
            {"session_id": "wk", "spawner_session_id": "mg"},
        ],
        "live": ["wk"],
    }),
    row("held_out:already_owned:holder-live", "already_owned", {
        "worker": "wq", "claims": {"wq": "mq"}, "live": ["mq"],
    }),
    row("held_out:resolve_adopter:unique-successor", "resolve_adopter", {
        "exited": "mq", "live": ["mr"], "self_id": "self",
        "subjects": {"mq": "Topic T", "mr": " topic  t"},
    }),
]


def main():
    golden_path = os.path.join(HERE, "golden.jsonl")
    held_out_path = os.path.join(HERE, "held_out.json")
    with open(golden_path, "w", encoding="utf-8") as handle:
        for entry in GOLDEN:
            handle.write(json.dumps(entry, sort_keys=True) + "\n")
    with open(held_out_path, "w", encoding="utf-8") as handle:
        json.dump(HELD_OUT, handle, indent=1, sort_keys=True)
        handle.write("\n")
    print("wrote %d golden rows to %s" % (len(GOLDEN), golden_path))
    print("wrote %d held-out rows to %s" % (len(HELD_OUT), held_out_path))


if __name__ == "__main__":
    main()
