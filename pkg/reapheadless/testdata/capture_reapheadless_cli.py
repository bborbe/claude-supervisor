#!/usr/bin/env python3
"""Capture the `scripts/reap-idle-headless.py` full-CLI parity fixture.

Run from the repo root with the script still present:

    python3 pkg/reapheadless/testdata/capture_reapheadless_cli.py

Writes `cli_golden.jsonl` and `cli_held_out.json` beside this script. Each case
runs the Python `main(argv)` with every system read injected (registry files in
a temp dir, wrapper/attention/task answers supplied per case, `os.kill` and
`time.sleep` stubbed) and records argv, the injected answers, exit code, stdout
and stderr.
"""
import contextlib
import importlib.util
import io
import json
import os
import tempfile
import types

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "reap-idle-headless.py")

spec = importlib.util.spec_from_file_location("reap_idle_headless", SCRIPT)
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

NOW = 1797847200.0  # 2026-12-21T10:00:00Z


def base_case(name, argv, registry=None, alive=None, wrapper="default",
              cards=None, cards_readable=True, started_at="Mon Dec 21 10:00:00 2026",
              anchor=None, dry_run=False, transcript=True, children=(), **extra):
    case = {"name": name, "argv": argv, "registry": registry or [],
            "alive": alive, "wrapper": wrapper, "cards": cards or [],
            "cards_readable": cards_readable, "started_at": started_at,
            "anchor": anchor, "transcript": transcript, "children": children}
    case.update(extra)
    return case


def run_case(case):
    tmp = tempfile.mkdtemp(prefix="reap-cli-parity-")
    sessions = os.path.join(tmp, "sessions")
    projects = os.path.join(tmp, "projects")
    os.makedirs(sessions, exist_ok=True)
    m.SESSIONS_DIR = sessions
    m.PROJECTS_DIR = projects
    for entry in case["registry"]:
        with open(os.path.join(sessions, entry["file"]), "w", encoding="utf-8") as handle:
            json.dump(entry["record"], handle)
    if case["transcript"]:
        for entry in case["registry"]:
            cwd = entry["record"].get("cwd") or ""
            escaped = cwd.replace("/", "-").replace(".", "-")
            d = os.path.join(projects, escaped)
            os.makedirs(d, exist_ok=True)
            with open(os.path.join(d, entry["record"]["sessionId"] + ".jsonl"), "w") as h:
                h.write("{}\n")

    wrapper = case["wrapper"]
    if wrapper == "default":
        wrapper = {"state": "idle", "pending_turns": 0}
    alive_state = {"value": True if case["alive"] is None else case["alive"]}
    started_state = {"value": case["started_at"]}
    anchor = case["anchor"] or {"carried": [], "complete": True, "open": {}}

    def pid_alive(pid):
        return alive_state["value"]

    m.wrapper_record = lambda sid, *a, **k: wrapper
    m.watchers = lambda pid: (list(case["children"]) if case["children"] is not None else None)
    m.open_cards = lambda sid, *a, **k: (case["cards"], case["cards_readable"])
    m.process_start = lambda pid: started_state["value"]
    m.precheck = types.SimpleNamespace(pid_is_alive=pid_alive)
    m.restart_worker = types.SimpleNamespace(
        resolve_owned_target=m.restart_worker.resolve_owned_target)
    m.restart_worker.pid_alive = pid_alive
    m.restart_worker.parent_pid = lambda pid: 0

    carried = set(anchor["carried"])
    opened = anchor.get("open", {})

    def find_task(sid, cwd):
        if anchor.get("complete") is False:
            return None
        if sid not in carried:
            return None
        status = "in_progress" if opened.get(sid) else "completed"
        return ("/x/Task.md", {"status": status, "defer_date": None}, False)

    def task_verdict(task, today):
        if anchor.get("complete") is False:
            return ("task-unresolved", "the task lookup did not complete, so absence is unproven — the vault index could not be read")
        if task is None:
            return ("task-unresolved", "session appears in no page among the searched task dirs")
        if task[1]["status"] in ("completed", "aborted", "hold"):
            return None
        return ("task-not-terminal", "task is not terminal")

    m.close_worker = types.SimpleNamespace(
        find_task=find_task, task_verdict=task_verdict,
        TERMINAL={"completed", "aborted", "hold"},
        LIVE_TASK_REFUSALS={"task-not-terminal", "gate-uncarded"},
        resolution_refusal=lambda sid, cwd: (
            "task-unresolved",
            "task dirs searched: /vault/25 Tasks — not among them"
            if anchor.get("complete") is False else "task dirs searched: /vault/25 Tasks"),
        task_dirs_for=lambda cwd: ["/vault/25 Tasks"],
        in_flight_tool=lambda sid: None,
        leaf_port=types.SimpleNamespace(as_now=lambda: "2026-12-21"),
        leaf_verbs=types.SimpleNamespace(as_now=lambda: "2026-12-21"),
    )

    real_kill = os.kill
    real_sleep = m.time.sleep
    real_time = m.time.time
    real_unlink = os.unlink

    def fake_kill(pid, sig):
        alive_state["value"] = False
        for entry in case["registry"]:
            path = os.path.join(sessions, entry["file"])
            if os.path.exists(path):
                real_unlink(path)

    m.time = types.SimpleNamespace(time=lambda: NOW, sleep=lambda s: None)
    m.os.kill = fake_kill

    out, err = io.StringIO(), io.StringIO()
    exit_code = 0
    try:
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                exit_code = m.main(case["argv"])
            except SystemExit as exc:
                exit_code = exc.code if isinstance(exc.code, int) else 1
    finally:
        os.kill = real_kill
        m.time.sleep = real_sleep
        m.time.time = real_time

    return {"name": case["name"], "argv": case["argv"],
            "registry": case["registry"], "alive": case["alive"],
            "wrapper": wrapper, "cards": case["cards"],
            "cards_readable": case["cards_readable"], "started_at": case["started_at"],
            "anchor": case["anchor"], "transcript": case["transcript"],
            "children": case["children"],
            "exit": exit_code, "stdout": out.getvalue().replace(tmp, "<TMP>"),
            "stderr": err.getvalue().replace(tmp, "<TMP>")}


REC_IDLE = {"file": "a.json", "record": {
    "sessionId": "s-idle", "pid": 4242, "entrypoint": "sdk-cli", "status": "idle",
    "statusUpdatedAt": 1797845200000, "cwd": "/tmp/x", "name": "idle worker"}}
REC_BUSY = {"file": "a.json", "record": {
    "sessionId": "s-idle", "pid": 4242, "entrypoint": "sdk-cli", "status": "busy",
    "statusUpdatedAt": 1797845200000, "cwd": "/tmp/x", "name": "busy worker"}}
REC_RECENT = {"file": "a.json", "record": {
    "sessionId": "s-idle", "pid": 4242, "entrypoint": "sdk-cli", "status": "idle",
    "statusUpdatedAt": 1797847100000, "cwd": "/tmp/x", "name": "recent worker"}}
REC_TAB = {"file": "a.json", "record": {
    "sessionId": "s-idle", "pid": 4242, "entrypoint": "cli", "status": "idle",
    "statusUpdatedAt": 1797845200000, "cwd": "/tmp/x", "name": "tab worker"}}
ANCHOR_OK = {"carried": ["s-idle"], "complete": True, "open": {"s-idle": True}}
ANCHOR_TERMINAL = {"carried": ["s-idle"], "complete": True, "open": {"s-idle": False}}
ANCHOR_UNANCHORED = {"carried": ["s-other"], "complete": True, "open": {"s-other": True}}

GOLDEN = [
    base_case("cli:unknown-session-id", ["s-missing"], registry=[]),
    base_case("cli:already-gone", ["s-idle"], registry=[REC_IDLE], alive=False,
              anchor=ANCHOR_OK),
    base_case("cli:not-headless", ["s-idle"], registry=[REC_TAB], anchor=ANCHOR_OK),
    base_case("cli:busy-target", ["s-idle"], registry=[REC_BUSY],
              wrapper={"state": "busy", "pending_turns": 0}, anchor=ANCHOR_OK),
    base_case("cli:not-idle-long-enough", ["s-idle"], registry=[REC_RECENT],
              anchor=ANCHOR_OK),
    base_case("cli:wrapper-unreadable", ["s-idle"], registry=[REC_IDLE],
              wrapper=None, anchor=ANCHOR_OK),
    base_case("cli:gate-held", ["s-idle"], registry=[REC_IDLE],
              cards=[{"item_id": "card-1", "producer_id": "s-idle", "state": "open"}], anchor=ANCHOR_OK),
    base_case("cli:watcher-alive", ["s-idle"], registry=[REC_IDLE], anchor=ANCHOR_OK,
              alive=True, children=["777"]),
    base_case("cli:task-terminal", ["s-idle"], registry=[REC_IDLE],
              anchor=ANCHOR_TERMINAL),
    base_case("cli:task-unresolved-incomplete", ["s-idle"], registry=[REC_IDLE],
              anchor={"carried": [], "complete": False, "open": {}}),
    base_case("cli:dry-run-clear", ["s-idle", "--dry-run"], registry=[REC_IDLE],
              anchor=ANCHOR_OK),
    base_case("cli:unanchored-dry-run", ["s-idle", "--dry-run"], registry=[REC_IDLE],
              anchor=ANCHOR_UNANCHORED),
    base_case("cli:close-success", ["s-idle"], registry=[REC_IDLE], anchor=ANCHOR_OK),
    base_case("cli:close-missing-transcript", ["s-idle"], registry=[REC_IDLE],
              anchor=ANCHOR_OK, transcript=False),
    base_case("cli:all-empty", ["--all"], registry=[]),
]

HELD_OUT = [
    base_case("cli:ambiguous-pid", ["s-idle"], registry=[
        {"file": "a.json", "record": dict(REC_IDLE["record"], pid=111)},
        {"file": "b.json", "record": dict(REC_IDLE["record"], pid=222)}],
        alive=False, anchor=ANCHOR_OK),
    base_case("cli:all-dry-run", ["--all", "--dry-run"], registry=[REC_IDLE],
              anchor=ANCHOR_OK),
]


def main():
    with open(os.path.join(HERE, "cli_golden.jsonl"), "w", encoding="utf-8") as handle:
        for case in GOLDEN:
            handle.write(json.dumps(run_case(case), sort_keys=True) + "\n")
    with open(os.path.join(HERE, "cli_held_out.json"), "w", encoding="utf-8") as handle:
        json.dump([run_case(c) for c in HELD_OUT], handle, sort_keys=True)
        handle.write("\n")
    print("cli golden: %d cases, held_out: %d cases" % (len(GOLDEN), len(HELD_OUT)))


if __name__ == "__main__":
    main()
