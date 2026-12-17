#!/usr/bin/env python3
"""Capture the parity fixture for `under-target-state` from the PYTHON, before deletion.

No instrument is stubbed, and that is the difference from the previous batches: this
script is pure stdlib — a hash, a JSON file and a verdict — so every case is fully
determined by `--state-dir` (a temp dir) and `--now` (a fixed instant). There is nothing
to inject and therefore nothing the Go test has to fake.

Each case records the argv, the state directory's content BEFORE the run (as a JSON
object, or the literal "CORRUPT"), the `--now` value, and the run's three streams plus
exit code. The Go test rebuilds the directory and replays.

Usage: python3 testdata/cmdhelpers/capture_batch17.py > testdata/cmdhelpers/under_target_state.json
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "under-target-state.py")

NOW = "2026-12-13T10:00:00+01:00"
TOPIC = "manager-layer"


def state(rows, startability, item="item-1", posted_at=NOW):
    return {
        "card_item_id": item,
        "row_set": rows,
        "startability": startability,
        "posted_at": posted_at,
    }


def build_case(name, args, seed=None, corrupt=False, held_out=False):
    root = tempfile.mkdtemp(prefix="under-target-")
    if seed is not None:
        with open(os.path.join(root, TOPIC + ".json"), "w", encoding="utf-8") as handle:
            json.dump(seed, handle, indent=2, ensure_ascii=False)
            handle.write("\n")
    if corrupt:
        with open(os.path.join(root, TOPIC + ".json"), "w", encoding="utf-8") as handle:
            handle.write("not json at all")
    proc = subprocess.run(
        [sys.executable, SCRIPT] + args + ["--state-dir", root],
        capture_output=True, text=True,
    )
    after = None
    path = os.path.join(root, TOPIC + ".json")
    if os.path.exists(path):
        try:
            after = json.load(open(path, encoding="utf-8"))
        except ValueError:
            after = "CORRUPT"
    case = {
        "name": name,
        "args": args,
        "seed": seed,
        "corrupt": corrupt,
        "stdout": proc.stdout.replace(root, "<STATE>"),
        "stderr": proc.stderr.replace(root, "<STATE>"),
        "exit": proc.returncode,
        "state_after": after,
        "held_out": held_out,
    }
    shutil.rmtree(root, ignore_errors=True)
    return case


TWO = ["--row", "row-a", "--row", "row-b"]

CASES = [
    build_case("key sorts its members", ["key", "--topic", TOPIC,
                                         "--row", "row-b", "--row", "row-a"]),
    build_case("key refuses a non-slug topic", ["key", "--topic", "Manager Layer",
                                                "--row", "row-a"]),
    build_case("key refuses an empty row set", ["key", "--topic", TOPIC]),
    build_case("key refuses a repeated row", ["key", "--topic", TOPIC,
                                              "--row", "row-a", "--row", "row-a"]),
    build_case("write records the snapshot", ["write", "--topic", TOPIC,
                                              "--item-id", "item-1"] + TWO
               + ["--startable", "row-a", "--unstartable", "row-b", "--now", NOW]),
    build_case("write refuses a row with no startability",
               ["write", "--topic", TOPIC, "--item-id", "item-1"] + TWO
               + ["--startable", "row-a", "--now", NOW]),
    build_case("write refuses a startability outside the row set",
               ["write", "--topic", TOPIC, "--item-id", "item-1", "--row", "row-a",
                "--startable", "row-a", "--startable", "row-z", "--now", NOW]),
    build_case("write refuses a row classified twice",
               ["write", "--topic", TOPIC, "--item-id", "item-1", "--row", "row-a",
                "--startable", "row-a", "--unstartable", "row-a", "--now", NOW]),
    build_case("write refuses an empty item id",
               ["write", "--topic", TOPIC, "--item-id", "  ", "--row", "row-a",
                "--startable", "row-a", "--now", NOW]),
    build_case("read with no state exits 3", ["read", "--topic", TOPIC]),
    build_case("read renders the snapshot", ["read", "--topic", TOPIC],
               seed=state(["row-a", "row-b"], {"row-a": "startable", "row-b": "unstartable"})),
    build_case("read --json", ["read", "--topic", TOPIC, "--json"],
               seed=state(["row-a"], {"row-a": "startable"})),
    build_case("read renders an unrecorded bit as unrecorded", ["read", "--topic", TOPIC],
               seed={"card_item_id": "item-1", "row_set": ["row-a"], "posted_at": NOW}),
    build_case("clear removes the state", ["clear", "--topic", TOPIC],
               seed=state(["row-a"], {"row-a": "startable"})),
    build_case("compare with no state exits 3",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--startable", "row-a"]),
    build_case("compare re-posts on a new row",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--row", "row-c",
                "--startable", "row-a", "--startable", "row-c"],
               seed=state(["row-a", "row-b"], {"row-a": "startable", "row-b": "startable"})),
    build_case("compare re-posts on an unknown this tick",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--unknown", "row-a"],
               seed=state(["row-a"], {"row-a": "startable"})),
    build_case("compare re-posts on an unstartable this tick",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--unstartable", "row-a"],
               seed=state(["row-a"], {"row-a": "startable"})),
    build_case("compare re-posts on a row that became startable",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--startable", "row-a"],
               seed=state(["row-a"], {"row-a": "unstartable"})),
    build_case("compare suppresses an unchanged set",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--startable", "row-a"],
               seed=state(["row-a"], {"row-a": "startable"})),
    build_case("compare fails closed on an unrecorded bit",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--startable", "row-a"],
               seed={"card_item_id": "item-1", "row_set": ["row-a"], "posted_at": NOW}),
    build_case("compare suppresses a recorded unknown that reads startable",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--startable", "row-a"],
               seed=state(["row-a"], {"row-a": "unknown"})),
    build_case("compare refuses a corrupt state",
               ["compare", "--topic", TOPIC, "--row", "row-a", "--startable", "row-a"],
               corrupt=True),
    build_case("suppress prints the line, the capacity and the rows",
               ["suppress", "--topic", TOPIC, "--item-id", "item-1"] + TWO
               + ["--live", "2", "--target", "6"]),
    build_case("read refuses a state whose row_set is a string",
               ["read", "--topic", TOPIC],
               seed={"card_item_id": "item-1", "row_set": "row-a", "posted_at": NOW},
               held_out=True),
    build_case("suppress refuses without the capacity",
               ["suppress", "--topic", TOPIC, "--item-id", "item-1", "--row", "row-a"]),
]

json.dump(CASES, sys.stdout, indent=2, ensure_ascii=False)
sys.stdout.write("\n")
