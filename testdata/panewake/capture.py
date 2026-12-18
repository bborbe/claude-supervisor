#!/usr/bin/env python3
"""Capture `scripts/pane-wake.py`'s CLI behaviour into `fixtures.json`.

Run before the Python is ported. Each case runs the REAL `scripts/pane-wake.py` (copied
into a temp scripts dir beside copies of `plugin-version-census.py` and
`pane-wake-guard.py`) with fake `wezterm` / `ps` binaries on PATH and fake
`liveness-oracle.py` / `manager-quiet.py` / `attention-ask.py` siblings, then records
argv, the fixture inputs and the byte-exact stdout, stderr and exit code.

The cases cover every exit-code class (0 / 1 / 2), every skip class, the guard skips,
and the send outcomes (delivered / unverified / failed).

Usage:
    python3 testdata/panewake/capture.py
"""

import json
import os
import shutil
import stat
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPTS = os.path.join(REPO, "scripts")

NBSP = " "
STATUS = "  ⏵⏵ auto mode on"
IDLE = "⏺ Done.\n❯" + NBSP + "\n" + STATUS
MODAL = "Pick:\n❯ 1. Yes\n  2. No\nEnter to select · Esc to cancel"
WORKING = "✶ Determining… (2s · esc to interrupt)\n❯" + NBSP + "\n" + STATUS

#: The fake sibling scripts. Each prints its env-carried output and exits with the
#: env-carried code, so a case pins exactly what the real script would have answered.
FAKE_SIBLING = """#!/usr/bin/env python3
import os, sys
out = os.environ.get("{out}", "")
err = os.environ.get("{err}", "")
code = int(os.environ.get("{exit}", "0") or "0")
sys.stdout.write(out)
sys.stderr.write(err)
sys.exit(code)
"""

FAKE_WEZTERM = """#!{python}
import json, os, sys
state_path = os.environ["FAKE_WEZTERM_STATE"]
with open(state_path, encoding="utf-8") as fh:
    state = json.load(fh)
argv = sys.argv[1:]
if argv[:2] == ["cli", "list"]:
    entry = state.get("list", {{}})
    sys.stdout.write(entry.get("stdout", ""))
    sys.exit(int(entry.get("exit", 0)))
if argv[:2] == ["cli", "get-text"]:
    pane = argv[argv.index("--pane-id") + 1]
    counters_path = os.environ["FAKE_WEZTERM_COUNTERS"]
    try:
        with open(counters_path, encoding="utf-8") as fh:
            counters = json.load(fh)
    except (OSError, ValueError):
        counters = {{}}
    index = counters.get(pane, 0)
    screens = state.get("screens", {{}}).get(pane, [])
    if not screens:
        sys.exit(1)
    screen = screens[min(index, len(screens) - 1)]
    counters[pane] = index + 1
    with open(counters_path, "w", encoding="utf-8") as fh:
        json.dump(counters, fh)
    if screen is None:
        sys.exit(1)
    sys.stdout.write(screen)
    sys.exit(0)
if argv[:2] == ["cli", "send-text"]:
    with open(os.environ["FAKE_SEND_LOG"], "a", encoding="utf-8") as fh:
        fh.write(json.dumps(argv) + "\\n")
    sys.exit(int(state.get("send_exit", 0)))
sys.exit(1)
"""

FAKE_PS = """#!{python}
import os, sys
sys.stdout.write(os.environ.get("FAKE_PS_OUT", ""))
sys.exit(0)
"""

FAKE_WRAPPER = """#!{python}
import os, sys
sys.stdout.write(os.environ.get("FAKE_STATE_OUT", ""))
sys.stderr.write(os.environ.get("FAKE_STATE_ERR", ""))
sys.exit(int(os.environ.get("FAKE_STATE_EXIT", "0") or "0"))
"""

DEFAULT_MESSAGE = (
    "Fleet wake: you are idle at the prompt with open work. Take the next unchecked subtask "
    "on your anchored task. Nothing was authorised on your behalf and this is not a green "
    "light past any gate."
)

BASE_RECORDS = [
    {"sessionId": "a", "pid": 100, "name": "worker", "alive": True},
]
BASE_PANES = [{"pane_id": 10, "tty_name": "/dev/ttys010"}]
BASE_PS = ["100 ttys010"]


def case(name, *, argv, records=None, liveness_error=None, panes=None, panes_error=False,
         ps=None, ps_error=False, screens=None, send_exit=0, attention_files=None,
         poll=None, worker_record=None, state=None, quiet=None, self_session=None,
         self_pane=None):
    return {
        "name": name,
        "argv": argv,
        "records": records if records is not None else BASE_RECORDS,
        "liveness_error": liveness_error,
        "panes": panes if panes is not None else BASE_PANES,
        "panes_error": panes_error,
        "ps": ps if ps is not None else BASE_PS,
        "ps_error": ps_error,
        "screens": screens if screens is not None else {"10": [IDLE]},
        "send_exit": send_exit,
        "attention_files": attention_files or [],
        "poll": poll,
        "worker_record": worker_record,
        "state": state,
        "quiet": quiet,
        "env": {"self_session": self_session, "self_pane": self_pane},
    }


CASES = [
    case("dry-run-wake", argv=["--session", "a"]),
    case("skip-self-session", argv=["--session", "me"], self_session="me",
         records=[{"sessionId": "me", "pid": 100, "name": "worker", "alive": True}]),
    case("skip-self-pane", argv=["--session", "b"], self_pane="10",
         records=[{"sessionId": "b", "pid": 100, "name": "worker", "alive": True}]),
    case("skip-fleet-manager", argv=["--session", "fm"],
         records=[{"sessionId": "fm", "pid": 100, "name": "Fleet Manager", "alive": True}]),
    case("skip-pusher", argv=["--session", "t"],
         records=[{"sessionId": "t", "pid": 100, "name": "Fleet Triage", "alive": True}]),
    case("skip-not-live", argv=["--session", "dead", "--session", "ghost"],
         records=[{"sessionId": "dead", "pid": 100, "name": "worker", "alive": False}]),
    case("skip-no-pane", argv=["--session", "h"], ps=["999 ttys099"],
         records=[{"sessionId": "h", "pid": 999, "name": "worker", "alive": True}]),
    case("skip-open-card", argv=["--session", "a"],
         attention_files=[{"name": "a-0.open.json",
                           "body": {"item_id": "abc", "cleared_by": None}}],
         poll={"stdout": "OPEN: waiting\n", "exit": 0}),
    case("skip-sleeping-subject", argv=["--session", "a"],
         worker_record={"session_id": "a", "subject": "Goal X", "branch": "goal",
                        "vault": "/vaults/goal-x"},
         state={"stdout": "SLEEPING\tslug\tuntil X\n", "exit": 0},
         quiet={"stdout": "armed\t1\t0\t0\n", "exit": 0}),
    case("skip-blocked-stood-down", argv=["--session", "a"],
         worker_record={"session_id": "a", "subject": "Goal X", "branch": "goal",
                        "vault": "/vaults/goal-x"},
         state={"stdout": "OK\tslug\tdetail\n", "exit": 0},
         quiet={"stdout": "stood-down\t0\t3\t2\n"
                          "Stood down: zero runnable tasks; reopen on no named trigger\n",
                "exit": 0}),
    case("skip-guard-spinner", argv=["--session", "a"], screens={"10": [WORKING]}),
    case("wake-with-subject-state-ok", argv=["--session", "a"],
         worker_record={"session_id": "a", "subject": "Goal X", "branch": "goal",
                        "vault": "/vaults/goal-x"},
         state={"stdout": "OK\tslug\tdetail\n", "exit": 0},
         quiet={"stdout": "armed\t1\t0\t0\n", "exit": 0}),
    case("send-delivered", argv=["--session", "a", "--send", "--message", "hello"],
         screens={"10": [IDLE, IDLE, WORKING]}),
    case("send-unverified", argv=["--session", "a", "--send", "--message", "hello"],
         screens={"10": [IDLE, IDLE]}),
    case("send-failed-guard-flipped", argv=["--session", "a", "--send", "--message", "hello"],
         screens={"10": [IDLE, MODAL]}),
    case("send-failed-exit", argv=["--session", "a", "--send", "--message", "hello"],
         send_exit=7, screens={"10": [IDLE, IDLE]}),
    case("error-unreadable-pane", argv=["--session", "a"], screens={"10": [None]}),
    case("read-failure-liveness", argv=["--session", "a"], liveness_error="boom"),
    case("read-failure-wezterm-list", argv=["--session", "a"], panes_error=True),
    case("read-failure-ps", argv=["--session", "a"], ps_error=True),
]


def write_executable(path, content):
    with open(path, "w", encoding="utf-8") as fh:
        fh.write(content)
    os.chmod(path, os.stat(path).st_mode | stat.S_IXUSR | stat.S_IXGRP | stat.S_IXOTH)


def build_scripts_dir(root):
    scripts = os.path.join(root, "scripts")
    os.makedirs(scripts)
    for name in ("pane-wake.py", "plugin-version-census.py", "pane-wake-guard.py"):
        shutil.copy(os.path.join(SCRIPTS, name), os.path.join(scripts, name))
    write_executable(os.path.join(scripts, "liveness-oracle.py"),
                     FAKE_SIBLING.format(out="FAKE_LIVENESS_OUT", err="FAKE_LIVENESS_ERR",
                                         exit="FAKE_LIVENESS_EXIT"))
    write_executable(os.path.join(scripts, "manager-quiet.py"),
                     FAKE_SIBLING.format(out="FAKE_QUIET_OUT", err="FAKE_QUIET_ERR",
                                         exit="FAKE_QUIET_EXIT"))
    write_executable(os.path.join(scripts, "attention-ask.py"),
                     FAKE_SIBLING.format(out="FAKE_POLL_OUT", err="FAKE_POLL_ERR",
                                         exit="FAKE_POLL_EXIT"))
    return scripts


def run_case(spec):
    with tempfile.TemporaryDirectory() as root:
        scripts = build_scripts_dir(root)
        bin_dir = os.path.join(root, "bin")
        os.makedirs(bin_dir)
        write_executable(os.path.join(bin_dir, "wezterm"),
                         FAKE_WEZTERM.format(python=sys.executable))
        if not spec["ps_error"]:
            write_executable(os.path.join(bin_dir, "ps"), FAKE_PS.format(python=sys.executable))
        wrapper = os.path.join(root, "claude-wrapper")
        write_executable(wrapper, FAKE_WRAPPER.format(python=sys.executable))

        wm_dir = os.path.join(root, "worker-manager")
        os.makedirs(wm_dir)
        record = spec["worker_record"]
        if record:
            with open(os.path.join(wm_dir, record["session_id"] + ".json"), "w",
                      encoding="utf-8") as fh:
                json.dump({"subject": record["subject"], "branch": record["branch"],
                           "vault": record.get("vault", "")}, fh)

        attention_dir = os.path.join(root, "attention")
        os.makedirs(attention_dir)
        for item in spec["attention_files"]:
            with open(os.path.join(attention_dir, item["name"]), "w", encoding="utf-8") as fh:
                json.dump(item["body"], fh)

        state_path = os.path.join(root, "wezterm-state.json")
        with open(state_path, "w", encoding="utf-8") as fh:
            json.dump({
                "list": {"stdout": "" if spec["panes_error"] else json.dumps(spec["panes"]),
                         "exit": 1 if spec["panes_error"] else 0},
                "screens": spec["screens"],
                "send_exit": spec["send_exit"],
            }, fh)
        counters_path = os.path.join(root, "wezterm-counters.json")
        send_log = os.path.join(root, "send.log")

        env = {
            "PATH": bin_dir,
            "HOME": os.path.join(root, "home"),
            "PYTHONHASHSEED": "0",
            "CLAUDE_WRAPPER_BIN": wrapper,
            "SUPERVISOR_WORKER_MANAGER_DIR": wm_dir,
            "ATTENTION_STATE_DIR": attention_dir,
            "OBSIDIAN_DIR": os.path.join(root, "obsidian"),
            "FAKE_WEZTERM_STATE": state_path,
            "FAKE_WEZTERM_COUNTERS": counters_path,
            "FAKE_SEND_LOG": send_log,
            "FAKE_PS_OUT": "".join(line + "\n" for line in spec["ps"]),
            "FAKE_LIVENESS_OUT": "" if spec["liveness_error"]
                                 else json.dumps(spec["records"]),
            "FAKE_LIVENESS_ERR": "boom\n" if spec["liveness_error"] else "",
            "FAKE_LIVENESS_EXIT": "1" if spec["liveness_error"] else "0",
            "FAKE_QUIET_OUT": (spec["quiet"] or {}).get("stdout", ""),
            "FAKE_QUIET_ERR": "",
            "FAKE_QUIET_EXIT": str((spec["quiet"] or {}).get("exit", 0)),
            "FAKE_POLL_OUT": (spec["poll"] or {}).get("stdout", ""),
            "FAKE_POLL_ERR": "",
            "FAKE_POLL_EXIT": str((spec["poll"] or {}).get("exit", 0)),
            "FAKE_STATE_OUT": (spec["state"] or {}).get("stdout", ""),
            "FAKE_STATE_ERR": "",
            "FAKE_STATE_EXIT": str((spec["state"] or {}).get("exit", 0)),
        }
        if spec["env"]["self_session"] is not None:
            env["CLAUDE_CODE_SESSION_ID"] = spec["env"]["self_session"]
        if spec["env"]["self_pane"] is not None:
            env["WEZTERM_PANE"] = spec["env"]["self_pane"]
        os.makedirs(env["HOME"], exist_ok=True)

        proc = subprocess.run(
            [sys.executable, os.path.join(scripts, "pane-wake.py"), *spec["argv"]],
            capture_output=True, text=True, env=env, cwd=root,
        )
        payload = dict(spec)
        payload["stdout"] = proc.stdout
        payload["stderr"] = proc.stderr
        payload["exit"] = proc.returncode
        return payload


def main():
    fixtures = [run_case(spec) for spec in CASES]
    out_path = os.path.join(HERE, "fixtures.json")
    with open(out_path, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, ensure_ascii=False)
        fh.write("\n")
    print(f"wrote {len(fixtures)} cases to {out_path}")


if __name__ == "__main__":
    main()
