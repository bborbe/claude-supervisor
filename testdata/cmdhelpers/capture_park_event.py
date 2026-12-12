#!/usr/bin/env python3
"""Capture parity fixtures for `park-event.py`.

    python3 -I testdata/cmdhelpers/capture_park_event.py <repo-root> <out-dir>

Every case pins one CLI run's stdout, stderr and exit code, plus the store it ran
against. The oracle is the Python, captured BEFORE any deletion; the Go tests are
asserted against this file and never regenerate it.

Determinism comes from four env knobs the script already honours:
`PARK_EVENT_STATE_DIR` (a fresh temp dir per case), `PARK_EVENT_NOW` (a fixed
clock), `PARK_EVENT_LIVENESS` (a stub whose exit code is the case's liveness
answer) and an explicit `--session` (so the ambient session id never leaks in).
The temp dir is normalised to `<TMP>` in the captured output.
"""
import hashlib
import json
import os
import re
import subprocess
import sys
import tempfile

NOW = "2026-11-02T12:00:00+01:00"
FUTURE = "2026-11-02T18:00:00+01:00"
PAST = "2026-11-02T09:00:00+01:00"


def slugify(key):
    norm = " ".join(key.strip().lower().split())
    readable = re.sub(r"[^a-z0-9]+", "-", norm).strip("-")[:48] or "event"
    return f"{readable}-{hashlib.sha256(norm.encode()).hexdigest()[:8]}"


def watch(event, recheck, sessions=(), tasks=None, repark=0, created="2026-11-01T10:00:00+01:00"):
    return {
        "event": event,
        "slug": slugify(event),
        "recheck_at": recheck,
        "created_at": created,
        "sessions": list(sessions),
        "tasks": dict(tasks or {}),
        "repark_count": repark,
    }


def run_case(script, case):
    with tempfile.TemporaryDirectory() as tmp:
        state = os.path.join(tmp, "state")
        if case.get("store"):
            os.makedirs(state, exist_ok=True)
            for event, record in case["store"].items():
                with open(os.path.join(state, slugify(event) + ".json"), "w", encoding="utf-8") as handle:
                    json.dump(record, handle, indent=2, sort_keys=True)
                    handle.write("\n")
        stub = os.path.join(tmp, "liveness.py")
        with open(stub, "w", encoding="utf-8") as handle:
            handle.write("import sys\nsys.exit(%d)\n" % case.get("liveness_exit", 0))
        env = {
            "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
            "PARK_EVENT_STATE_DIR": state,
            "PARK_EVENT_NOW": NOW,
            "PARK_EVENT_LIVENESS": stub,
        }
        env.update(case.get("env", {}))
        proc = subprocess.run(
            [sys.executable, "-I", script] + case["args"],
            capture_output=True, text=True, env=env,
        )
        return {
            "name": case["name"],
            "args": case["args"],
            "env": case.get("env", {}),
            "store": case.get("store", {}),
            "liveness_exit": case.get("liveness_exit", 0),
            "exit": proc.returncode,
            "stdout": proc.stdout.replace(tmp, "<TMP>"),
            "stderr": proc.stderr.replace(tmp, "<TMP>"),
        }


def cases():
    one = {"deploy window": watch("deploy window", FUTURE, ["session-a"])}
    past_live = {"deploy window": watch("deploy window", PAST, ["session-a"])}
    past_with_task = {
        "deploy window": watch(
            "deploy window", PAST, ["session-a"], {"session-a": "Some Task"}
        )
    }
    two_members = {"deploy window": watch("deploy window", PAST, ["session-a", "session-b"])}
    later_seed = {"deploy window": watch("deploy window", FUTURE, ["session-b"])}
    return [
        # threshold — the one home of the number
        {"name": "threshold_human", "args": ["threshold"]},
        {"name": "threshold_seconds", "args": ["threshold", "--seconds"]},
        # list
        {"name": "list_absent_store", "args": ["list"]},
        {"name": "list_one_watch", "args": ["list"], "store": one},
        {"name": "list_json_one_watch", "args": ["list", "--json"], "store": one},
        # due
        {"name": "due_absent_store", "args": ["due"]},
        {"name": "due_future_watch_is_quiet", "args": ["due"], "store": one},
        {"name": "due_member_live", "args": ["due"], "store": past_live, "liveness_exit": 0},
        {"name": "due_member_absent", "args": ["due"], "store": past_live, "liveness_exit": 1},
        {"name": "due_member_unknown", "args": ["due"], "store": past_live, "liveness_exit": 2},
        {"name": "due_member_with_task", "args": ["due"], "store": past_with_task},
        {"name": "due_no_members", "args": ["due"], "store": {"lonely": watch("lonely", PAST, [])}},
        {"name": "due_json", "args": ["due", "--json"], "store": past_with_task},
        # Non-ASCII in an event name: the vault's parks are full of em dashes, and
        # Python's json.dumps escapes them (ensure_ascii) while Go's does not. This
        # case was found against the live store on 2026-12-12, where 58 due records
        # differed only in that escaping.
        {
            "name": "due_json_non_ascii",
            "args": ["due", "--json"],
            "store": {"defer \u2014 operator time-boxed": watch(
                "defer \u2014 operator time-boxed", PAST, ["session-a"])},
        },
        # register
        {
            "name": "register_creates",
            "args": ["register", "--event", "deploy window", "--recheck", FUTURE,
                     "--session", "session-a"],
        },
        {
            "name": "register_joins_and_keeps_the_earliest_wake",
            "args": ["register", "--event", "deploy window", "--recheck", PAST,
                     "--session", "session-a"],
            "store": later_seed,
        },
        {
            "name": "register_repark_counts_and_moves_the_instant",
            "args": ["register", "--event", "deploy window", "--recheck", FUTURE,
                     "--session", "session-a", "--repark"],
            "store": {"deploy window": watch("deploy window", PAST, ["session-a"], repark=0)},
        },
        {
            "name": "register_refuses_a_date_only_recheck",
            "args": ["register", "--event", "deploy window", "--recheck", "2026-11-02",
                     "--session", "session-a"],
        },
        {
            "name": "register_refuses_no_session",
            "args": ["register", "--event", "deploy window", "--recheck", FUTURE],
            # Explicitly empty, not merely absent: the Go replay runs inside a real
            # session, so the ambient id must be cleared on both sides or the two
            # implementations would read different inputs.
            "env": {"CLAUDE_CODE_SESSION_ID": ""},
        },
        # release
        {
            "name": "release_keeps_the_watch",
            "args": ["release", "--event", "deploy window", "--session", "session-a"],
            "store": two_members,
        },
        {
            "name": "release_removes_the_last_member",
            "args": ["release", "--event", "deploy window", "--session", "session-a"],
            "store": past_live,
        },
        {
            "name": "release_refuses_a_non_member",
            "args": ["release", "--event", "deploy window", "--session", "session-z"],
            "store": two_members,
        },
        {
            "name": "release_refuses_an_unknown_watch",
            "args": ["release", "--event", "no such event", "--session", "session-a"],
            "store": one,
        },
    ]


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    root, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    script = os.path.join(root, "scripts", "park-event.py")
    captured = [run_case(script, case) for case in cases()]
    with open(os.path.join(outdir, "park_event.json"), "w", encoding="utf-8") as handle:
        json.dump(captured, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
