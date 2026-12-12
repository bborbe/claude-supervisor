#!/usr/bin/env python3
"""Generate the panefor parity fixtures and their golden, captured from the Python.

Run once, from anywhere, with the claude-supervisor checkout as argv[1]:

    python3 -I capture.py /path/to/claude-supervisor-worktree

It writes:
  pkg/sweepgate/testdata/panefor/registry/<pid>.json   the session registry fixture
  pkg/sweepgate/testdata/panefor/panes.json            a captured `wezterm cli list` listing
  pkg/sweepgate/testdata/panefor/golden.jsonl          one row per case, answered by the Python

The pane listing keeps the real structure of a `wezterm cli list --format json`
capture (window_id, tab_id, pane_id, workspace, size, title, cwd, cursor fields,
tab_title, window_title, is_active, is_zoomed, tty_name) with neutral titles: the
live capture's titles are internal session names and do not belong in the repo.
`pane_for` reads only `pane_id` and `title`, so nothing it decides on is lost.
"""

import importlib.util
import json
import os
import sys

REPO = os.path.abspath(sys.argv[1])
OUT = os.path.join(REPO, "pkg", "sweepgate", "testdata", "panefor")
SCRIPT = os.path.join(REPO, "scripts", "who-needs-me.py")

# A real capture's per-row shape. Sizes are copied from a live 119x61 pane.
SIZE = {"rows": 61, "cols": 119, "pixel_width": 1666, "pixel_height": 2013, "dpi": 144}


def row(pane_id, tab_id, title, tty):
    return {
        "window_id": 0,
        "tab_id": tab_id,
        "pane_id": pane_id,
        "workspace": "main",
        "size": SIZE,
        "title": title,
        "cwd": "file://example/Users/operator",
        "cursor_x": 0,
        "cursor_y": 53,
        "cursor_shape": "Default",
        "cursor_visibility": "Hidden",
        "left_col": 0,
        "top_row": 0,
        "tab_title": "",
        "window_title": title,
        "is_active": pane_id == 0,
        "is_zoomed": False,
        "tty_name": tty,
    }


PANES = [
    row(0, 0, "◐ Fleet Manager", "/dev/ttys000"),
    row(3, 3, "✳ Port a Thing", "/dev/ttys003"),
    row(7, 4, "◐ Sample Task", "/dev/ttys007"),
    row(11, 5, "◑ Other Task", "/dev/ttys011"),
    row(21, 6, "Twin Task", "/dev/ttys021"),
    row(22, 7, "◐ Twin Task", "/dev/ttys022"),
    row(26, 8, "", "/dev/ttys026"),
]

REGISTRY = [
    # (pid, session id, name, status)
    (1001, "aaaaaaaa-1111-4000-8000-000000000001", "Port a Thing", "busy"),
    (1002, "bbbbbbbb-2222-4000-8000-000000000002", "Sample Task", "idle"),
    (1003, "cccccccc-3333-4000-8000-000000000003", "", "idle"),
    (1004, "eeeeeeee-4444-4000-8000-000000000004", "Twin Task", "busy"),
    (1005, "11111111-5555-4000-8000-000000000005", "Gone Title", "idle"),
    (1006, "22222222-6666-4000-8000-000000000006", "Renamed Task", "busy"),
    (1007, "33333333-7777-4000-8000-000000000007", "", "idle"),
    # Two ids sharing a prefix, for the ambiguous-prefix refusal.
    (1008, "dddddddd-8888-4000-8000-000000000008", "Port a Thing", "idle"),
    (1009, "dddddddd-9999-4000-8000-000000000009", "Other Task", "idle"),
]

# (case name, session id argument, records, pane-read outcome, note)
#
# `records` is the attention-record list the Python's `load("needs")` would hand
# pane_for_maps: one dict per open item, `pane` present only when the event
# carried one.
CASES = [
    ("no-id", "", [], "ok", "an empty id refuses before any read"),
    ("no-match", "ffffffff", [], "ok", "a live registry with no matching prefix"),
    ("ambiguous-prefix", "dddddddd", [], "ok", "two live ids share the prefix"),
    (
        "recorded-pane-wins",
        "33333333",
        [{"session_id": "33333333-7777-4000-8000-000000000007", "pane": "7"}],
        "ok",
        "unnamed session whose recorded pane still exists — the recorded pane is "
        "returned because the name check passes on an empty name",
    ),
    (
        "recorded-pane-stale-title",
        "22222222",
        [{"session_id": "22222222-6666-4000-8000-000000000006", "pane": "11"}],
        "ok",
        "recorded pane 11 exists but is titled Other Task, so the name match runs "
        "and finds no pane titled Renamed Task",
    ),
    (
        "name-match",
        "bbbbbbbb",
        [],
        "ok",
        "the ordinary path: no records, the registry name matches one pane title",
    ),
    (
        "name-match-strips-glyph",
        "aaaaaaaa",
        [],
        "ok",
        "the pane title carries a leading status glyph the comparison strips",
    ),
    ("unnamed-no-recorded-pane", "cccccccc", [], "ok", "live but unnamed, no records"),
    ("recorded-pane-gone", "11111111", [], "ok", "no pane carries the session's name"),
    ("two-panes-one-title", "eeeeeeee", [], "ok", "two panes strip to the same title"),
    ("pane-read-timeout", "bbbbbbbb", [], "timeout", "both attempts timed out"),
    ("pane-read-unreadable", "bbbbbbbb", [], "unreadable", "the mux socket did not answer"),
]


def write_json(path, value):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as handle:
        # Compact, because that is what `wezterm cli list --format json` actually
        # emits: this file is a CAPTURE, and pretty-printing it would be a
        # formatting the real tool never produces. The reader parses it with
        # json.Unmarshal, so the layout carries no meaning either way — but a
        # pretty-printed capture also costs ~180 diff lines, and the PR reviewer
        # parks any PR over 1200 added lines. Inspect with `jq` when reading.
        json.dump(value, handle, separators=(",", ":"), sort_keys=False)
        handle.write("\n")


def load_module():
    spec = importlib.util.spec_from_file_location("wnm", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def main():
    write_json(os.path.join(OUT, "panes.json"), PANES)
    for pid, session_id, name, status in REGISTRY:
        write_json(
            os.path.join(OUT, "registry", "%d.json" % pid),
            {
                "sessionId": session_id,
                "pid": pid,
                "status": status,
                "name": name,
                "cwd": "/Users/operator/vault",
            },
        )

    module = load_module()
    registry = {session_id: name for _, session_id, name, _ in REGISTRY}
    pmap = {str(p["pane_id"]): p for p in PANES}

    rows = []
    for name, session_id, records, pane_read, note in CASES:
        # A failed pane read is the Python's `None`, and pane_read_refusal names
        # which failure it was from this module global.
        module._pane_read_failure = None
        panes = pmap
        if pane_read == "timeout":
            module._pane_read_failure = module.PANE_FAIL_TIMEOUT
            panes = None
        elif pane_read == "unreadable":
            module._pane_read_failure = module.PANE_FAIL_UNREADABLE
            panes = None
        pane, reason = module.pane_for_maps(session_id, registry, panes, records)
        rows.append(
            {
                "name": name,
                "session_id": session_id,
                "records": records,
                "pane_read": pane_read,
                "want_pane": pane or "",
                "want_reason": reason or "",
                "note": note,
            }
        )

    # The unreadable-registry branch is not reachable through pane_for_maps' own
    # inputs from a dict, so it is captured by handing the Python `None` — the
    # same value its read_registry returns for an unreadable directory.
    module._pane_read_failure = None
    pane, reason = module.pane_for_maps("bbbbbbbb", None, pmap, [])
    rows.append(
        {
            "name": "registry-unreadable",
            "session_id": "bbbbbbbb",
            "records": [],
            "pane_read": "ok",
            "want_pane": pane or "",
            "want_reason": reason or "",
            "note": "an unreadable registry cannot decide liveness",
            "registry_unreadable": True,
        }
    )

    with open(os.path.join(OUT, "golden.jsonl"), "w", encoding="utf-8") as handle:
        for row_data in rows:
            handle.write(json.dumps(row_data, sort_keys=True) + "\n")

    print("wrote %d cases to %s" % (len(rows), OUT))
    for row_data in rows:
        print("  %-26s pane=%-4r reason=%s"
              % (row_data["name"], row_data["want_pane"], row_data["want_reason"][:70]))


if __name__ == "__main__":
    main()
