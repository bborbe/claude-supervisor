#!/usr/bin/env python3
"""Capture the parity fixture for `escalation-manager` from the PYTHON, before deletion.

`escalation-manager.py` resolves one task title to the manager that owns it, through
`fleet-board.py`'s grouping (`build_grouping` + `manager_on_chain`). Its inputs are
live reads — the session registry, the vault index, the colour census, the sweep-gate
loop slugs and the task index — so every case materialises a self-contained tree and
pins the env that points at it:

  * `HOME`                      — the home-relative `.claude/sessions` and
                                  `.claude/projects` dirs for the colour census (the Go
                                  `fleet-colours` subcommand reads the home-relative
                                  defaults, not an env override)
  * `SESSIONS_DIR`              — the registry, read by both `registry_records()` and
                                  the colour census
  * `PROJECTS_DIR`              — the transcript root the Go census reads
  * `OBSIDIAN_DIR`              — the vault root (`23 Topics`, `24 Goals`, `25 Tasks`)
  * `MANAGER_LIVENESS_STATE_DIR`— the sweep-gate dir whose `*.cadence` files are the
                                  loop slugs
  * `CLAUDE_WRAPPER_BIN`        — a shim answering `fleet-colours --json` from the same
                                  transcripts the Go census reads
  * `PATH`                      — a `vault-cli` shim answering `[]`, so both sides fall
                                  back to the probe dirs rather than the host's config

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch26.py

Writes testdata/cmdhelpers/escalation_manager.json. The fixture is the oracle and is
never regenerated from the Go.
"""
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "escalation-manager.py"
OUT = REPO / "testdata" / "cmdhelpers" / "escalation_manager.json"
SOURCE_REVISION = "def2fc2ed"
TZ = "Europe/Berlin"

SID_GOAL_MGR = "11111111-1111-1111-1111-111111111111"
SID_TOPIC_MGR = "22222222-2222-2222-2222-222222222222"
SID_WIDGET_TOPIC_MGR = "33333333-3333-3333-3333-333333333333"
SID_PLANT_MGR = "44444444-4444-4444-4444-444444444444"
SID_WORKER = "55555555-5555-5555-5555-555555555555"
SID_CAFE_MGR = "66666666-6666-6666-6666-666666666666"


def write(path, body, mode=0o644):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(body)
    os.chmod(path, mode)


def registry_record(sid, name, colour):
    return {
        "sessionId": sid,
        "pid": 999999,
        "status": "busy",
        "name": name,
        "cwd": "/tmp/fixture",
        "agentColor": colour,
    }


def transcript(colour):
    return json.dumps({"type": "agent-color", "agentColor": colour}) + "\n"


def topic_page(goal_links):
    body = "---\npage_type: topic\n---\nTags: [[Topic]]\n\n---\n\n## Goals\n\n"
    for link in goal_links:
        body += "- [[%s]]\n" % link
    return body


def goal_page():
    return "---\npage_type: goal\nstatus: in_progress\n---\n\n# Goal\n\nFixture goal.\n"


def task_page(goals=(), managed_by=(), session_id=None):
    front = "---\nstatus: in_progress\n"
    if session_id:
        front += "claude_session_id: %s\n" % session_id
    if goals:
        front += "goals:\n" + "".join("  - '[[%s]]'\n" % g for g in goals)
    if managed_by:
        front += "managed_by:\n" + "".join("  - '[[%s]]'\n" % m for m in managed_by)
    front += "---\n\nbody\n"
    return front


REGISTRY = [
    registry_record(SID_GOAL_MGR, "Ship the Widget Manager", "orange"),
    registry_record(SID_TOPIC_MGR, "Metrics Review Manager", "orange"),
    registry_record(SID_WIDGET_TOPIC_MGR, "Widget Programme Manager", "orange"),
    registry_record(SID_PLANT_MGR, "Plant Care Manager", "orange"),
    registry_record(SID_CAFE_MGR, "Café Goal Manager", "orange"),
    registry_record(SID_WORKER, "some worker", "green"),
]

TOPICS = {
    "Widget Programme": ["Ship the Widget"],
    "Metrics Review": ["Report the Metric"],
    "Plant Care": ["Water the Plants"],
}

GOALS = ["Ship the Widget", "Report the Metric", "Café Goal"]

TASKS = {
    "Fix the Gizmo": task_page(goals=["Ship the Widget"], session_id=SID_WORKER),
    "Measure the Metric": task_page(goals=["Report the Metric"]),
    "Tend the Garden": task_page(managed_by=["Widget Programme"]),
    "Water the Plants": task_page(),
    "Unmanaged Chore": task_page(),
    "Tend the Café": task_page(goals=["Café Goal"]),
}


def build_tree(root, registry, topics, goals, tasks):
    home = os.path.join(root, "home")
    sessions = os.path.join(home, ".claude", "sessions")
    projects = os.path.join(home, ".claude", "projects")
    project_dir = os.path.join(projects, "fixture")
    obsidian = os.path.join(root, "obsidian")
    vault = os.path.join(obsidian, "vault-a")
    sweep = os.path.join(root, "sweep-gate")
    bins = os.path.join(root, "bin")

    colour_rows = []
    for rec in registry:
        sid = rec["sessionId"]
        write(os.path.join(sessions, sid + ".json"), json.dumps(rec) + "\n")
        write(os.path.join(project_dir, sid + ".jsonl"), transcript(rec["agentColor"]))
        colour_rows.append({"session_id": sid, "colour": rec["agentColor"]})

    for title, links in topics.items():
        write(os.path.join(vault, "23 Topics", title + ".md"), topic_page(links))
    for title in goals:
        write(os.path.join(vault, "24 Goals", title + ".md"), goal_page())
    for title, body in tasks.items():
        write(os.path.join(vault, "25 Tasks", title + ".md"), body)

    os.makedirs(sweep, exist_ok=True)

    write(
        os.path.join(bins, "claude-wrapper"),
        "#!/bin/sh\ncat <<'EOF'\n%s\nEOF\n"
        % json.dumps({"sessions": colour_rows}),
        0o755,
    )
    write(os.path.join(bins, "vault-cli"), "#!/bin/sh\nprintf '[]\\n'\n", 0o755)

    env = dict(os.environ)
    env["HOME"] = home
    env["SESSIONS_DIR"] = sessions
    env["PROJECTS_DIR"] = projects
    env["OBSIDIAN_DIR"] = obsidian
    env["MANAGER_LIVENESS_STATE_DIR"] = sweep
    env["CLAUDE_WRAPPER_BIN"] = os.path.join(bins, "claude-wrapper")
    env["TZ"] = TZ
    env["PATH"] = bins + os.pathsep + env.get("PATH", "")
    return env


def snapshot(root):
    tree = {}
    for directory, _subdirs, names in os.walk(root):
        for name in sorted(names):
            path = os.path.join(directory, name)
            with open(path, encoding="utf-8", errors="replace") as handle:
                tree[os.path.relpath(path, root)] = handle.read()
    return tree


def run(script, root, env, argv):
    proc = subprocess.run(
        [sys.executable, str(script)] + argv,
        capture_output=True,
        text=True,
        cwd=root,
        env=env,
        check=False,
    )
    return {
        "stdout": proc.stdout.replace(root, "<ROOT>"),
        "stderr": proc.stderr.replace(root, "<ROOT>"),
        "exit": proc.returncode,
    }


def case(script, name, argv, registry=None, tasks=None, sessions_dir_override=None):
    root = pathlib.Path(tempfile.mkdtemp(prefix="escalation-manager-"))
    try:
        env = build_tree(
            str(root),
            registry if registry is not None else REGISTRY,
            TOPICS,
            GOALS,
            tasks if tasks is not None else TASKS,
        )
        if sessions_dir_override is not None:
            env["SESSIONS_DIR"] = os.path.join(str(root), sessions_dir_override)
        record = {"name": name, "argv": argv}
        record.update(run(script, str(root), env, argv))
        record["env"] = {
            "HOME": env["HOME"].replace(str(root), "<ROOT>"),
            "SESSIONS_DIR": env["SESSIONS_DIR"].replace(str(root), "<ROOT>"),
            "PROJECTS_DIR": env["PROJECTS_DIR"].replace(str(root), "<ROOT>"),
            "OBSIDIAN_DIR": env["OBSIDIAN_DIR"].replace(str(root), "<ROOT>"),
            "MANAGER_LIVENESS_STATE_DIR": env["MANAGER_LIVENESS_STATE_DIR"].replace(
                str(root), "<ROOT>"
            ),
            "CLAUDE_WRAPPER_BIN": env["CLAUDE_WRAPPER_BIN"].replace(str(root), "<ROOT>"),
            "TZ": env["TZ"],
        }
        record["files"] = snapshot(str(root))
        return record
    finally:
        shutil.rmtree(root, True)


def main():
    if not SCRIPT.is_file():
        raise SystemExit("capture: %s does not exist" % SCRIPT)
    cases = []

    def one(name, argv, **kwargs):
        cases.append(case(SCRIPT, name, argv, **kwargs))

    one("chain — goal manager", ["Fix the Gizmo"])
    one("chain — goal manager (json)", ["--json", "Fix the Gizmo"])
    one("chain — goal manager (json, non-ASCII name)", ["--json", "Tend the Café"])
    one("chain — abbreviated --json", ["--js", "Fix the Gizmo"])
    one("--json with explicit argument (usage)", ["--json=true", "Fix the Gizmo"])
    one("chain — topic manager", ["Measure the Metric"])
    one("chain — managed_by", ["Tend the Garden"])
    one("chain — task own topic", ["Water the Plants"])
    one("fleet fallback", ["Unmanaged Chore"])
    one("fleet fallback (json)", ["--json", "Unmanaged Chore"])
    one("unknown title", ["No Such Task"])
    one("registry unreadable", ["Fix the Gizmo"], sessions_dir_override="absent-sessions")
    one("missing title (usage)", [])
    one("unknown flag (usage)", ["--bogus", "Fix the Gizmo"])
    one("extra positional (usage)", ["Fix the Gizmo", "extra"])

    payload = {
        "source_revision": SOURCE_REVISION,
        "script": "scripts/escalation-manager.py",
        "note": "Oracle captured from the Python before deletion. Never regenerate from the Go.",
        "tz": TZ,
        "env": {
            "HOME": "<ROOT>/home",
            "SESSIONS_DIR": "<ROOT>/home/.claude/sessions",
            "PROJECTS_DIR": "<ROOT>/home/.claude/projects",
            "OBSIDIAN_DIR": "<ROOT>/obsidian",
            "MANAGER_LIVENESS_STATE_DIR": "<ROOT>/sweep-gate",
            "CLAUDE_WRAPPER_BIN": "<ROOT>/bin/claude-wrapper",
            "TZ": TZ,
            "PATH": "<ROOT>/bin:<host PATH>",
        },
        "cases": cases,
    }
    OUT.parent.mkdir(parents=True, exist_ok=True)
    with open(OUT, "w", encoding="utf-8") as handle:
        # Compact, not indented: the fixture is machine-read (as round_readings_channel.json
        # is), and a pretty-printed 12-case tree costs ~520 lines against the 1200-line PR
        # size gate.
        json.dump(payload, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %s (%d cases)" % (OUT, len(cases)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
