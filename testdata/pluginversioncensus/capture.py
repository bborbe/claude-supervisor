#!/usr/bin/env python3
"""Capture `plugin-version-census.py`'s pure and file-backed functions into `fixtures.json`.

Run before the Python is ported. This script has **two live `_load` sites** —
`scripts/pane-wake.py:86` and `scripts/pane-wake-guard.py:71-72` — so its consumers call
functions, never a subcommand. The fixture therefore records function returns, and the Go
parity test compares against those, not against stdout.

⚠️ **What is deliberately not captured, and why it is safe to omit:** `wezterm_panes()`,
`_pid_ttys()`, `live_sessions()` and `panes_for_pids()` shell out to `wezterm`, `ps` and
`session-liveness.py`. A capture cannot assume any of them answers, and stubbing them
would record this script's behaviour under a fake environment rather than its own.

`panes_for_pids()` is called out separately because a first attempt to capture it here
returned a **live** answer — `wezterm` exists on this host, so `wezterm_panes()` returned
real panes and the join ran against the actual fleet. That case was removed rather than
committed: a fixture whose value depends on which panes happen to be open is not a
fixture. Its contract is stated instead, and the Go test asserts it directly: `None` when
either read failed, `{}` when both answered and nothing joined, a map otherwise — and
never the first collapsed into the second.

What the capture does pin is every decision those reads feed: the ANSI helpers, the
composer position rule, the readiness verdict, the installed-version read and the
newest-marker choice.

Usage:
    python3 testdata/pluginversioncensus/capture.py
"""

import importlib.util
import json
import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(REPO, "scripts", "plugin-version-census.py")

DIM = "\x1b[0;2m"
BOLD = "\x1b[1m"
RESET = "\x1b[0m"

#: (name, escape) for `_sgr_attrs`, which parses ONE escape sequence — not a whole line.
#: A first version of this capture passed whole lines and every case returned `[]`, which
#: would have pinned an untested helper as "correct".
SGR_CASES = [
    ("reset", "\x1b[0m"),
    ("dim", "\x1b[0;2m"),
    ("bold", "\x1b[1m"),
    ("dim-bold", "\x1b[1;2m"),
    ("fg-colour", "\x1b[38;5;240m"),
    ("not-an-escape", "plain"),
]

#: (name, raw segment) for `_plain` and `_visible_is_dim`.
ANSI_CASES = [
    ("plain", "just text"),
    ("dim-sgr2", DIM + "suggestion" + RESET),
    ("bold-sgr1", BOLD + "heading" + RESET),
    ("mixed", DIM + "dim" + RESET + " then plain"),
    ("dim-then-bold", DIM + "a" + RESET + BOLD + "b" + RESET),
    ("reset-only", RESET + "after reset"),
    ("empty", ""),
]

#: (name, pane text) for `composer_line` and `pane_is_ready`.
PANE_CASES = [
    ("empty-composer", "output\n❯ \n"),
    ("dim-suggestion", "output\n❯ " + DIM + "continue" + RESET + "\n"),
    ("typed-text", "output\n❯ fix the bug\n"),
    ("no-composer", "output\nnothing here\n"),
    ("echoed-prompt-above", "❯ earlier command\noutput\n❯ \n"),
    ("last-line-wins", "❯ \noutput\n❯ typed\n"),
]

#: (name, installed_plugins.json body) for `installed_version`.
INSTALLED_CASES = [
    (
        "valid",
        {"plugins": {"supervisor@claude-supervisor": [{"installPath": "/c/supervisor/0.469.0"}]}},
    ),
    (
        "trailing-slash",
        {"plugins": {"supervisor@claude-supervisor": [{"installPath": "/c/supervisor/0.468.1/"}]}},
    ),
    ("no-entry", {"plugins": {"other@market": [{"installPath": "/c/other/1.0.0"}]}}),
    ("empty-plugins", {"plugins": {}}),
    ("empty-install-path", {"plugins": {"supervisor@claude-supervisor": [{"installPath": ""}]}}),
]


def load_script():
    spec = importlib.util.spec_from_file_location("plugin_version_census", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def ansi_cases(module):
    out = []
    for name, raw in ANSI_CASES:
        out.append(
            {
                "name": name,
                "raw": raw,
                "plain": module._plain(raw),
                "visible_is_dim": module._visible_is_dim(raw),
            }
        )
    return out


def sgr_cases(module):
    out = []
    for name, escape in SGR_CASES:
        out.append(
            {
                "name": name,
                "escape": escape,
                "sgr_attrs": sorted(module._sgr_attrs(escape)),
            }
        )
    return out


def pane_cases(module):
    out = []
    for name, text in PANE_CASES:
        line = module.composer_line(text)
        out.append(
            {
                "name": name,
                "text": text,
                "composer_line": line,
                "pane_is_ready": module.pane_is_ready(text),
            }
        )
    return out


def installed_cases(module):
    out = []
    with tempfile.TemporaryDirectory() as root:
        for name, body in INSTALLED_CASES:
            path = os.path.join(root, name + ".json")
            with open(path, "w", encoding="utf-8") as fh:
                json.dump(body, fh)
            out.append(
                {
                    "name": name,
                    "body": body,
                    "version": module.installed_version(
                        path=path, plugin="supervisor", marketplace="claude-supervisor"
                    ),
                }
            )
        missing = os.path.join(root, "absent.json")
        out.append(
            {
                "name": "missing-file",
                "body": None,
                "version": module.installed_version(
                    path=missing, plugin="supervisor", marketplace="claude-supervisor"
                ),
            }
        )
        broken = os.path.join(root, "broken.json")
        with open(broken, "w", encoding="utf-8") as fh:
            fh.write("{not json")
        out.append(
            {
                "name": "malformed-json",
                "body": "<malformed>",
                "version": module.installed_version(
                    path=broken, plugin="supervisor", marketplace="claude-supervisor"
                ),
            }
        )
    return out


def marker_cases(module):
    """`newest_marker` picks by mtime alone — never by a (mtime, version) tuple."""
    out = []
    with tempfile.TemporaryDirectory() as root:
        def write(version, pid, mtime):
            d = os.path.join(root, "claude-supervisor", "supervisor", version, ".in_use")
            os.makedirs(d, exist_ok=True)
            p = os.path.join(d, str(pid))
            with open(p, "w", encoding="utf-8") as fh:
                fh.write("")
            os.utime(p, (mtime, mtime))

        # 0.9.0 is the OLDER mtime, 0.114.1 the newer: a lexicographic tie-break would
        # answer 0.9.0, which is the bug the docstring names.
        write("0.9.0", 1001, 1000)
        write("0.114.1", 1001, 2000)
        got = module.newest_marker(root, "claude-supervisor", "supervisor", 1001)
        out.append(
            {
                "name": "newest-by-mtime-not-version",
                "pids": [1001],
                "versions": ["0.9.0@1000", "0.114.1@2000"],
                "result": list(got) if got else None,
            }
        )
        absent = module.newest_marker(root, "claude-supervisor", "supervisor", 9999)
        out.append(
            {
                "name": "no-marker-for-pid",
                "pids": [9999],
                "versions": [],
                "result": list(absent) if absent else None,
            }
        )
    return out


def main():
    module = load_script()
    fixtures = {
        "ansi": ansi_cases(module),
        "sgr": sgr_cases(module),
        "panes": pane_cases(module),
        "installed": installed_cases(module),
        "markers": marker_cases(module),
    }
    out = os.path.join(HERE, "fixtures.json")
    with open(out, "w", encoding="utf-8") as fh:
        json.dump(fixtures, fh, indent=2, sort_keys=True)
        fh.write("\n")
    for name, rows in fixtures.items():
        if isinstance(rows, list):
            print("%-28s %d cases" % (name, len(rows)))
        else:
            print("%-28s %r" % (name, rows))
    return 0


if __name__ == "__main__":
    sys.exit(main())
