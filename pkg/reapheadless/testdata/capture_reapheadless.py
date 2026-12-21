#!/usr/bin/env python3
"""Capture the `scripts/reap-idle-headless.py` pure-layer parity fixture.

Run from the repo root with the script still present:

    python3 pkg/reapheadless/testdata/capture_reapheadless.py

Writes `golden.jsonl` and `held_out.json` beside this script: each row names
the function, its input and the Python's own answer. `guard` runs with its
system reads injected (`precheck.pid_is_alive` and `watchers` monkeypatched),
so every guard branch is captured without a live worker.
"""
import importlib.util
import json
import os

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "reap-idle-headless.py")

spec = importlib.util.spec_from_file_location("reap_idle_headless", SCRIPT)
m = importlib.util.module_from_spec(spec)
spec.loader.exec_module(m)

NOW = 901.0
QUESTION_NOW = 1797847200.0  # 2026-12-21T10:00:00Z
BASE_REC = {"pid": 4242, "entrypoint": "sdk-cli", "status": "idle",
            "statusUpdatedAt": 1000, "sessionId": "s1", "cwd": "/tmp/x"}
BASE_WRAPPER = {"state": "idle", "pending_turns": 0}


def guard_case(name, rec=None, alive=True, wrapper=BASE_WRAPPER, cards=None,
               cards_readable=True, children=(), in_flight=None, now=NOW):
    r = dict(BASE_REC if rec is None else rec)
    m.precheck.pid_is_alive = lambda pid: alive
    m.watchers = lambda pid: children if children is not None else None
    got = m.guard(r, now=now, wrapper=wrapper, cards=cards or [],
                  cards_readable=cards_readable, children=list(children) if children is not None else None,
                  in_flight=in_flight)
    return {"fn": "guard", "name": name,
            "input": {"rec": r, "now": now, "alive": alive, "wrapper": wrapper,
                      "cards": cards or [], "cards_readable": cards_readable,
                      "children": list(children) if children is not None else None,
                      "in_flight": in_flight},
            "got": None if got is None else {"token": got[0], "detail": got[1]}}


def is_helper_case(name, args):
    return {"fn": "is_helper", "name": name, "input": {"args": args},
            "got": m.is_helper(args)}


def idle_case(name, rec, now):
    return {"fn": "idle_seconds", "name": name, "input": {"rec": rec, "now": now},
            "got": m.idle_seconds(rec, now=now)}


def question_case(name, question, now):
    return {"fn": "question_age_seconds", "name": name,
            "input": {"question": question, "now": now},
            "got": m.question_age_seconds(question, now=now)}


def transcript_case(name, cwd, session_id, projects_dir):
    return {"fn": "transcript_path", "name": name,
            "input": {"cwd": cwd, "session_id": session_id, "projects_dir": projects_dir},
            "got": m.transcript_path(cwd, session_id, projects_dir)}


def stale_case(name, wrapper, in_flight):
    return {"fn": "stale_busy", "name": name,
            "input": {"wrapper": wrapper, "in_flight": in_flight},
            "got": m._stale_busy({}, wrapper, in_flight)}


def leaked_case(name, wrapper, in_flight):
    return {"fn": "leaked_pending_turn", "name": name,
            "input": {"wrapper": wrapper, "in_flight": in_flight},
            "got": m._leaked_pending_turn({}, wrapper, in_flight)}


GOLDEN = [
    is_helper_case("is_helper:uvx-mcp-obsidian", "uvx mcp-obsidian"),
    is_helper_case("is_helper:bash-wrapped-uvx", "bash -c 'uvx foo'"),
    is_helper_case("is_helper:bare-gopls", "gopls"),
    is_helper_case("is_helper:gopls-with-args", "gopls check ./..."),
    is_helper_case("is_helper:bun-supervisor-server",
                   "bun run --cwd /Users/x/claude-supervisor/server start"),
    is_helper_case("is_helper:bun-other-server", "bun run --cwd /Users/x/repo/server build"),
    is_helper_case("is_helper:node-mcp-watch-js", "node scripts/mcp-watch.js"),
    is_helper_case("is_helper:npx-playwright-mcp", "npx @playwright/mcp"),
    is_helper_case("is_helper:modelcontextprotocol-pkg",
                   "node /x/node_modules/@modelcontextprotocol/server-filesystem"),
    is_helper_case("is_helper:mcp-stdio-flag", "uv run --mcp-stdio something"),
    is_helper_case("is_helper:shell-sleep", "zsh -c sleep 30"),
    is_helper_case("is_helper:uvx-mcp-server-package", "uvx mcp-server-github"),
    is_helper_case("is_helper:empty", ""),
    idle_case("idle_seconds:statusUpdatedAt", {"statusUpdatedAt": 1000}, 10.0),
    idle_case("idle_seconds:updatedAt-fallback", {"updatedAt": 1000}, 10.0),
    idle_case("idle_seconds:zero-statusUpdatedAt-falls-back",
              {"statusUpdatedAt": 0, "updatedAt": 5000}, 10.0),
    idle_case("idle_seconds:missing-stamp", {}, 10.0),
    idle_case("idle_seconds:string-stamp", {"statusUpdatedAt": "1000"}, 10.0),
    idle_case("idle_seconds:future-stamp-clamps-zero", {"statusUpdatedAt": 20000}, 10.0),
    question_case("question_age_seconds:zulu", {"requested_at": "2026-12-21T10:00:00Z"},
                  QUESTION_NOW),
    question_case("question_age_seconds:offset",
                  {"requested_at": "2026-12-21T10:00:00+00:00"}, QUESTION_NOW),
    question_case("question_age_seconds:naive-utc", {"requested_at": "2026-12-21T10:00:00"},
                  QUESTION_NOW),
    question_case("question_age_seconds:bad-format", {"requested_at": "not-a-date"},
                  QUESTION_NOW),
    question_case("question_age_seconds:missing", {}, QUESTION_NOW),
    question_case("question_age_seconds:not-dict", None, QUESTION_NOW),
    question_case("question_age_seconds:empty", {"requested_at": ""}, QUESTION_NOW),
    question_case("question_age_seconds:one-hour-ago",
                  {"requested_at": "2026-12-21T09:00:00Z"}, QUESTION_NOW),
    transcript_case("transcript_path:dot-and-slash", "/a/b.c", "sid1", "/proj"),
    transcript_case("transcript_path:github-dot-com",
                    "/Users/x/repos/github.com/org", "s", "/p"),
    transcript_case("transcript_path:empty-cwd", "", "s", "/p"),
    stale_case("stale_busy:idle-no-marker", {"state": "idle", "pending_turns": 0}, None),
    stale_case("stale_busy:open-marker", {"state": "idle", "pending_turns": 0}, "Bash"),
    stale_case("stale_busy:state-busy", {"state": "busy", "pending_turns": 0}, None),
    stale_case("stale_busy:pending-nonzero", {"state": "idle", "pending_turns": 1}, None),
    stale_case("stale_busy:parked-question",
               {"state": "idle", "pending_turns": 0, "question": {"requested_at": "x"}}, None),
    stale_case("stale_busy:no-wrapper", None, None),
    leaked_case("leaked_pending_turn:leaked",
                {"state": "idle", "pending_turns": 1, "last_event_age_seconds": 1000}, None),
    leaked_case("leaked_pending_turn:recent",
                {"state": "idle", "pending_turns": 1, "last_event_age_seconds": 500}, None),
    leaked_case("leaked_pending_turn:pending-zero",
                {"state": "idle", "pending_turns": 0, "last_event_age_seconds": 1000}, None),
    leaked_case("leaked_pending_turn:state-busy",
                {"state": "busy", "pending_turns": 1, "last_event_age_seconds": 1000}, None),
    leaked_case("leaked_pending_turn:parked-question",
                {"state": "idle", "pending_turns": 1, "last_event_age_seconds": 1000,
                 "question": {"requested_at": "x"}}, None),
    leaked_case("leaked_pending_turn:string-pending",
                {"state": "idle", "pending_turns": "1", "last_event_age_seconds": 1000}, None),
    leaked_case("leaked_pending_turn:float-pending",
                {"state": "idle", "pending_turns": 1.0, "last_event_age_seconds": 1000}, None),
    leaked_case("leaked_pending_turn:no-age",
                {"state": "idle", "pending_turns": 1}, None),
    leaked_case("leaked_pending_turn:open-marker",
                {"state": "idle", "pending_turns": 1, "last_event_age_seconds": 1000}, "Bash"),
    guard_case("guard:clear"),
    guard_case("guard:no-int-pid", rec=dict(BASE_REC, pid="4242")),
    guard_case("guard:pid-dead", alive=False),
    guard_case("guard:not-headless", rec=dict(BASE_REC, entrypoint="cli")),
    guard_case("guard:not-headless-missing",
               rec={k: v for k, v in BASE_REC.items() if k != "entrypoint"}),
    guard_case("guard:busy-target", rec=dict(BASE_REC, status="busy"),
               wrapper={"state": "busy", "pending_turns": 0}),
    guard_case("guard:stale-busy-proceeds", rec=dict(BASE_REC, status="busy")),
    guard_case("guard:not-idle-long-enough",
               rec=dict(BASE_REC, statusUpdatedAt=100000)),
    guard_case("guard:no-idle-stamp",
               rec={k: v for k, v in BASE_REC.items() if k != "statusUpdatedAt"}),
    guard_case("guard:question-unageable",
               wrapper={"state": "idle", "pending_turns": 0,
                        "question": {"requested_at": "bad"}}),
    guard_case("guard:question-short", now=QUESTION_NOW,
               wrapper={"state": "idle", "pending_turns": 0,
                        "question": {"requested_at": "2026-12-21T10:00:00Z"}}),
    guard_case("guard:question-parked-past-floor", now=QUESTION_NOW,
               wrapper={"state": "idle", "pending_turns": 0,
                        "question": {"requested_at": "2026-12-21T09:00:00Z"}}),
    guard_case("guard:wrapper-unreadable", wrapper=None),
    guard_case("guard:wrapper-state-busy", wrapper={"state": "busy", "pending_turns": 0}),
    guard_case("guard:wrapper-pending", wrapper={"state": "idle", "pending_turns": 2}),
    guard_case("guard:wrapper-pending-leaked",
               wrapper={"state": "idle", "pending_turns": 1, "last_event_age_seconds": 1000}),
    guard_case("guard:cards-unreadable", cards_readable=False),
    guard_case("guard:cards-present", cards=[{"item_id": "abc123"}]),
    guard_case("guard:children-unreadable", children=None),
    guard_case("guard:children-present", children=["777"]),
]

HELD_OUT = [
    is_helper_case("is_helper:node-mcp-server-js-suffix", "node mcp-server-foo.js"),
    question_case("question_age_seconds:date-only", {"requested_at": "2026-12-21"},
                  QUESTION_NOW),
    guard_case("guard:question-null-in-wrapper",
               wrapper={"state": "idle", "pending_turns": 0, "question": None}),
    guard_case("guard:entrypoint-spaces", rec=dict(BASE_REC, entrypoint=" sdk-cli ")),
    guard_case("guard:status-missing",
               rec={k: v for k, v in BASE_REC.items() if k != "status"}),
    guard_case("guard:pending-zero-float", wrapper={"state": "idle", "pending_turns": 0.0}),
]


def main():
    golden = GOLDEN
    with open(os.path.join(HERE, "golden.jsonl"), "w", encoding="utf-8") as handle:
        for row in golden:
            handle.write(json.dumps(row, sort_keys=True) + "\n")
    with open(os.path.join(HERE, "held_out.json"), "w", encoding="utf-8") as handle:
        json.dump(HELD_OUT, handle, sort_keys=True)
        handle.write("\n")
    print("golden: %d cases, held_out: %d cases" % (len(golden), len(HELD_OUT)))


if __name__ == "__main__":
    main()
