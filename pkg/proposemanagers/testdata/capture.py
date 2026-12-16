#!/usr/bin/env python3
"""Capture `scripts/propose-managers.py` behaviour into `python_parity.json`.

Run before the Python is ported. The Go parity test rebuilds the same fixture and
replays each case, asserting identical stdout, stderr, exit codes, posted cards
and state files.

Usage:
    python3 pkg/proposemanagers/testdata/capture.py
"""

import importlib.util
import io
import json
import os
import tempfile
from contextlib import redirect_stdout, redirect_stderr

HERE = os.path.dirname(os.path.abspath(__file__))
PKG = os.path.dirname(HERE)
REPO = os.path.dirname(os.path.dirname(PKG))
SCRIPT = os.path.join(REPO, "scripts", "propose-managers.py")

_spec = importlib.util.spec_from_file_location("propose_managers", SCRIPT)
pm = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(pm)

BOARD = pm._board()

NOW = "2026-12-16T10:00:00+00:00"

TOKENS = {
    "$VAULT_TASKS": os.path.join(HERE, "vault", "25 Tasks"),
    "$REPOST_TASKS": os.path.join(HERE, "repost", "vault", "25 Tasks"),
    "$COLLISION_A_TASKS": os.path.join(HERE, "collision", "vault-a", "25 Tasks"),
    "$COLLISION_B_TASKS": os.path.join(HERE, "collision", "vault-b", "25 Tasks"),
}

DEFAULT_CAP = {"soft": 4, "hard": 6, "source": "config", "hardSource": "config"}
DEFAULT_LIVE = {
    "labels": [
        "Gamma Topic Manager",
        "Read CDB Data Through Weldall Manager",
        "Vault API Manager",
        "Stale Goal Manager",
    ],
    "registrations": [
        ["Typed Vault REST API for Agents and Tools", "goal", "vault"],
        ["Stale Registered Goal", "goal", "vault"],
    ],
}
DEFAULT_LIVENESS = {
    "Typed Vault REST API for Agents and Tools": True,
    "Stale Registered Goal": False,
}


def resolve_args(args):
    return [TOKENS.get(arg, arg) for arg in args]


def snapshot_state(state_dir):
    files = {}
    if not os.path.isdir(state_dir):
        return files
    for name in sorted(os.listdir(state_dir)):
        with open(os.path.join(state_dir, name), encoding="utf-8") as handle:
            files[name] = handle.read()
    return files


def run_case(case):
    """Run one case's steps against a fresh state dir; return captured results."""
    cap = case.get("cap")
    live = case.get("live")
    liveness = case.get("liveness", DEFAULT_LIVENESS)
    posted = []
    original = (pm.resolve_cap, pm.live_managers, pm.post, pm._liveness_ok)
    pm.resolve_cap = (lambda: None if cap is None else
                      (cap["soft"], cap["hard"], cap["source"], cap["hardSource"]))
    pm.live_managers = (lambda: None if live is None else
                        (list(live["labels"]),
                         [tuple(r) for r in live["registrations"]]))
    pm.post = lambda card: posted.append(dict(card)) or f"id-{len(posted)}"
    pm._liveness_ok = lambda subject, branch: bool(liveness.get(subject, False))
    steps = []
    try:
        with tempfile.TemporaryDirectory() as state:
            for step in case["steps"]:
                posted.clear()
                out, err = io.StringIO(), io.StringIO()
                argv = resolve_args(step["args"]) + ["--state-dir", state]
                with redirect_stdout(out), redirect_stderr(err):
                    code = pm.main(argv)
                steps.append({
                    "args": step["args"],
                    "stdout": out.getvalue(),
                    "stderr": err.getvalue(),
                    "exit": code,
                    "posted": list(posted),
                    "state_files": snapshot_state(state),
                })
    finally:
        (pm.resolve_cap, pm.live_managers, pm.post, pm._liveness_ok) = original
    return {
        "name": case["name"],
        "cap": cap,
        "live": live,
        "liveness": liveness,
        "steps": steps,
    }


CASES = [
    {
        "name": "dry-run-default",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [{"args": ["--tasks-dir", "$VAULT_TASKS"]}],
    },
    {
        "name": "json-default",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [{"args": ["--tasks-dir", "$VAULT_TASKS", "--json"]}],
    },
    {
        "name": "compare-no-state",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [{"args": ["--tasks-dir", "$VAULT_TASKS", "--compare"]}],
    },
    {
        "name": "post-suppress-clear-sequence",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--post", "--now", NOW]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--post", "--now", NOW]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--compare"]},
            {"args": ["--clear", "--goal", "Beta Goal"]},
            {"args": ["--clear", "--goal", "Beta Goal"]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--post", "--now", NOW]},
            {"args": ["--clear"]},
        ],
    },
    {
        "name": "repost-sequence",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--post", "--now", NOW]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--tasks-dir", "$REPOST_TASKS",
                      "--compare"]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--tasks-dir", "$REPOST_TASKS",
                      "--post", "--now", NOW]},
        ],
    },
    {
        "name": "at-manager-cap",
        "cap": {"soft": 4, "hard": 4, "source": "config", "hardSource": "config"},
        "live": DEFAULT_LIVE,
        "steps": [{"args": ["--tasks-dir", "$VAULT_TASKS"]}],
    },
    {
        "name": "unlimited-cap",
        "cap": {"soft": None, "hard": None, "source": "config", "hardSource": "config"},
        "live": DEFAULT_LIVE,
        "steps": [
            {"args": ["--tasks-dir", "$VAULT_TASKS"]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--json"]},
        ],
    },
    {
        "name": "unreadable-cap",
        "cap": None,
        "live": DEFAULT_LIVE,
        "steps": [{"args": ["--tasks-dir", "$VAULT_TASKS"]}],
    },
    {
        "name": "unreadable-board",
        "cap": DEFAULT_CAP,
        "live": None,
        "steps": [{"args": ["--tasks-dir", "$VAULT_TASKS"]}],
    },
    {
        "name": "collision",
        "cap": DEFAULT_CAP,
        "live": {"labels": [], "registrations": []},
        "steps": [{"args": ["--tasks-dir", "$COLLISION_A_TASKS",
                            "--tasks-dir", "$COLLISION_B_TASKS"]}],
    },
    {
        "name": "threshold-one",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--threshold", "1", "--json"]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--threshold", "1"]},
        ],
    },
    {
        "name": "no-candidates",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--threshold", "99"]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--threshold", "99", "--compare"]},
        ],
    },
    {
        "name": "flag-refusals",
        "cap": DEFAULT_CAP,
        "live": DEFAULT_LIVE,
        "steps": [
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--json", "--post"]},
            {"args": ["--tasks-dir", "$VAULT_TASKS", "--post", "--compare"]},
        ],
    },
]


def pure_cases():
    keys = [
        "fleet-propose-manager:Alpha Goal",
        "fleet-approve-manager:Alpha Goal",
        "fleet-propose-manager:A/B",
        "fleet-propose-manager:A B",
        "fleet-propose-manager:Some Goal",
        "fleet-propose-manager:Read CDB Data Through Weldall (MVP)",
    ]
    key_slugs = {key: pm.key_slug(key) for key in keys}

    classify = []
    for value in [None, "", " ", "planning", "Planning", "execution", "  execution  ",
                  "todo", "done"]:
        classify.append({"phase": value, "token": pm.classify(value)})

    goal_names = []
    for link in ["[[Some Goal]]", "'[[Some Goal]]'", '"[[Some Goal]]"', " Some Goal ",
                 "[[A|B]]", "[[A]] [[B]]"]:
        goal_names.append({"link": link, "goal": pm.goal_name(link)})

    card_cases = []
    candidates = [
        {"goal": "Ready", "vault": "vault", "approved": 2, "tasks": ["a", "b"],
         "priority": 2, "phase": "planning"},
        {"goal": "Unphased", "vault": "vault", "approved": 2, "tasks": ["a", "b"],
         "priority": None, "phase": None},
        {"goal": "Queued", "vault": "vault", "approved": 2, "tasks": ["a", "b", "c", "d"],
         "priority": 1, "phase": "todo"},
        {"goal": "Queued", "vault": "vault", "approved": 5, "tasks": ["a", "b"],
         "priority": None, "phase": "todo"},
    ]
    for candidate in candidates:
        for free in [None, 0, 2]:
            for cap in [None, 5]:
                card_cases.append({
                    "candidate": candidate, "free": free, "cap": cap,
                    "card": pm.card_for(candidate, free, cap),
                })

    verdict_cases = []
    verdict_inputs = [
        ("arm1-new-row",
         {"row_set": ["a"], "startability": {"a": "startable"}, "card_item_id": "id-1"},
         ["a", "b"], {"a": "startable", "b": "startable"}),
        ("arm2-unknown",
         {"row_set": ["a", "b"], "startability": {"a": "startable", "b": "startable"},
          "card_item_id": "id-1"},
         ["a", "b", "c"], {"a": "startable", "b": "startable", "c": "unknown"}),
        ("arm3-became-unstartable",
         {"row_set": ["a", "b", "c"],
          "startability": {"a": "startable", "b": "startable", "c": "startable"},
          "card_item_id": "id-1"},
         ["a", "b", "c"], {"a": "startable", "b": "startable", "c": "unstartable"}),
        ("arm4-became-startable",
         {"row_set": ["a", "b", "c"],
          "startability": {"a": "startable", "b": "startable", "c": "unstartable"},
          "card_item_id": "id-1"},
         ["a", "b", "c"], {"a": "startable", "b": "startable", "c": "startable"}),
        ("suppress-unchanged",
         {"row_set": ["a", "b"], "startability": {"a": "startable", "b": "startable"},
          "card_item_id": "id-1"},
         ["a", "b"], {"a": "startable", "b": "startable"}),
        ("suppress-fewer-rows",
         {"row_set": ["a", "b", "c"],
          "startability": {"a": "startable", "b": "startable", "c": "startable"},
          "card_item_id": "id-1"},
         ["a", "b"], {"a": "startable", "b": "startable"}),
        ("suppress-unrecorded",
         {"row_set": ["a", "b"], "startability": {"a": "startable"}, "card_item_id": "id-1"},
         ["a", "b"], {"a": "startable", "b": "startable"}),
        ("suppress-moved-unknown",
         {"row_set": ["a", "b"], "startability": {"a": "startable", "b": "unknown"},
          "card_item_id": "id-1"},
         ["a", "b"], {"a": "startable", "b": "startable"}),
        ("suppress-permanently-parked",
         {"row_set": ["a", "b", "c"],
          "startability": {"a": "startable", "b": "startable", "c": "unstartable"},
          "card_item_id": "id-1"},
         ["a", "b", "c"], {"a": "startable", "b": "startable", "c": "unstartable"}),
        ("suppress-no-item-id",
         {"row_set": ["a"], "startability": {"a": "startable"}},
         ["a"], {"a": "startable"}),
    ]
    for name, snapshot, rows, startability in verdict_inputs:
        token, reason = pm.verdict(snapshot, rows, startability)
        verdict_cases.append({
            "name": name, "snapshot": snapshot, "rows": rows,
            "startability": startability, "token": token, "reason": reason,
        })

    managed_cases = []
    managed_inputs = [
        ("abbreviated-label", ["Read CDB Data Through Weldall (MVP)"],
         ["Read CDB Data Through Weldall Manager"], [], None, {}),
        ("decoration", ["Some Goal"], ["⚙ Some Goal Manager"], [], None, {}),
        ("tier-qualified", ["Some Goal"], ["⚙ Some Goal Goal Manager"], [], None, {}),
        ("unrelated", ["Read CDB Data Through Weldall (MVP)"], ["Cluster Workers Manager"],
         [], None, {}),
        ("short-prefix", ["Cluster Workers and More"], ["Cluster Workers Manager"], [],
         None, {}),
        ("topic", ["CDB in Weldall"], ["CDB in Weldall Manager"], [], None, {}),
        ("no-labels", ["Some Goal"], [], [], None, {}),
        ("registration-live",
         ["Typed Vault REST API for Agents and Tools"], ["Vault API Manager"],
         [["Typed Vault REST API for Agents and Tools", "goal", "private-personal"]],
         "private-personal", {"Typed Vault REST API for Agents and Tools": True}),
        ("registration-stale",
         ["Typed Vault REST API for Agents and Tools"], ["Vault API Manager"],
         [["Typed Vault REST API for Agents and Tools", "goal", "private-personal"]],
         "private-personal", {"Typed Vault REST API for Agents and Tools": False}),
        ("registration-other-vault",
         ["Typed Vault REST API for Agents and Tools"], [],
         [["Typed Vault REST API for Agents and Tools", "goal", "seibert-brogrammers"]],
         "private-personal", {"Typed Vault REST API for Agents and Tools": True}),
        ("registration-no-vault",
         ["Typed Vault REST API for Agents and Tools"], [],
         [["Typed Vault REST API for Agents and Tools", "goal", ""]],
         None, {"Typed Vault REST API for Agents and Tools": True}),
        ("registration-vault-case-space",
         ["Some Goal"], [],
         [["Some Goal", "goal", "  Private-Personal "]],
         "private-personal", {"Some Goal": True}),
        ("registration-other-goal",
         ["Typed Vault REST API for Agents and Tools"], [],
         [["Cluster Workers", "goal", "private-personal"]],
         "private-personal", {"Cluster Workers": True}),
    ]
    for name, titles, labels, registrations, vault, liveness in managed_inputs:
        result = pm.managed(
            titles, labels, BOARD,
            registrations=[tuple(r) for r in registrations],
            vault=vault,
            live_ok=lambda s, b, _m=liveness: bool(_m.get(s, False)),
        )
        managed_cases.append({
            "name": name, "titles": titles, "labels": labels,
            "registrations": registrations, "vault": vault, "liveness": liveness,
            "managed": result,
        })

    cap_cases = []
    sample_candidates = [{"goal": f"G{n}", "vault": "v", "approved": 2, "tasks": [],
                          "priority": n} for n in range(5)]
    for free in [None, 0, -2, 2, 9]:
        cap_cases.append({
            "free": free,
            "goals": [c["goal"] for c in pm.cap_cards(sample_candidates, free)],
        })

    collision_cases = []
    collision_inputs = [
        ("same-title-two-vaults", [{"goal": "G", "vault": "a"}, {"goal": "G", "vault": "b"}]),
        ("distinct", [{"goal": "A", "vault": "v"}, {"goal": "B", "vault": "v"}]),
        ("approve-vs-propose", [{"goal": "G", "vault": "a", "phase": "todo"},
                                {"goal": "G", "vault": "b", "phase": "planning"}]),
    ]
    for name, candidates in collision_inputs:
        collision_cases.append({
            "name": name, "candidates": candidates,
            "collisions": pm.key_collisions(candidates),
        })

    scan_rows = []
    vault = {"name": "vault", "tasks_dir": TOKENS["$VAULT_TASKS"],
             "goals_dir": os.path.join(HERE, "vault", "24 Goals"),
             "topics_dir": os.path.join(HERE, "vault", "23 Topics")}
    for row in pm.scan([vault]):
        scan_rows.append({
            "goal": row["goal"], "title": row["title"],
            "phase": row["phase"], "startability": row["startability"],
            "vault": row["vault"]["name"],
        })
    topics = pm.topics_by_goal(vault)
    topics_out = {goal: sorted(names) for goal, names in sorted(topics.items())}

    board_cases = []
    board_inputs = [
        ("managers-and-worker",
         json.dumps({"sessions": [
             {"label": "Fleet Manager", "role": "manager"},
             {"label": "Cluster Workers Manager", "role": "manager"},
             {"label": "some worker", "role": "worker"},
         ]}), []),
        ("unreadable-empty", "", []),
        ("unreadable-not-json", "not json", []),
        ("unreadable-object", "{}", []),
        ("unreadable-sessions-null", '{"sessions": null}', []),
        ("readable-empty", '{"sessions": []}', []),
    ]
    for name, board_json, _ in board_inputs:
        labels = pm.live_manager_labels(board_json)
        board_cases.append({
            "name": name, "board": board_json,
            "labels": labels,
            "ok": labels is not None,
        })

    registration_cases = []
    with tempfile.TemporaryDirectory() as worker_dir:
        original_dir = pm.WORKER_MANAGER_DIR
        pm.WORKER_MANAGER_DIR = worker_dir

        def write(session_id, payload):
            with open(os.path.join(worker_dir, f"{session_id}.json"), "w",
                      encoding="utf-8") as handle:
                handle.write(payload if isinstance(payload, str) else json.dumps(payload))

        write("sid-1", {"subject": "A Goal", "branch": "goal",
                        "vault": "private-personal"})
        write("root", {"subject": "Fleet Manager", "branch": "fleet"})
        write("typed", {"subject": 123, "branch": "goal"})
        write("odd", "null")
        reg_inputs = [
            ("manager-registration",
             json.dumps({"sessions": [{"role": "manager", "session_id": "sid-1"}]})),
            ("fleet-manager-excluded",
             json.dumps({"sessions": [{"role": "manager", "session_id": "root",
                                       "label": "Fleet Manager"}]})),
            ("worker-row", json.dumps({"sessions": [{"role": "worker", "session_id": "sid-1"}]})),
            ("unknown-registration",
             json.dumps({"sessions": [{"role": "manager", "session_id": "unknown"}]})),
            ("non-string-subject",
             json.dumps({"sessions": [{"role": "manager", "session_id": "typed"}]})),
            ("non-object-registration",
             json.dumps({"sessions": [{"role": "manager", "session_id": "odd"}]})),
            ("non-object-session-row",
             json.dumps({"sessions": ["junk", {"role": "manager", "session_id": "sid-1"}]})),
        ]
        for name, board_json in reg_inputs:
            regs = pm.live_registrations(board_json)
            registration_cases.append({
                "name": name, "board": board_json,
                "registrations": [list(r) for r in regs],
            })
        registration_id_cases = []
        for session_id in ["sid-1", "root", "typed", "odd", "missing",
                           "../secrets", "a/b", "a\\b", ".", "..", "", None, 7]:
            record = pm._registration(session_id)
            registration_id_cases.append({
                "session_id": session_id,
                "registration": None if record is None else list(record),
            })
        pm.WORKER_MANAGER_DIR = original_dir

    return {
        "key_slugs": key_slugs,
        "classify": classify,
        "goal_names": goal_names,
        "card_for": card_cases,
        "verdict": verdict_cases,
        "managed": managed_cases,
        "cap_cards": cap_cases,
        "key_collisions": collision_cases,
        "scan": scan_rows,
        "topics": topics_out,
        "live_manager_labels": board_cases,
        "live_registrations": registration_cases,
        "registration_by_id": registration_id_cases,
    }


def main():
    payload = {
        "now": NOW,
        "cases": [run_case(case) for case in CASES],
        "pure": pure_cases(),
    }
    out = os.path.join(HERE, "python_parity.json")
    with open(out, "w", encoding="utf-8") as handle:
        json.dump(payload, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    print(f"wrote {out} ({len(payload['cases'])} cases)")


if __name__ == "__main__":
    main()
