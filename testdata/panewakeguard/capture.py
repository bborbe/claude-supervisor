#!/usr/bin/env python3
"""Capture `pane-wake-guard.py`'s verdicts into `fixtures.json`.

Run before the Python is ported. This script is the one that needs **both** shapes:
it is exec'd (`scripts/manager-wake.py:424`) and `_load`ed (`scripts/pane-wake.py:87`),
so the capture records the CLI output *and* the module-level `verdict()` return for
every case, and the Go parity test must reproduce both.

`read_pane()` is not exercised — it shells out to `wezterm`, which a capture cannot
assume. `--text-file` drives the same `verdict()` the pane read feeds, so the logic
under test is fully covered; the wezterm read is one line and its Go counterpart is a
`subprocess` call, not a decision.

Usage:
    python3 testdata/panewakeguard/capture.py
"""

import importlib.util
import json
import os
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "pane-wake-guard.py")

#: Claude Code draws an untyped suggestion in the composer with SGR 2 (dim).
DIM = "\x1b[0;2m"

#: (name, pane text, verdict kwargs)
#:
#: One case per branch of `verdict()`: the wake arms, every skip reason, and the two
#: arguments that flip a skip into a wake.
CASES = [
    ("wake-empty-composer", "some output\n❯ \n", {}),
    ("wake-dim-suggestion", "some output\n❯ " + DIM + "continue the task" + "\x1b[0m\n", {}),
    ("skip-composer-not-empty", "some output\n❯ fix the bug\n", {}),
    ("skip-no-composer", "some output\nwith no prompt at all\n", {}),
    ("skip-machine-wait", "working\n🟡 WAITING\n❯ \n", {}),
    ("wake-machine-wait-allowed", "working\n🟡 WAITING\n❯ \n", {"allow_machine_wait": True}),
    ("skip-operator-ask", "❯ \n👤 You: pick one of the three\n", {}),
    ("wake-operator-ask-nothing", "❯ \n👤 You: nothing\n", {}),
    ("skip-modal-select", "Choose\nEnter to select\n❯ \n", {}),
    ("skip-option-list", "❯ 1. first option\n", {}),
    ("skip-sleeping-subject", "❯ \n", {"subject_state": "SLEEPING"}),
    ("skip-blocked-future-date", "❯ \n", {"blocked_reason": "future-date:2026-12-20T00:00:00+01:00"}),
]


def load_script():
    """The script as a module, so `verdict()` can be called directly."""
    spec = importlib.util.spec_from_file_location("pane_wake_guard", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def cli_args(text_path, kwargs):
    args = ["--text-file", text_path]
    if kwargs.get("allow_machine_wait"):
        args.append("--allow-machine-wait")
    if kwargs.get("subject_state"):
        args += ["--subject-state", kwargs["subject_state"]]
    if kwargs.get("blocked_reason"):
        args += ["--blocked-reason", kwargs["blocked_reason"]]
    return args


def capture(module, name, text, kwargs):
    with tempfile.TemporaryDirectory() as root:
        path = os.path.join(root, "pane.txt")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)
        module_verdict = module.verdict(
            text,
            allow_machine_wait=kwargs.get("allow_machine_wait", False),
            subject_state=kwargs.get("subject_state"),
            blocked_reason=kwargs.get("blocked_reason"),
        )
        proc = subprocess.run(
            [sys.executable, SCRIPT, *cli_args(path, kwargs)],
            capture_output=True,
            text=True,
            env=dict(os.environ, PYTHONHASHSEED="0"),
        )
    return {
        "name": name,
        "text": text,
        "kwargs": kwargs,
        "module_verdict": module_verdict,
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
    }


def capture_unreadable(module):
    """The CLI's missing-file arm — `text is None`, which is the UNREADABLE branch."""
    proc = subprocess.run(
        [sys.executable, SCRIPT, "--text-file", "/nonexistent/pane.txt"],
        capture_output=True,
        text=True,
        env=dict(os.environ, PYTHONHASHSEED="0"),
    )
    return {
        "name": "unreadable-missing-file",
        "text": None,
        "kwargs": {},
        "module_verdict": module.verdict(None),
        "stdout": proc.stdout,
        "stderr": proc.stderr,
        "exit": proc.returncode,
    }


def main():
    module = load_script()
    fixtures = [capture(module, *case) for case in CASES]
    fixtures.append(capture_unreadable(module))
    out = os.path.join(HERE, "fixtures.json")
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for case in fixtures:
        print(
            "%-26s module=%-26s cli=%r exit=%d"
            % (case["name"], case["module_verdict"], case["stdout"].strip(), case["exit"])
        )
    return 0


if __name__ == "__main__":
    sys.exit(main())
