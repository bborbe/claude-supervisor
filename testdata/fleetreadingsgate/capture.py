#!/usr/bin/env python3
"""Capture `scripts/fleet-readings-gate.py`'s CLI behaviour into `fixtures.json`.
Run before the Python is ported and deleted. Each case materialises a self-contained
tree (a temp HOME, vault and state stores), copies the real script into a temp
`scripts/` dir beside a fake `liveness-oracle.py` sibling, and runs it through its
real CLI with a fake `claude-wrapper` shim on `CLAUDE_WRAPPER_BIN`. The shim answers
the non-deterministic subcommands (`liveness-oracle`, `worker-sessions`,
`worker-target`, `service-guard`, and a failing `plugin-version-census`) itself and
delegates the deterministic ones (`manager-predispatch --api`, `next-focus`,
`flag-provenance --batch`, `manager-liveness --state`, `plugin-version-census`) to a
claude-wrapper built from this tree.
Every case records argv (with `<ROOT>` placeholders), the tree's files, the env it
ran under, and each step's byte-exact stdout, stderr, exit code and the digest the
step left in the state store.
Usage (from the repo root, against a tree that still carries the Python script):
    python3 testdata/fleetreadingsgate/capture.py
"""
import json
import os
import shutil
import subprocess
import sys
import tempfile
HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "fleet-readings-gate.py")
OUT = os.path.join(HERE, "fixtures.json")
SOURCE_REVISION = "bda4163ae"
TZ = "Europe/Berlin"
NOW = "2026-12-10T12:00:00Z"
PATH = "/usr/bin:/bin:/usr/sbin:/sbin"
SHIM = """#!/bin/sh
case "$1" in
  liveness-oracle)
    printf '%s\\n' "${FIXTURE_LIVENESS_JSON:-[]}"
    exit 0
    ;;
  worker-sessions)
    printf '%s\\n' "${FIXTURE_LIVE_COUNT:-2}"
    exit 0
    ;;
  worker-target)
    printf '%s\\n' "${FIXTURE_TARGET:-6}"
    exit 0
    ;;
  plugin-version-census)
    if [ -n "${FIXTURE_PLUGIN_CENSUS_FAIL:-}" ]; then
      printf '%s\\n' "${FIXTURE_PLUGIN_CENSUS_FAIL}" >&2
      exit 1
    fi
    ;;
  service-guard)
    if [ -n "${FIXTURE_SERVICE_GUARD_JSON:-}" ]; then
      printf '%s\\n' "${FIXTURE_SERVICE_GUARD_JSON}"
      exit "${FIXTURE_SERVICE_GUARD_EXIT:-0}"
    fi
    ;;
esac
exec "$FIXTURE_REAL_WRAPPER" "$@"
"""
FAKE_ORACLE = """#!/usr/bin/env python3
import os, sys
sys.stdout.write(os.environ.get("FIXTURE_LIVENESS_JSON", "[]") + "\\n")
sys.exit(0)
"""
TASK_A = """---
status: in_progress
phase: execution
claude_session_id: "sid"
approved_at: 2026-12-10T11:50:00Z
---
Tags: [[Task]]
---
Body text.
"""
TASK_B = """---
status: in_progress
phase: planning
defer_date: 2026-12-20
---
Tags: [[Task]]
---
Body text.
"""
GOAL_G = """---
status: in_progress
defer_date: 2020-01-01
---
Body
"""
TOPIC_T = """---
page_type: topic
status: in_progress
---
## Goals
[[G]]
"""
OBJECTIVE_O = """---
stated_share: "35.0%"
---
"""
PLAN_WEEKLY = "## Plan\nA\n"
RICH_FILES = {
    "vault/25 Tasks/A Row.md": TASK_A,
    "vault/25 Tasks/B Row.md": TASK_B,
    "vault/24 Goals/G.md": GOAL_G,
    "vault/23 Topics/T.md": TOPIC_T,
    "vault/22 Objectives/O.md": OBJECTIVE_O,
    "vault/60 Periodic Notes/Weekly/2026-W50.md": PLAN_WEEKLY,
    "home/.local/state/claude-supervisor/sweep-gate/goal--g.cadence": "900\n",
    "home/.local/state/claude-supervisor/sweep-gate/goal--g.session": "sid\n",
    "home/.claude/plugins/installed_plugins.json": json.dumps(
        {"plugins": {"supervisor@claude-supervisor": [
            {"installPath": "/x/cache/claude-supervisor/supervisor/0.442.1"}]}}
    ),
    "home/.claude/plugins/cache/claude-supervisor/supervisor/0.442.1/.in_use/99": "",
    "home/.claude/sessions/1.json": json.dumps(
        {"sessionId": "sid", "pid": 99, "entrypoint": "sdk-cli"}
    ),
    "home/.claude/state/next-focus-dismissed/x.json": "{}\n",
    "home/.local/state/claude-supervisor/keeper-census/episodes.json": json.dumps(
        {"red": {"since": 1796900000.0, "item": "card-1", "day": 0}}
    ),
}
BASE_FILES = {"vault/25 Tasks/A Row.md": TASK_A}
RICH_ENV = {
    "FIXTURE_LIVENESS_JSON": json.dumps(
        [{"sessionId": "sid", "pid": 99, "degraded": False}]
    ),
}
def write_file(root, rel, content, mode=0o644):
    path = os.path.join(root, rel)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(content)
    os.chmod(path, mode)
def snapshot(root):
    tree = {}
    for directory, _subdirs, names in os.walk(root):
        for name in sorted(names):
            path = os.path.join(directory, name)
            rel = os.path.relpath(path, root)
            if rel.startswith("scripts" + os.sep) or rel.startswith("bin" + os.sep):
                continue
            with open(path, encoding="utf-8", errors="replace") as handle:
                tree[rel] = handle.read()
    return tree
def state_digest(root, state_rel):
    for suffix in (".pending", ""):
        path = os.path.join(root, state_rel + suffix)
        try:
            with open(path, encoding="utf-8") as handle:
                data = json.load(handle)
        except (OSError, ValueError):
            continue
        if isinstance(data, dict) and isinstance(data.get("digest"), str):
            return data["digest"]
    return None
def build_env(root, real_wrapper, extra):
    env = {
        "HOME": os.path.join(root, "home"),
        "XDG_STATE_HOME": os.path.join(root, "home", ".local", "state"),
        "TZ": TZ,
        "PATH": PATH,
        "CLAUDE_WRAPPER_BIN": os.path.join(root, "bin", "claude-wrapper"),
        "FIXTURE_REAL_WRAPPER": real_wrapper,
    }
    env.update(extra)
    return env
def recorded_env(env, root, real_wrapper):
    out = {}
    for key in sorted(env):
        value = env[key]
        value = value.replace(real_wrapper, "<REAL_WRAPPER>")
        value = value.replace(root, "<ROOT>")
        out[key] = value
    return out
def case(name, files, steps, env=None, state_rel="state.json", writes=None):
    root = tempfile.mkdtemp(prefix="fleet-readings-gate-")
    real_wrapper = REAL_WRAPPER
    try:
        for rel, content in files.items():
            write_file(root, rel, content)
        write_file(root, "bin/claude-wrapper", SHIM, 0o755)
        write_file(root, "scripts/fleet-readings-gate.py", open(SCRIPT).read())
        write_file(root, "scripts/liveness-oracle.py", FAKE_ORACLE, 0o755)
        os.makedirs(os.path.join(root, "home", ".claude", "sessions"), exist_ok=True)
        os.makedirs(os.path.join(root, "vault", "25 Tasks"), exist_ok=True)
        env_full = build_env(root, real_wrapper, env or {})
        recorded = {
            "name": name,
            "argv": [list(argv) for argv in steps],
            "env": recorded_env(env_full, root, real_wrapper),
            "files": snapshot(root),
            "state_rel": state_rel,
            "writes_after_step": writes or [],
            "steps": [],
        }
        for index, argv in enumerate(steps):
            proc = subprocess.run(
                [sys.executable, os.path.join(root, "scripts", "fleet-readings-gate.py")]
                + [arg.replace("<ROOT>", root) for arg in argv],
                cwd=root,
                env=env_full,
                capture_output=True,
                text=True,
                check=False,
            )
            recorded["steps"].append({
                "stdout": proc.stdout.replace(root, "<ROOT>"),
                "stderr": proc.stderr.replace(root, "<ROOT>"),
                "exit": proc.returncode,
                "digest": state_digest(root, state_rel),
            })
            for write in recorded["writes_after_step"]:
                if write["after_step"] != index:
                    continue
                content = write["content"]
                digest = state_digest(root, state_rel)
                content = content.replace("<DIGEST>", digest or "")
                write_file(root, write["path"], content)
        return recorded
    finally:
        shutil.rmtree(root, True)
def check_argv(extra=None):
    argv = [
        "--tasks-dir", "<ROOT>/vault/25 Tasks",
        "--vault", "<ROOT>/vault",
        "--state", "<ROOT>/state.json",
        "--now", NOW,
    ]
    return argv + (extra or [])
def main():
    global REAL_WRAPPER
    if not os.path.isfile(SCRIPT):
        raise SystemExit("capture: %s does not exist" % SCRIPT)
    build_dir = tempfile.mkdtemp(prefix="fleet-readings-gate-wrapper-")
    REAL_WRAPPER = os.path.join(build_dir, "claude-wrapper")
    subprocess.run(["go", "build", "-o", REAL_WRAPPER, "."], cwd=REPO, check=True)
    cases = []
    cases.append(case("first-run-change", BASE_FILES, [check_argv()]))
    cases.append(case("saved-then-nochange", BASE_FILES, [
        check_argv(), check_argv(["--save"]), check_argv(),
    ]))
    cases.append(case("frozen-crossing", BASE_FILES, [
        check_argv(), check_argv(["--save"]), check_argv(["--frozen-crossing"]),
    ]))
    cases.append(case("rich-inputs-then-nochange", RICH_FILES, [
        check_argv(), check_argv(["--save"]), check_argv(),
    ], env=RICH_ENV))
    cases.append(case("local-day-boundary", RICH_FILES, [
        [
            "--tasks-dir", "<ROOT>/vault/25 Tasks",
            "--vault", "<ROOT>/vault",
            "--state", "<ROOT>/state.json",
            "--now", "2026-12-10T23:30:00Z",
        ],
    ], env=RICH_ENV))
    cases.append(case("session-keyed-state", BASE_FILES, [
        [
            "--tasks-dir", "<ROOT>/vault/25 Tasks",
            "--vault", "<ROOT>/vault",
            "--session", "abcd",
            "--now", NOW,
        ],
    ], state_rel="home/.local/state/claude-supervisor/fleet-readings/fleet-abcd.json"))
    cases.append(case("legacy-digest-fallback", BASE_FILES, [
        ["--tasks-dir", "<ROOT>/vault/25 Tasks", "--vault", "<ROOT>/vault", "--session", "abcd", "--now", NOW],
        ["--tasks-dir", "<ROOT>/vault/25 Tasks", "--vault", "<ROOT>/vault", "--session", "abcd", "--now", NOW],
    ], state_rel="home/.local/state/claude-supervisor/fleet-readings/fleet-abcd.json", writes=[{
        "after_step": 0,
        "path": "home/.claude/state/fleet-readings/fleet-abcd.json",
        "content": json.dumps({"digest": "<DIGEST>", "basis": "1 terms"}) + "\n",
    }]))
    cases.append(case("save-with-no-pending", BASE_FILES, [check_argv(["--save"])]))
    cases.append(case("stale-pending", dict(BASE_FILES, **{
        "state.json": json.dumps({"digest": "deadbeef", "basis": "1 terms"}) + "\n",
        "state.json.pending": json.dumps({
            "digest": "deadbeef", "checked_at": "2020-01-01T00:00:00+00:00",
        }) + "\n",
    }), [check_argv(["--save"])]))
    cases.append(case("missing-tasks-dir", BASE_FILES, [[
        "--tasks-dir", "<ROOT>/missing",
        "--state", "<ROOT>/state.json",
    ]]))
    cases.append(case("bad-now", BASE_FILES, [[
        "--tasks-dir", "<ROOT>/vault/25 Tasks",
        "--state", "<ROOT>/state.json",
        "--now", "not-a-date",
    ]]))
    cases.append(case("unwritable-pending", dict(BASE_FILES, **{
        "blocker": "not a directory\n",
    }), [[
        "--tasks-dir", "<ROOT>/vault/25 Tasks",
        "--vault", "<ROOT>/vault",
        "--state", "<ROOT>/blocker/state.json",
        "--now", NOW,
    ]]))
    cases.append(case("refused-collect", BASE_FILES, [check_argv()], env={
        "FIXTURE_PLUGIN_CENSUS_FAIL": "boom",
    }))
    cases.append(case("service-config-refused", dict(BASE_FILES, **{
        "home/.claude/state/service-guard.json": json.dumps(
            [{"label": "svc", "vault": "v", "task": "T"}]
        ),
    }), [check_argv()], env={
        "FIXTURE_SERVICE_GUARD_JSON": json.dumps({"error": "bad config"}),
        "FIXTURE_SERVICE_GUARD_EXIT": "1",
    }))
    cases.append(case("service-terms", dict(BASE_FILES, **{
        "home/.claude/state/service-guard.json": json.dumps(
            [{"label": "svc", "vault": "v", "task": "T"}]
        ),
    }), [check_argv()], env={
        "FIXTURE_SERVICE_GUARD_JSON": json.dumps({
            "readings": [{"label": "svc", "state": "OK"}], "outcomes": [],
        }),
    }))
    cases.append(case("task-defer-change-nochange", BASE_FILES, [
        check_argv(), check_argv(["--save"]), check_argv(),
    ], writes=[{
        "after_step": 1,
        "path": "vault/25 Tasks/A Row.md",
        "content": TASK_A.replace("approved_at: 2026-12-10T11:50:00Z",
                                  "approved_at: 2026-12-10T11:50:00Z\ndefer_date: 2026-12-25"),
    }]))
    cases.append(case("alerts-script", dict(BASE_FILES, **{
        "alerts.sh": "#!/bin/bash\necho \"Total active alerts: 1\"\necho \"ALERT foo\"\n",
    }), [[
        "--tasks-dir", "<ROOT>/vault/25 Tasks",
        "--vault", "<ROOT>/vault",
        "--state", "<ROOT>/state.json",
        "--alerts-script", "<ROOT>/alerts.sh",
        "--now", NOW,
    ]]))
    cases.append(case("default-vault-from-tasks-dir", BASE_FILES, [[
        "--tasks-dir", "<ROOT>/vault/25 Tasks",
        "--state", "<ROOT>/state.json",
        "--now", NOW,
    ]]))
    cases.append(case("session-from-env", BASE_FILES, [[
        "--tasks-dir", "<ROOT>/vault/25 Tasks",
        "--vault", "<ROOT>/vault",
        "--now", NOW,
    ]], env={"CLAUDE_CODE_SESSION_ID": "envsess"},
        state_rel="home/.local/state/claude-supervisor/fleet-readings/fleet-envsess.json"))
    cases.append(case("argparse-unknown-flag", BASE_FILES, [[
        "--tasks-dir", "<ROOT>/vault/25 Tasks", "--bogus",
    ]]))
    cases.append(case("argparse-missing-tasks-dir", BASE_FILES, [[]]))
    cases.append(case("help", BASE_FILES, [["--help"]]))
    payload = {
        "source_revision": SOURCE_REVISION,
        "script": "scripts/fleet-readings-gate.py",
        "note": "Oracle captured from the Python before deletion. Never regenerate from the Go.",
        "tz": TZ,
        "shim": SHIM,
        "cases": cases,
    }
    with open(OUT, "w", encoding="utf-8") as handle:
        # Compact, not indented: the fixture is machine-read, and a pretty-printed
        # 22-case tree costs ~970 lines against the reviewer's 2500-addition size gate.
        json.dump(payload, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    for item in cases:
        steps = " ".join("exit=%d" % step["exit"] for step in item["steps"])
        print("%-28s %s" % (item["name"], steps))
    print("wrote %s (%d cases)" % (OUT, len(cases)))
    shutil.rmtree(build_dir, True)
    return 0
if __name__ == "__main__":
    sys.exit(main())
