#!/usr/bin/env python3
"""Capture the parity fixture for `session-activity` from the PYTHON, before deletion.

The installed script lives outside the repo. Each case
builds a temp world (HOME with transcripts, a registry stub, an optional state
file), runs a copy of the Python with its clock pinned and its liveness stub
replaced, and records the world description plus stdout, stderr, exit code and the
state file written. The Go parity test rebuilds the world from the description and
replays the command.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch33.py

Writes testdata/cmdhelpers/session_activity.json. Never regenerated from the Go.
"""
import datetime
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = pathlib.Path.home() / ".local" / "bin" / "session-activity.py"
OUT = REPO / "testdata" / "cmdhelpers" / "session_activity.json"

NOW = int(datetime.datetime(2026, 12, 17, 13, 0, 0, tzinfo=datetime.timezone.utc).timestamp())
NOW_DT = datetime.datetime.fromtimestamp(NOW, datetime.timezone.utc)


def iso(minutes_ago):
    return (NOW_DT - datetime.timedelta(minutes=minutes_ago)).strftime(
        "%Y-%m-%dT%H:%M:%S.000Z"
    )


def rec(minutes_ago, text=None, out_tok=0, typ="assistant", extra_content=None):
    msg = {"role": "assistant", "content": []}
    if text is not None:
        msg["content"].append({"type": "text", "text": text})
    for block in extra_content or []:
        msg["content"].append(block)
    if out_tok:
        msg["usage"] = {"output_tokens": out_tok}
    return json.dumps({"type": typ, "timestamp": iso(minutes_ago), "message": msg})


def world(cases):
    tmp = tempfile.TemporaryDirectory()
    root = pathlib.Path(tmp.name)
    patched = root / "session-activity.py"
    source = SCRIPT.read_text()
    liveness_suffix = "/.claude/plugins/marketplaces/claude-supervisor/scripts/session-liveness.py"
    source = source.replace(
        "LIVENESS = os.path.expanduser(\n"
        '    "~' + liveness_suffix + '"\n'
        ")",
        "LIVENESS = os.environ['SESSION_LIVENESS_STUB']",
    )
    if "LIVENESS = os.environ['SESSION_LIVENESS_STUB']" not in source:
        raise SystemExit("could not patch LIVENESS path")
    source = source.replace("now = time.time()", "now = float(os.environ['SESSION_ACTIVITY_NOW'])")
    if "now = float(os.environ['SESSION_ACTIVITY_NOW'])" not in source:
        raise SystemExit("could not patch now")
    patched.write_text(source)
    stub = root / "liveness_stub.py"
    stub.write_text(
        "import os, sys\n"
        "sys.stdout.write(os.environ['SESSION_REGISTRY_FIXTURE'])\n"
    )
    out_cases = []
    for case in cases:
        home = root / ("home-" + re.sub(r"[^a-z0-9]+", "-", case["name"].lower()))
        if home.exists():
            shutil.rmtree(home)
        (home / ".claude" / "projects" / "proj").mkdir(parents=True)
        for transcript in case["transcripts"]:
            path = home / ".claude" / "projects" / "proj" / (transcript["sid"] + ".jsonl")
            path.write_text(transcript["content"])
            os.utime(path, (transcript["mtime"], transcript["mtime"]))
        env = dict(os.environ)
        env["HOME"] = str(home)
        env["SESSION_LIVENESS_STUB"] = str(stub)
        env["SESSION_REGISTRY_FIXTURE"] = json.dumps(case["registry"])
        env["SESSION_ACTIVITY_NOW"] = str(case["now"])
        env.pop("SESSION_ACTIVITY_STATE", None)
        state_path = None
        if case.get("state_path") is not None:
            state_path = home / case["state_path"]
            state_path.parent.mkdir(parents=True, exist_ok=True)
            if case.get("state") is not None:
                state_path.write_text(json.dumps(case["state"]))
        if state_path is not None:
            env["SESSION_ACTIVITY_STATE"] = str(state_path)
        proc = subprocess.run(
            [sys.executable, str(patched), *case["argv"]],
            capture_output=True, text=True, env=env,
        )
        effective_state = state_path
        if effective_state is None:
            effective_state = home / ".claude" / "state" / "session-activity" / "watching.json"
        state_after = None
        if effective_state.exists():
            state_after = effective_state.read_text()
        out_cases.append({
            **case,
            "stdout": proc.stdout,
            "stderr": proc.stderr,
            "exit": proc.returncode,
            "state_after": state_after,
        })
    return out_cases


def main():
    if not SCRIPT.exists():
        raise SystemExit(f"missing {SCRIPT}")
    watching = "🟡 WAITING\n   What:     watch\n   Done?:    n/a\n⏰ Ends: PR watch (pr-watch)"
    watching2 = "🟡 WAITING\n   What:     re-arm\n⏰ Ends: PR watch (pr-watch)"
    mixed_registry = [
        {"sessionId": "w1", "status": "busy", "name": "Worker One"},
        {"sessionId": "l1", "status": "busy", "name": "Light One"},
        {"sessionId": "g1", "status": "waiting", "name": "Gated Waiting"},
        {"sessionId": "g2", "status": "shell", "name": "Gated You"},
        {"sessionId": "s1", "status": "shell", "name": "Watching One"},
        {"sessionId": "s2", "status": "shell", "name": "Persisted Watch"},
        {"sessionId": "s3", "status": "shell", "name": "Ended By Activity"},
        {"sessionId": "s4", "status": "shell", "name": "Unclassified Shell"},
        {"sessionId": "i1", "status": "idle", "name": "Idle One"},
        {"sessionId": "i2", "status": "idle", "name": "drill-work-1"},
        {"sessionId": "i3", "status": "idle", "name": "claude-7c"},
        {"sessionId": "i4", "status": "idle", "name": "claude-wrapper-52"},
        {"sessionId": "i5", "status": "idle", "name": "The Supervisor Runs in Go Inside claude-wrapper, and Keeps Working On The Fleet Every Day"},
        {"sessionId": "u1", "status": "idle", "name": "⚙ Manager — Nonascii Name"},
        {"sessionId": "u2", "status": "busy", "name": "Unknown Plain"},
    ]
    mixed_transcripts = [
        {
            "sid": "w1", "mtime": NOW - 30,
            "content": "\n".join(
                rec(14 - i, text="working", out_tok=100) for i in range(6)
            ) + "\n" + rec(1, text="🟢 ACTIVE · 1 running (build) · nothing needed", out_tok=5) + "\n",
        },
        {
            "sid": "l1", "mtime": NOW - 600,
            "content": "\n".join([
                rec(10, text="light", out_tok=50),
                rec(5, text="still light", out_tok=50),
            ]) + "\n",
        },
        {
            "sid": "g1", "mtime": NOW - 900,
            "content": rec(30, text="older than window", out_tok=7) + "\n",
        },
        {
            "sid": "g2", "mtime": NOW - 60,
            "content": rec(20, text="did work\n\n👤 You: pick — 1. a · 2. b", out_tok=12) + "\n",
        },
        {
            "sid": "s1", "mtime": NOW - 120,
            "content": "\n".join([
                rec(30, text=watching),
                rec(20, text=watching2),
            ]) + "\n",
        },
        {
            "sid": "s2", "mtime": NOW - 180,
            "content": rec(20, text=watching2) + "\n",
        },
        {
            "sid": "s3", "mtime": NOW - 240,
            "content": rec(20, text="doing work") + "\n",
        },
        {
            "sid": "s4", "mtime": NOW - 300,
            "content": rec(20, text="no panel here", out_tok=3) + "\n",
        },
        {
            "sid": "i1", "mtime": NOW - 420,
            "content": rec(60, text="old work", out_tok=9) + "\n",
        },
        {
            "sid": "i2", "mtime": NOW - 480,
            "content": '{"type":"user","timestamp":"' + iso(3) + '","message":{"content":"hello"}}\n',
        },
    ]
    mixed_state = {
        "s2": iso(40),
        "s3": iso(30),
        "u1": iso(12),
    }
    cases = [
        {
            "name": "mixed buckets (json)",
            "argv": ["--json"],
            "now": NOW,
            "registry": mixed_registry,
            "transcripts": mixed_transcripts,
            "state_path": "state/watching.json",
            "state": mixed_state,
        },
        {
            "name": "mixed buckets (text)",
            "argv": [],
            "now": NOW,
            "registry": mixed_registry,
            "transcripts": mixed_transcripts,
            "state_path": "state/watching.json",
            "state": mixed_state,
        },
        {
            "name": "window-min 5 (json)",
            "argv": ["--json", "--window-min", "5"],
            "now": NOW,
            "registry": [
                {"sessionId": "a1", "status": "busy", "name": "Window One"},
            ],
            "transcripts": [{
                "sid": "a1", "mtime": NOW - 10,
                "content": "\n".join([
                    rec(10, text="old", out_tok=100),
                    rec(4, text="new", out_tok=40),
                    rec(1, text="newer", out_tok=2),
                ]) + "\n",
            }],
            "state_path": "state/watching.json",
            "state": None,
        },
        {
            "name": "empty registry (json)",
            "argv": ["--json"],
            "now": NOW,
            "registry": [],
            "transcripts": [],
            "state_path": "state/watching.json",
            "state": None,
        },
        {
            "name": "default state path under HOME",
            "argv": ["--json"],
            "now": NOW,
            "registry": [
                {"sessionId": "d1", "status": "shell", "name": "Default State"},
            ],
            "transcripts": [{
                "sid": "d1", "mtime": NOW - 60,
                "content": rec(20, text=watching2) + "\n",
            }],
            "state_path": None,
            "state": None,
        },
    ]
    result = {
        "captured_from": "session-activity.py",
        "cases": world(cases),
    }
    OUT.write_text(json.dumps(result, indent=1, ensure_ascii=False) + "\n")
    print(f"wrote {OUT} with {len(result['cases'])} cases")


if __name__ == "__main__":
    main()
