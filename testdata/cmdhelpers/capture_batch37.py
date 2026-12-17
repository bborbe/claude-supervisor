#!/usr/bin/env python3
"""Capture the parity fixture for `orphan-candidates` from the Python before the Go port.

Runs the real `scripts/orphan-candidates.py` `main()` over throwaway task dirs.
The live-session probe is a small fake `fleet-sessions` script whose stdout the
fixture records; the WezTerm pane read and registry are stubbed per case exactly
as the Python suite does. `leaf_port.as_now` is pinned to a fixed instant.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch37.py

Writes testdata/cmdhelpers/orphan_candidates.json. Never regenerated from the Go.
"""
import contextlib
import datetime
import importlib.util
import io
import json
import os
import pathlib
import shutil
import sys
import tempfile
import time

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parent.parent
SCRIPT = ROOT / "scripts" / "orphan-candidates.py"

spec = importlib.util.spec_from_file_location("orphan_candidates", str(SCRIPT))
oc = importlib.util.module_from_spec(spec)
spec.loader.exec_module(oc)

FIXED_NOW = datetime.datetime(2026, 12, 17, 12, 0, 0, tzinfo=datetime.timezone.utc)
HELD = "aaaaaaaa-1111-2222-3333-444444444444"
FREE = "bbbbbbbb-1111-2222-3333-444444444444"


def task_file(directory, name, frontmatter, body="", age_hours=1.0):
    path = os.path.join(directory, name)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(f"---\n{frontmatter}\n---\n{body}\n")
    stamp = time.time() - age_hours * 3600
    os.utime(path, (stamp, stamp))


CASES = [
    ("an open task with a dead session is a candidate",
     {"Orphan.md": ("status: in_progress\nclaude_session_id: 32d5e57c-aaaa", 3.0)},
     "deadbeef-aaaa 5m ago\n", [], None, None, None, [], False),
    ("the json form",
     {"Orphan.md": ("status: in_progress\nclaude_session_id: 32d5e57c-aaaa", 3.0)},
     "deadbeef-aaaa 5m ago\n", [], None, None, None, ["--json"], False),
    ("a live session is not a candidate",
     {"Owned.md": ("status: in_progress\nclaude_session_id: cccc3333-aaaa", 1.0)},
     "cccc3333-aaaa 2m ago\n", [], None, None, None, [], False),
    ("an ancient task is excluded by max-age",
     {"Ancient.md": ("status: in_progress\nclaude_session_id: bbbb2222", 240.0)},
     "deadbeef-aaaa 5m ago\n", [], None, None, None, [], False),
    ("a parked routine and a scheduled task are skipped",
     {"Routine.md": ("status: in_progress\nclaude_session_id: eeee5555\ncreated_by: recurring-task-creator", 1.0),
      "Scheduled.md": ('status: in_progress\nclaude_session_id: ffff6666\ndefer_date: "2026-12-18"', 1.0)},
     "deadbeef-aaaa 5m ago\n", [], None, None, None, [], False),
    ("a due-today defer is a candidate",
     {"Due.md": ('status: in_progress\nclaude_session_id: 7777aaaa\ndefer_date: "2026-12-17"', 1.0)},
     "deadbeef-aaaa 5m ago\n", [], None, None, None, [], False),
    ("a held session is skipped",
     {"held.md": ("status: in_progress\nclaude_session_id: " + HELD, 1.0),
      "free.md": ("status: in_progress\nclaude_session_id: " + FREE, 1.0)},
     "deadbeef-aaaa 5m ago\n", [], None, '{"version": 1, "holds": {"%s": {"reason": "operator: leave it"}}}' % HELD,
     None, [], False),
    ("a Hold-window pane skips the candidate",
     {"held.md": ("status: in_progress\nclaude_session_id: " + HELD, 1.0),
      "free.md": ("status: in_progress\nclaude_session_id: " + FREE, 1.0)},
     "deadbeef-aaaa 5m ago\n", [], {"Hold": {"window_id": 11}}, None,
     {"names": {"⚙ held": HELD},
      "panes": [{"pane_id": 874, "window_id": 11, "title": "✳ ⚙ held"}]}, [], True),
    ("a failed pane read keeps the candidate",
     {"held.md": ("status: in_progress\nclaude_session_id: " + HELD, 1.0),
      "free.md": ("status: in_progress\nclaude_session_id: " + FREE, 1.0)},
     "deadbeef-aaaa 5m ago\n", [], {"Hold": {"window_id": 11}}, None,
     {"names": {"⚙ held": HELD}, "panes": "FAILED"}, [], False),
    ("the liveness probe failing is UNKNOWN",
     {"Orphan.md": ("status: in_progress\nclaude_session_id: 32d5e57c-aaaa", 1.0)},
     None, [], None, None, None, [], False),
    ("a missing tasks dir is an argument error",
     {}, "deadbeef-aaaa 5m ago\n", [], None, None, None, [], False),
    ("missing --tasks-dir is an argparse refusal",
     {}, None, [], None, None, None, [], False),
    ("--help prints the parser help",
     {}, None, [], None, None, None, ["--help"], False),
    ("a corrupt holds store reads as nothing held",
     {"held.md": ("status: in_progress\nclaude_session_id: " + HELD, 1.0),
      "free.md": ("status: in_progress\nclaude_session_id: " + FREE, 1.0)},
     "deadbeef-aaaa 5m ago\n", [], None, "{not json", None, [], False),
]


def run_case(index, case):
    name, files, fleet_stdout, _unused, role_map, holds, panes_spec, extra_argv, held_out = case
    root = pathlib.Path(tempfile.mkdtemp())
    tasks = root / "tasks"
    tasks.mkdir()
    for fname, (front, age) in files.items():
        task_file(str(tasks), fname, front, age_hours=age)
    fleet_script = root / "fleet-sessions.py"
    if fleet_stdout is None:
        fleet_script.write_text("import sys\nsys.stderr.write('boom\\n')\nsys.exit(2)\n")
    else:
        fleet_script.write_text(
            "import sys\nsys.stdout.write(%r)\n" % fleet_stdout)
    holds_path = root / "session-holds.json"
    if holds is not None:
        holds_path.write_text(holds if isinstance(holds, str) else json.dumps(holds))
    role_map_path = root / "role-map.json"
    if role_map is not None:
        role_map_path.write_text(json.dumps(role_map))
    saved = (oc.HOLDS_PATH, oc.ROLE_MAP, oc.leaf_port.as_now, oc.panes, oc.registry_names)
    oc.HOLDS_PATH = str(holds_path)
    oc.ROLE_MAP = str(role_map_path)
    oc.leaf_port.as_now = lambda: FIXED_NOW
    if panes_spec is not None:
        oc.registry_names = lambda: panes_spec["names"]
        if panes_spec["panes"] == "FAILED":
            oc.panes = lambda: None
        else:
            oc.panes = lambda: panes_spec["panes"]
    else:
        oc.registry_names = lambda: {}
        oc.panes = lambda: None
    argv = ["--tasks-dir", str(tasks), "--fleet-sessions", str(fleet_script)]
    if files == {} and "missing" not in name and extra_argv:
        argv = list(extra_argv)
    elif name == "a missing tasks dir is an argument error":
        argv = ["--tasks-dir", str(root / "missing"), "--fleet-sessions", str(fleet_script)]
    elif extra_argv:
        argv = argv + extra_argv
    if name == "missing --tasks-dir is an argparse refusal":
        argv = []
    saved_argv = list(sys.argv)
    sys.argv = ["orphan-candidates.py"] + argv
    stdout, stderr = io.StringIO(), io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            try:
                exit_code = oc.main()
            except SystemExit as exc:
                exit_code = exc.code if isinstance(exc.code, int) else 2
    finally:
        oc.HOLDS_PATH, oc.ROLE_MAP, oc.leaf_port.as_now, oc.panes, oc.registry_names = saved
        sys.argv = saved_argv
    record = {
        "name": name,
        "held_out": held_out,
        "index": index,
        "files": files,
        "fleet_stdout": fleet_stdout,
        "holds": holds,
        "role_map": role_map,
        "panes": panes_spec,
        "argv": [a.replace(str(root), "<ROOT>") for a in argv],
        "exit": exit_code,
        "stdout": stdout.getvalue().replace(str(root), "<ROOT>"),
        "stderr": stderr.getvalue().replace(str(root), "<ROOT>"),
    }
    shutil.rmtree(root, ignore_errors=True)
    return record


def main():
    records = [run_case(i, c) for i, c in enumerate(CASES)]
    out = HERE / "orphan_candidates.json"
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for i, record in enumerate(records):
            handle.write(json.dumps(record) + (",\n" if i < len(records) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(records)} cases -> {out}")


if __name__ == "__main__":
    main()
