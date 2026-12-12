#!/usr/bin/env python3
"""Capture the parity fixture for `unarmed-goals` from the PYTHON, before it is deleted.

The fixture is the oracle: the Go test replays these cases and is never allowed to
regenerate them from the Go side, which would make the comparison self-referential.

Two instruments are stubbed so the capture is deterministic:

  * the session registry — seeded with records whose pid is this process, so the
    oracle's `alive` derivation has something real to prove;
  * `manager-liveness` — a shell stub answering `--state` per subject, so the
    UNARMED / STALE distinction is the fixture's, not the machine's.

Each case records the LIVE RECORDS the oracle returned and the STATE verdicts the
stub was asked for. The Go test feeds those straight into its dependency seams, so
it never execs anything and never reads a registry of its own.

Usage: python3 testdata/cmdhelpers/capture_batch15.py > testdata/cmdhelpers/unarmed_goals.json
"""
import datetime
import json
import os
import shutil
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "unarmed-goals.py")

SID1 = "11111111-1111-4111-8111-111111111111"
SID2 = "22222222-2222-4222-8222-222222222222"

PAGE = """---
status: {status}
claude_session_id: {sid}
{extra}---
"""


def page(status="in_progress", sid=SID1, goals=None, topics=None, extra=""):
    block = ""
    if goals:
        block += "goals:\n" + "".join("  - \"[[%s]]\"\n" % g for g in goals)
    if topics:
        block += "topics:\n" + "".join("  - \"[[%s]]\"\n" % t for t in topics)
    block += extra
    return PAGE.format(status=status, sid=sid, extra=block)


def registry(dir_path, records):
    """Seed `*.json` identity records. The pid is ours, so `alive` is provable."""
    os.makedirs(dir_path, exist_ok=True)
    # ⚠️ `procStart` is UTC and `ps -o lstart=` is LOCAL; a raw string compare makes every
    # live session read as a mismatch. Parse local, convert, re-format.
    raw = os.popen("ps -o lstart= -p %d" % os.getpid()).read().strip()
    local = datetime.datetime.strptime(raw, "%a %b %d %H:%M:%S %Y")
    start = local.astimezone(datetime.timezone.utc).strftime("%a %b %d %H:%M:%S %Y")
    for sid, extra in records:
        body = {"sessionId": sid, "pid": os.getpid(), "procStart": start,
                "status": "busy", "name": "capture", "cwd": REPO}
        body.update(extra)
        with open(os.path.join(dir_path, sid + ".json"), "w", encoding="utf-8") as handle:
            json.dump(body, handle)


def stub_wrapper(dir_path, verdicts):
    """A `manager-liveness` stub: subject → verdict on stdout, exit 0."""
    path = os.path.join(dir_path, "claude-wrapper-stub")
    lines = ["#!/bin/sh", "# args: manager-liveness --state --branch goal --subject S --vault V"]
    lines.append('shift')  # drop the subcommand word
    lines.append('subject=""')
    lines.append('while [ $# -gt 0 ]; do')
    lines.append('  case "$1" in')
    lines.append('    --subject) subject="$2"; shift 2 ;;')
    lines.append('    *) shift ;;')
    lines.append('  esac')
    lines.append('done')
    lines.append('case "$subject" in')
    for goal, verdict in verdicts.items():
        lines.append('  "%s") printf "%s\\tdetail\\n"; exit 0 ;;' % (goal, verdict))
    lines.append('esac')
    lines.append('exit 3')
    with open(path, "w", encoding="utf-8") as handle:
        handle.write("\n".join(lines) + "\n")
    os.chmod(path, 0o755)
    return path


def build_case(name, tasks, records, verdicts, extra_args=None, registry_missing=False):
    root = tempfile.mkdtemp(prefix="unarmed-case-")
    tasks_dir = os.path.join(root, "25 Tasks")
    os.makedirs(tasks_dir, exist_ok=True)
    for filename, body in tasks.items():
        with open(os.path.join(tasks_dir, filename), "w", encoding="utf-8") as handle:
            handle.write(body)
    reg = os.path.join(root, "registry")
    if registry_missing:
        # A FILE where a directory is expected: `isdir` is False, so the read is None.
        with open(reg, "w", encoding="utf-8") as handle:
            handle.write("x")
    else:
        registry(reg, records)
    wrapper = stub_wrapper(root, verdicts)
    args = ["--vault", root, "--tasks-dir", tasks_dir, "--registry-dir", reg]
    args += extra_args or []
    env = dict(os.environ)
    env["CLAUDE_WRAPPER_BIN"] = wrapper
    proc = subprocess.run(
        [sys.executable, SCRIPT] + args, capture_output=True, text=True, env=env,
    )
    live = []
    if not registry_missing:
        oracle = subprocess.run(
            [sys.executable, os.path.join(REPO, "scripts", "liveness-oracle.py"),
             "--list", "--json", "--dir", reg],
            capture_output=True, text=True, env=env,
        )
        if oracle.returncode == 0:
            try:
                # The oracle merges the machine's LIVE endpoint rows with the seeded
                # registry. Only the seeded ids can ever match a task in this temp tree,
                # so the rest is machine state and must not enter the fixture.
                seeded = {sid.lower() for sid, _ in records}
                # ⚠️ Projected to the two fields the port actually reads. The oracle's
                # record carries a dozen more (pid, status, cwd, degraded, …), and storing
                # them would imply a consumption that does not exist — the Go seam decodes
                # `sessionId` and `alive` and nothing else.
                live = [{"sessionId": row.get("sessionId"), "alive": row.get("alive")}
                        for row in json.loads(oracle.stdout)
                        if (row.get("sessionId") or "").lower() in seeded]
            except ValueError:
                live = []
    case = {
        "name": name,
        "args": [arg.replace(root, "<ROOT>") for arg in args],
        "tasks": tasks,
        "registry_missing": registry_missing,
        "live": live,
        "state": verdicts,
        "stdout": proc.stdout.replace(root, "<ROOT>"),
        "stderr": proc.stderr.replace(root, "<ROOT>"),
        "exit": proc.returncode,
    }
    shutil.rmtree(root, ignore_errors=True)
    return case


CASES = []


def case(*args, **kwargs):
    CASES.append(build_case(*args, **kwargs))


case(
    "one unarmed goal with one live session",
    {"Task A.md": page(goals=["Goal One"])},
    [(SID1, {})],
    {"Goal One": "UNARMED"},
)
case(
    "two tasks on one goal, one session",
    {"Task A.md": page(goals=["Goal One"]), "Task B.md": page(goals=["Goal One"])},
    [(SID1, {})],
    {"Goal One": "UNARMED"},
)
case(
    "a goal with a record is not reported",
    {"Task A.md": page(goals=["Goal One"])},
    [(SID1, {})],
    {"Goal One": "STALE"},
)
case(
    "a goal with no live session is not reported",
    {"Task A.md": page(goals=["Goal One"], sid=SID2)},
    [(SID1, {})],
    {"Goal One": "UNARMED"},
)
case(
    "a completed task is skipped",
    {"Task A.md": page(status="completed", goals=["Goal One"])},
    [(SID1, {})],
    {"Goal One": "UNARMED"},
)
case(
    "a task with neither goals nor topics is no-subject",
    {"Task A.md": page()},
    [(SID1, {})],
    {},
)
case(
    "a task with topics but no goals is not reported",
    {"Task A.md": page(topics=["Topic One"])},
    [(SID1, {})],
    {},
)
case(
    "a CRLF task page still parses",
    {"Task A.md": page(goals=["Goal One"]).replace("\n", "\r\n")},
    [(SID1, {})],
    {"Goal One": "UNARMED"},
)
case(
    "the first goal heads the line",
    {
        "Task A.md": page(goals=["Goal Two"]),
        "Task B.md": page(goals=["Goal One"]),
    },
    [(SID1, {})],
    {"Goal One": "UNARMED", "Goal Two": "UNARMED"},
)
case(
    "json shape",
    {"Task A.md": page(goals=["Goal One"]), "Task B.md": page()},
    [(SID1, {})],
    {"Goal One": "UNARMED"},
    extra_args=["--json"],
)
case(
    "a non-ascii goal name is escaped in json",
    {"Task A.md": page(goals=["Ziel — Größe"])},
    [(SID1, {})],
    {"Ziel — Größe": "UNARMED"},
    extra_args=["--json"],
)
case(
    "an unreadable registry is unknown",
    {"Task A.md": page(goals=["Goal One"])},
    [],
    {},
    registry_missing=True,
)
case(
    "an empty fleet is zero",
    {"Task A.md": page(goals=["Goal One"])},
    [],
    {},
)
case(
    "a metrics_sessions id counts as live",
    {"Task A.md": page(goals=["Goal One"], sid="",
                       extra="metrics_sessions:\n  - session_id: %s\n    started_at: 2026-12-12T10:00:00+01:00\n" % SID1)},
    [(SID1, {})],
    {"Goal One": "UNARMED"},
)


def main():
    # A missing tasks dir exits before any instrument is read, so its streams are captured
    # from a real run rather than written by hand — the hand-written version put the
    # message on the wrong stream and the Go replay caught it.
    args = ["--vault", "/tmp", "--tasks-dir", "/tmp/definitely-not-here-unarmed"]
    proc = subprocess.run(
        [sys.executable, SCRIPT] + args, capture_output=True, text=True,
    )
    CASES.append({
        "name": "a missing tasks dir exits 1",
        "args": args,
        "tasks": {},
        "registry_missing": False,
        "live": [],
        "state": {},
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
    })
    json.dump(CASES, sys.stdout, indent=2, ensure_ascii=False)
    sys.stdout.write("\n")


if __name__ == "__main__":
    main()
