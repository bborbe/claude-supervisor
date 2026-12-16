#!/usr/bin/env python3
"""Capture the parity fixture for `propose-managers` from the Python, before deletion.

Every external instrument the command shells out to is replaced by a PATH shim so
the capture is hermetic: `vault-cli`, `node` (the spawn-mode cap resolver),
`python3` (answering `fleet-board.py --json` and `attention-ask.py post`) and the
wrapper binary via `CLAUDE_WRAPPER_BIN` (answering `manager-liveness --json`). Each
case records the argv, the environment, the tree BEFORE the run, and the stdout,
stderr, exit code and tree AFTER it; the Go test rebuilds the tree and replays.

The fixture is the oracle and is never regenerated from the Go.

Usage: python3 testdata/cmdhelpers/capture_batch27.py
"""
import hashlib
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / ("propose-managers" + ".py")
OUT = REPO / "testdata" / "cmdhelpers" / "propose_managers.json"
SOURCE_REVISION = "a42b05810"
TZ = "Europe/Berlin"
NOW = "2026-12-16T12:00:00+01:00"
TASK_APPROVED = "2026-10-12T09:00:00+02:00"

KEY_SLUG_RE = re.compile(r"[^a-z0-9._-]+")


def key_slug(key):
    base = KEY_SLUG_RE.sub("-", key.lower()).strip("-")
    digest = hashlib.sha256(key.encode()).hexdigest()[:8]
    return "%s-%s" % (base or "key", digest)


def write(path, body, mode=0o644):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(body)
    os.chmod(path, mode)


def task_page(goal, phase="planning", status="in_progress", approved=TASK_APPROVED):
    lines = ["---"]
    if approved is not None:
        lines.append("approved_at: %s" % approved)
    lines.append("phase: %s" % phase)
    lines.append("status: %s" % status)
    lines.append("goals:")
    lines.append("    - '[[%s]]'" % goal)
    lines.append("---")
    lines.append("Tags: [[Task]]")
    lines.append("")
    return "\n".join(lines)


def goal_page(phase="planning", priority=1):
    lines = ["---", "page_type: goal", "status: in_progress"]
    if phase is not None:
        lines.append("phase: %s" % phase)
    if priority is not None:
        lines.append("priority: %s" % priority)
    lines.append("---")
    lines.append("")
    lines.append("# Goal")
    lines.append("")
    return "\n".join(lines)


def topic_page(goals):
    body = "---\npage_type: topic\n---\nTags: [[Topic]]\n\n---\n\n## Goals\n\n"
    for goal in goals:
        body += "- [[%s]]\n" % goal
    return body


SHIMS = {
    "vault-cli": """#!/bin/sh
if [ -n "$VAULT_CLI_OUT" ] && [ -f "$VAULT_CLI_OUT" ]; then cat "$VAULT_CLI_OUT"; else printf '[]\\n'; fi
exit ${VAULT_CLI_EXIT:-0}
""",
    "node": """#!/bin/sh
if [ -f "$MANAGER_CAP_CONFIG" ]; then cat "$MANAGER_CAP_CONFIG"; else printf '{"limit":5,"hardLimit":5,"source":"default","hardSource":"default"}\\n'; fi
""",
    "python3": """#!/bin/sh
script="$1"; shift
case "$script" in
  *fleet-board.py)
    if [ -n "$FLEET_BOARD_OUT" ] && [ -f "$FLEET_BOARD_OUT" ]; then cat "$FLEET_BOARD_OUT"; fi
    exit ${FLEET_BOARD_EXIT:-0}
    ;;
  *attention-ask.py)
    if [ -n "$ATTENTION_ASK_LOG" ]; then printf '%s\\n' "$*" >> "$ATTENTION_ASK_LOG"; fi
    mode="${ATTENTION_ASK_MODE:-ok}"
    case "$mode" in
      fail) echo "refused by store" >&2; exit 3 ;;
      noid) echo "posted ok"; exit 0 ;;
      *)
        count=$(cat "$ATTENTION_ASK_COUNTER" 2>/dev/null || echo 0)
        count=$((count+1))
        echo "$count" > "$ATTENTION_ASK_COUNTER"
        printf 'ITEM_ID: id-%s\\nPOLL: poll it\\n' "$count"
        exit 0
        ;;
    esac
    ;;
esac
exit 0
""",
    "claude-wrapper": """#!/bin/sh
slug=""
while [ $# -gt 0 ]; do
  case "$1" in
    --slug) slug="$2"; shift 2 ;;
    *) shift ;;
  esac
done
if [ -n "$LIVENESS_TABLE" ] && [ -f "$LIVENESS_TABLE" ]; then
  while read -r k v; do
    if [ "$k" = "$slug" ]; then printf '{"state":"%s"}\\n' "$v"; exit 0; fi
  done < "$LIVENESS_TABLE"
fi
exit 3
""",
}


def default_env(root):
    return {
        "HOME": root + "/home",
        "XDG_CONFIG_HOME": root + "/xdg",
        "SUPERVISOR_CONFIG": root + "/config.json",
        "CLAUDE_WRAPPER_BIN": root + "/bin/claude-wrapper",
        "WORKER_MANAGER_STATE_DIR": root + "/worker-manager",
        "PROPOSE_MANAGERS_SCRIPTS_DIR": root + "/scripts",
        "VAULT_CLI_OUT": root + "/vault-cli.json",
        "FLEET_BOARD_OUT": root + "/fleet-board.json",
        "LIVENESS_TABLE": root + "/liveness.txt",
        "ATTENTION_ASK_LOG": root + "/attention-ask.log",
        "ATTENTION_ASK_COUNTER": root + "/attention-ask.count",
        "PATH": root + "/bin:/usr/bin:/bin",
        "TZ": TZ,
    }


def seed_defaults(root, env):
    os.makedirs(root + "/home", exist_ok=True)
    os.makedirs(root + "/xdg", exist_ok=True)
    os.makedirs(root + "/scripts", exist_ok=True)
    os.makedirs(root + "/server", exist_ok=True)
    os.makedirs(root + "/worker-manager", exist_ok=True)
    os.makedirs(root + "/vault-a/25 Tasks", exist_ok=True)
    os.makedirs(root + "/vault-a/24 Goals", exist_ok=True)
    os.makedirs(root + "/vault-a/23 Topics", exist_ok=True)
    for name, body in SHIMS.items():
        write(root + "/bin/" + name, body, 0o755)
    write(root + "/config.json",
          json.dumps({"limit": 5, "hardLimit": 5, "source": "config", "hardSource": "config"}))
    write(root + "/fleet-board.json", json.dumps({"sessions": []}))
    write(root + "/liveness.txt", "")
    write(root + "/vault-cli.json", json.dumps([{
        "name": "vault-a",
        "path": root + "/vault-a",
        "tasks_dir": "25 Tasks",
        "goals_dir": "24 Goals",
    }]))
    write(root + "/vault-a/24 Goals/Goal A.md", goal_page())
    write(root + "/vault-a/23 Topics/Topic A.md", topic_page(["Goal A"]))
    write(root + "/vault-a/25 Tasks/task-a1.md", task_page("Goal A"))
    write(root + "/vault-a/25 Tasks/task-a2.md", task_page("Goal A"))


def dirs(root):
    found = []
    for directory, subdirs, _names in os.walk(root):
        for name in subdirs:
            found.append(os.path.relpath(os.path.join(directory, name), root))
    return sorted(found)


def snapshot(root):
    tree = {}
    for directory, _subdirs, names in os.walk(root):
        for name in sorted(names):
            path = os.path.join(directory, name)
            rel = os.path.relpath(path, root)
            with open(path, "r", encoding="utf-8", errors="replace") as handle:
                content = handle.read().replace(root, "<ROOT>")
            tree[rel] = {"content": content, "mode": "%04o" % (os.stat(path).st_mode & 0o777)}
    return tree


def run_case(name, argv, setup=None, env_extra=None):
    root = pathlib.Path(tempfile.mkdtemp(prefix="propose-managers-")).resolve()
    root_str = str(root)
    env = default_env(root_str)
    seed_defaults(root_str, env)
    if env_extra:
        env.update(env_extra)
    if setup:
        setup(root_str, env)
    before = snapshot(root_str)
    before_dirs = dirs(root_str)
    proc = subprocess.run(
        [sys.executable, str(SCRIPT)] + [a.replace("<ROOT>", root_str) for a in argv],
        capture_output=True, text=True, cwd=root_str,
        env=dict(os.environ, **env), check=False,
    )
    after = snapshot(root_str)
    record = {
        "name": name,
        "argv": argv,
        "env": {k: v.replace(root_str, "<ROOT>") for k, v in sorted(env.items())},
        "before": before,
        "before_dirs": before_dirs,
        "stdout": proc.stdout.replace(root_str, "<ROOT>").replace(
            "propose-managers" + ".py", "propose-managers"),
        "stderr": proc.stderr.replace(root_str, "<ROOT>").replace(
            "propose-managers" + ".py", "propose-managers"),
        "exit": proc.returncode,
        "after": after,
    }
    shutil.rmtree(root_str, ignore_errors=True)
    return record


STATE = "<ROOT>/state"


def state_file(root, goal):
    return os.path.join(root, "state", key_slug("fleet-propose-manager:" + goal) + ".json")


def seed_state(goal, row_set, startability, item="id-1", key_goal=None):
    def apply(root, _env):
        payload = {
            "goal": goal,
            "vault": "vault-a",
            "dedup_key": "fleet-propose-manager:" + (key_goal or goal),
            "card_item_id": item,
            "row_set": row_set,
            "startability": startability,
            "posted_at": NOW,
        }
        write(state_file(root, goal), json.dumps(payload, indent=2) + "\n")
    return apply


def add_task(root, title, goal, phase="planning", status="in_progress", approved=TASK_APPROVED):
    write(os.path.join(root, "vault-a", "25 Tasks", title + ".md"),
          task_page(goal, phase=phase, status=status, approved=approved))


def add_goal(root, title, phase="planning", priority=1):
    write(os.path.join(root, "vault-a", "24 Goals", title + ".md"),
          goal_page(phase=phase, priority=priority))


def remove_default_tasks(root, _env):
    for name in ("task-a1.md", "task-a2.md"):
        path = os.path.join(root, "vault-a", "25 Tasks", name)
        if os.path.exists(path):
            os.remove(path)


def set_config(facts):
    def apply(root, _env):
        write(root + "/config.json", json.dumps(facts))
    return apply


def set_board(sessions):
    def apply(root, _env):
        write(root + "/fleet-board.json", json.dumps({"sessions": sessions}))
    return apply


def set_liveness(rows):
    def apply(root, _env):
        write(root + "/liveness.txt", "".join("%s %s\n" % kv for kv in rows))
    return apply


def write_registration(session_id, subject, branch, vault):
    def apply(root, _env):
        payload = {"subject": subject, "branch": branch, "vault": vault}
        write(os.path.join(root, "worker-manager", session_id + ".json"), json.dumps(payload))
    return apply


def combine(*fns):
    def apply(root, env):
        for fn in fns:
            if fn:
                fn(root, env)
    return apply


def two_goals(root, _env):
    add_goal(root, "Goal B", priority=2)
    add_task(root, "task-b1", "Goal B")
    add_task(root, "task-b2", "Goal B")


def three_goals(root, _env):
    two_goals(root, _env)
    add_goal(root, "Goal C", priority=3)
    add_task(root, "task-c1", "Goal C")
    add_task(root, "task-c2", "Goal C")


def long_goal(root, _env):
    remove_default_tasks(root, _env)
    title = "Read CDB Data Through Weldall (MVP)"
    add_goal(root, title)
    add_task(root, "task-w1", title)
    add_task(root, "task-w2", title)


def add_blank_phase_task(root, _env):
    write(os.path.join(root, "vault-a", "25 Tasks", "task-a3.md"),
          task_page("Goal A", phase='""'))


def add_todo_task(root, _env):
    add_task(root, "task-a3", "Goal A", phase="todo")


def two_vaults(root, _env):
    write(root + "/vault-cli.json", json.dumps([
        {"name": "vault-a", "path": root + "/vault-a", "tasks_dir": "25 Tasks", "goals_dir": "24 Goals"},
        {"name": "vault-b", "path": root + "/vault-b", "tasks_dir": "25 Tasks", "goals_dir": "24 Goals"},
    ]))
    write(root + "/vault-b/25 Tasks/task-b1.md", task_page("Goal A"))
    write(root + "/vault-b/25 Tasks/task-b2.md", task_page("Goal A"))
    write(root + "/vault-b/24 Goals/Goal A.md", goal_page())


def todo_goal(root, _env):
    write(root + "/vault-a/24 Goals/Goal A.md", goal_page(phase="todo"))


def corrupt_state(root, _env):
    write(state_file(root, "Goal A"), "not json at all")


def vault_cli_json(body):
    def apply(root, _env):
        write(root + "/vault-cli.json", body)
    return apply


def vault_cli_json_ok(fn):
    def apply(root, env):
        fn(root)
    return apply


CASES = [
    ("dry run qualifying", ["--state-dir", STATE], None, None),
    ("dry run no qualifying goal", ["--state-dir", STATE], remove_default_tasks, None),
    ("at the manager cap", ["--state-dir", STATE],
     set_config({"limit": 3, "hardLimit": 0, "source": "config", "hardSource": "config"}), None),
    ("threshold two excludes one approved task", ["--state-dir", STATE],
     combine(remove_default_tasks, lambda r, e: add_task(r, "task-a1", "Goal A")), None),
    ("threshold one qualifies one approved task",
     ["--state-dir", STATE, "--threshold", "1"],
     combine(remove_default_tasks, lambda r, e: add_task(r, "task-a1", "Goal A")), None),
    ("json output", ["--json", "--state-dir", STATE], None, None),
    ("json output no cards", ["--json", "--state-dir", STATE], remove_default_tasks, None),
    ("post writes state", ["--post", "--state-dir", STATE, "--now", NOW], None, None),
    ("post second run suppresses",
     ["--post", "--state-dir", STATE, "--now", NOW],
     seed_state("Goal A", ["task-a1", "task-a2"],
                {"task-a1": "startable", "task-a2": "startable"}), None),
    ("post reposts a new row",
     ["--post", "--state-dir", STATE, "--now", NOW],
     seed_state("Goal A", ["task-a1"], {"task-a1": "startable"}), None),
    ("compare nostate", ["--compare", "--state-dir", STATE], None, None),
    ("compare suppress",
     ["--compare", "--state-dir", STATE],
     seed_state("Goal A", ["task-a1", "task-a2"],
                {"task-a1": "startable", "task-a2": "startable"}), None),
    ("compare repost new row",
     ["--compare", "--state-dir", STATE],
     seed_state("Goal A", ["task-a1"], {"task-a1": "startable"}), None),
    ("compare unknown row",
     ["--compare", "--state-dir", STATE],
     combine(add_blank_phase_task, seed_state(
         "Goal A", ["task-a1", "task-a2", "task-a3"],
         {"task-a1": "startable", "task-a2": "startable", "task-a3": "startable"})), None),
    ("compare became unstartable",
     ["--compare", "--state-dir", STATE],
     combine(add_todo_task, seed_state(
         "Goal A", ["task-a1", "task-a2", "task-a3"],
         {"task-a1": "startable", "task-a2": "startable", "task-a3": "startable"})), None),
    ("compare became startable",
     ["--compare", "--state-dir", STATE],
     combine(lambda r, e: add_task(r, "task-a3", "Goal A"), seed_state(
         "Goal A", ["task-a1", "task-a2", "task-a3"],
         {"task-a1": "startable", "task-a2": "startable", "task-a3": "unstartable"})), None),
    ("compare permanently parked suppresses",
     ["--compare", "--state-dir", STATE],
     combine(add_todo_task, seed_state(
         "Goal A", ["task-a1", "task-a2", "task-a3"],
         {"task-a1": "startable", "task-a2": "startable", "task-a3": "unstartable"})),
     None),
    ("compare unrecorded row suppresses",
     ["--compare", "--state-dir", STATE],
     seed_state("Goal A", ["task-a1", "task-a2"], {"task-a1": "startable"}), None),
    ("compare refused corrupt state",
     ["--compare", "--state-dir", STATE], corrupt_state, None),
    ("compare no qualifying goal", ["--compare", "--state-dir", STATE],
     remove_default_tasks, None),
    ("clear existing state",
     ["--clear", "--goal", "Goal A", "--state-dir", STATE],
     seed_state("Goal A", ["task-a1", "task-a2"],
                {"task-a1": "startable", "task-a2": "startable"}), None),
    ("clear absent state", ["--clear", "--goal", "Goal A", "--state-dir", STATE], None, None),
    ("clear without goal", ["--clear", "--state-dir", STATE], None, None),
    ("json and post refuse", ["--json", "--post", "--state-dir", STATE], None, None),
    ("compare and post refuse", ["--compare", "--post", "--state-dir", STATE], None, None),
    ("unreadable cap readError", ["--state-dir", STATE],
     set_config({"readError": "EACCES: permission denied"}), None),
    ("unreadable cap resolveError", ["--state-dir", STATE],
     set_config({"resolveError": "spawn.maxManagersHard must be a number"}), None),
    ("unreadable board exit", ["--state-dir", STATE], None, {"FLEET_BOARD_EXIT": "1"}),
    ("unreadable board invalid json", ["--state-dir", STATE],
     vault_cli_json_ok(lambda r: write(r + "/fleet-board.json", "not json")), None),
    ("shared dedup key refuses", ["--state-dir", STATE], two_vaults, None),
    ("missing tasks dir refuses", ["--state-dir", STATE, "--tasks-dir", "<ROOT>/missing"],
     None, None),
    ("no vaults refuses", ["--state-dir", STATE], vault_cli_json("[]"), None),
    ("vault-cli fails", ["--state-dir", STATE], None, {"VAULT_CLI_EXIT": "1"}),
    ("vault-cli invalid json", ["--state-dir", STATE], vault_cli_json("not json"), None),
    ("vault-cli not a list", ["--state-dir", STATE], vault_cli_json("{}"), None),
    ("tasks dir root", ["--state-dir", STATE, "--tasks-dir", "<ROOT>/vault-a/25 Tasks"],
     None, None),
    ("todo goal approve card", ["--state-dir", STATE], todo_goal, None),
    ("abbreviated manager label suppresses", ["--state-dir", STATE], long_goal,
     None),
    ("tier qualified label suppresses", ["--state-dir", STATE], None, None),
    ("topic hop suppresses", ["--state-dir", STATE], None, None),
    ("registration live suppresses", ["--state-dir", STATE],
     write_registration("reg-1", "Goal A", "goal", "vault-a"),
     {"LIVENESS_TABLE": "<ROOT>/liveness.txt"}),
    ("registration stale leaves qualifying", ["--state-dir", STATE],
     write_registration("reg-1", "Goal A", "goal", "vault-a"), None),
    ("unlimited off switch emits every candidate",
     ["--state-dir", STATE], two_goals,
     None),
    ("unlimited off switch posts every candidate",
     ["--post", "--state-dir", STATE, "--now", NOW], two_goals,
     None),
    ("cap slices to free slots", ["--state-dir", STATE], three_goals,
     None),
    ("live manager count reduces free", ["--state-dir", STATE], two_goals, None),
    ("post failure refuses", ["--post", "--state-dir", STATE, "--now", NOW], None,
     {"ATTENTION_ASK_MODE": "fail"}),
    ("post without item id refuses", ["--post", "--state-dir", STATE, "--now", NOW], None,
     {"ATTENTION_ASK_MODE": "noid"}),
    ("corrupt state in post refuses", ["--post", "--state-dir", STATE, "--now", NOW],
     corrupt_state, None),
    ("invalid threshold usage", ["--threshold", "x", "--state-dir", STATE], None, None),
    ("unknown flag usage", ["--bogus", "--state-dir", STATE], None, None),
    ("default state dir under home", ["--post", "--now", NOW], None, None),
    ("priority ranking orders candidates", ["--state-dir", STATE],
     combine(two_goals, lambda r, e: add_goal(r, "Goal A", priority=3)), None),
]


def main():
    if not SCRIPT.is_file():
        raise SystemExit("capture: the Python helper does not exist")
    cases = []
    # Special-case setups that need per-case env tweaks.
    for name, argv, setup, env_extra in CASES:
        if name == "tier qualified label suppresses":
            setup = set_board([{"session_id": "s1", "role": "manager",
                                "label": "Goal A Goal Manager"}])
        elif name == "topic hop suppresses":
            setup = set_board([{"session_id": "s1", "role": "manager",
                                "label": "Topic A Manager"}])
        elif name == "abbreviated manager label suppresses":
            setup = combine(long_goal, set_board(
                [{"session_id": "s1", "role": "manager",
                  "label": "Read CDB Data Through Weldall Manager"}]))
        elif name == "registration live suppresses":
            setup = combine(
                write_registration("reg-1", "Goal A", "goal", "vault-a"),
                set_board([{"session_id": "reg-1", "role": "manager",
                            "label": "Something Else"}]),
                set_liveness([("goal--goal-a", "OK")]))
            env_extra = None
        elif name == "registration stale leaves qualifying":
            setup = combine(
                write_registration("reg-1", "Goal A", "goal", "vault-a"),
                set_board([{"session_id": "reg-1", "role": "manager",
                            "label": "Something Else"}]),
                set_liveness([("goal--goal-a", "STALE")]))
        elif name in ("unlimited off switch emits every candidate",
                      "unlimited off switch posts every candidate"):
            setup = combine(two_goals, set_config(
                {"limit": 0, "hardLimit": None, "source": "config", "hardSource": "config"}))
        elif name == "cap slices to free slots":
            setup = combine(three_goals, set_config(
                {"limit": 2, "hardLimit": 2, "source": "config", "hardSource": "config"}))
        elif name == "live manager count reduces free":
            setup = combine(
                two_goals,
                set_config({"limit": 2, "hardLimit": 2, "source": "config",
                            "hardSource": "config"}),
                set_board([{"session_id": "s9", "role": "manager", "label": "Other Manager"}]))
        cases.append(run_case(name, argv, setup, env_extra))
    payload = {
        "source_revision": SOURCE_REVISION,
        "note": "Oracle captured from the Python before deletion. Never regenerate from the Go.",
        "tz": TZ,
        "cases": cases,
    }
    OUT.write_text(json.dumps(payload, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print("wrote %s (%d cases)" % (OUT, len(cases)))


if __name__ == "__main__":
    main()
