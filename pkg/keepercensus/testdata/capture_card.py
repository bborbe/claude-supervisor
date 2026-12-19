#!/usr/bin/env python3
"""Capture the keeper-census card/episodes parity fixture from the Python.

Run from the repo root, with `scripts/keeper-census.py` still present:

    python3 pkg/keepercensus/testdata/capture_card.py \
        > pkg/keepercensus/testdata/card_golden.jsonl

One JSON object per line: `fn` names the Python function, `name` the case, the
inputs, and `want` the Python's answer. `notify` is stubbed in-process; the
rows record every call it received.
"""
import importlib.util
import json
import os
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "keeper-census.py")

spec = importlib.util.spec_from_file_location("keeper_census", SCRIPT)
k = importlib.util.module_from_spec(spec)
spec.loader.exec_module(k)


def emit(row):
    print(json.dumps(row, ensure_ascii=False, sort_keys=True))


def row(red=None, tier="goal-mgr", name="G", keepers=(), why=""):
    return {"state": "live", "tier": tier, "name": name, "sid": "sid",
            "keepers": list(keepers), "red": red, "why": why}


# --- load/save episodes ---------------------------------------------------
with tempfile.TemporaryDirectory() as tmp:
    k.STATE_DIR = tmp
    path = os.path.join(tmp, "episodes.json")
    k.EPISODES = path

    emit({"fn": "load_episodes", "name": "load-episodes-missing", "episodes": None,
          "want": k._load_episodes()})
    valid = '{"red": {"since": 100, "item": "i1", "day": 0}}'
    with open(path, "w", encoding="utf-8") as fh:
        fh.write(valid)
    emit({"fn": "load_episodes", "name": "load-episodes-valid", "episodes": valid,
          "want": k._load_episodes()})
    with open(path, "w", encoding="utf-8") as fh:
        fh.write("not json")
    emit({"fn": "load_episodes", "name": "load-episodes-invalid-json",
          "episodes": "not json", "want": k._load_episodes()})
    with open(path, "w", encoding="utf-8") as fh:
        fh.write("[1, 2]")
    emit({"fn": "load_episodes", "name": "load-episodes-non-object", "episodes": "[1, 2]",
          "want": k._load_episodes()})

    # save a record
    record = {"red": {"since": 100, "item": "i1", "day": 0}}
    ok = k._save_episodes(record)
    with open(path, encoding="utf-8") as fh:
        saved = json.load(fh)
    emit({"fn": "save_episodes", "name": "save-episodes-record", "record": record,
          "want": {"ok": ok, "file": saved}})

    # save an empty record deletes the file
    ok = k._save_episodes({})
    emit({"fn": "save_episodes", "name": "save-episodes-empty-deletes",
          "record": {}, "want": {"ok": ok, "exists": os.path.exists(path)}})

    # save when the state dir is blocked by a file -> False
    blocker = os.path.join(tmp, "blocker")
    with open(blocker, "w", encoding="utf-8") as fh:
        fh.write("x")
    k.STATE_DIR = blocker
    k.EPISODES = os.path.join(blocker, "episodes.json")
    ok = k._save_episodes(record)
    emit({"fn": "save_episodes", "name": "save-episodes-unwritable", "record": record,
          "blocked": True, "want": {"ok": ok}})
    k.STATE_DIR = tmp
    k.EPISODES = path

# --- card_payload ---------------------------------------------------------
PAYLOAD_CASES = [
    ("card-payload-no-red", []),
    ("card-payload-one-red", [row(red="unkept", name="Orphan",
                                  why="goal is in no topic and the fleet round has no goal keep-alive leg")]),
    ("card-payload-red-with-keepers", [row(red="double-kept", name="Shared",
                                           keepers=["topic mgr: T1", "topic mgr: T2"])]),
    ("card-payload-many-red", [row(red="unkept", name=f"G{i:02d}", why="why")
                               for i in range(10)]),
]
for name, rows in PAYLOAD_CASES:
    emit({"fn": "card_payload", "name": name, "rows": rows,
          "want": k.card_payload(rows)})

# --- raise_card -----------------------------------------------------------
NOW = 1797700000.0


def raise_case(name, rows, seed=None, blocked=False, notify_returns_none=False):
    with tempfile.TemporaryDirectory() as tmp:
        k.STATE_DIR = tmp
        path = os.path.join(tmp, "episodes.json")
        k.EPISODES = path
        if blocked:
            blocker = os.path.join(tmp, "blocker")
            with open(blocker, "w", encoding="utf-8") as fh:
                fh.write("x")
            k.STATE_DIR = blocker
            k.EPISODES = os.path.join(blocker, "episodes.json")
            path = k.EPISODES
        elif seed is not None:
            with open(path, "w", encoding="utf-8") as fh:
                json.dump(seed, fh)
        calls = []
        saved = k.notify

        def fake_notify(dedup_key, payload, options, context=""):
            calls.append({"dedup_key": dedup_key, "payload": payload,
                          "options": list(options), "context": context})
            if notify_returns_none:
                return None
            return f"item-{len(calls)}"

        k.notify = fake_notify
        try:
            got = k.raise_card(rows, NOW)
        finally:
            k.notify = saved
        # The temp dir is machine-specific: record it as a placeholder.
        for call in calls:
            for field in ("payload", "context", "dedup_key"):
                call[field] = call[field].replace(tmp, "<TMP>")
        episodes = None
        if os.path.exists(path):
            with open(path, encoding="utf-8") as fh:
                episodes = json.load(fh)
        emit({"fn": "raise_card", "name": name, "rows": rows, "seed": seed,
              "blocked": blocked, "notify_returns_none": notify_returns_none, "now": NOW,
              "want": {"item": got, "calls": calls, "episodes": episodes}})
        k.STATE_DIR = tmp
        k.EPISODES = path


RED_ONE = [row(red="unkept", name="Orphan",
               why="goal is in no topic and the fleet round has no goal keep-alive leg")]
RED_TWO = [
    row(red="unkept", name="A", why="w1"),
    row(red="double-kept", name="B", keepers=["topic mgr: T1", "topic mgr: T2"]),
]

raise_case("raise-card-green", [])
raise_case("raise-card-first-red", RED_ONE)
raise_case("raise-card-two-red", RED_TWO)
raise_case("raise-card-same-day", RED_ONE,
           seed={"red": {"since": NOW - 100, "item": "old-item", "day": 0}})
raise_case("raise-card-next-day", RED_ONE,
           seed={"red": {"since": NOW - 86400 * 2, "item": "old-item", "day": 0}})
raise_case("raise-card-save-fails", RED_ONE, blocked=True)
raise_case("raise-card-empty-item", RED_ONE, notify_returns_none=True)
raise_case("raise-card-empty-item-same-day", RED_ONE,
           seed={"red": {"since": NOW - 100, "item": None, "day": 0}})
raise_case("raise-card-day-absent-seed", RED_ONE,
           seed={"red": {"since": NOW - 100, "item": "old-item"}})
