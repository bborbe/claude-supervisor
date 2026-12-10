#!/usr/bin/env python3
"""Capture parity fixtures for the `session-holds` port (batch 6).

The oracle is `scripts/session-holds.py` at the branch cut, BEFORE its deletion.
Never regenerate this from the Go's own output: that would make the comparison
self-referential and the fixture would pin nothing.

Run against a checkout that still carries the Python:

    python3 -I testdata/cmdhelpers/capture_batch6.py <checkout>/scripts testdata/cmdhelpers

Every case carries a DECLARATIVE `state` block — the store, the registry, the role
map and the panes — so the Go test replays exactly the input that produced the
expectation instead of guessing it from the case name. `apply_state` is the only
place that touches the Python's module state, and the Go test mirrors it.

Three values are normalised because they are clock-, host- or temp-dependent, and
the SHAPE is what the fixture pins:

  * RFC3339 timestamps -> `<TS>`   (a `hold`'s `held_at`, the `--json` document)
  * age tokens         -> `<AGE>`  (`12m` / `4h` / `3d`)
  * the registry dir   -> `<REGISTRY>`, and the invocation that prints it -> `<CLI>`
"""
import contextlib
import importlib.util
import io
import json
import os
import re
import sys
import tempfile

HELD = "aaaaaaaa-1111-2222-3333-444444444444"
NEAR_MISS = "aaaaaaab-1111-2222-3333-444444444444"
OTHER = "bbbbbbbb-1111-2222-3333-444444444444"
LIVE = "cccccccc-1111-2222-3333-444444444444"
DEAD = "dddddddd-1111-2222-3333-444444444444"
WINDOW_SESSION = "eeeeeeee-1111-2222-3333-444444444444"
WINDOW_NAME = "⚙ held"

HOLD_WINDOW = 11
AGENT_WINDOW = 9
HOLD_PANE = 874
AGENT_PANE = 1204

_TS = re.compile(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ")
_AGE = re.compile(r"(?<![0-9A-Za-z-])\d+[mhd](?![0-9A-Za-z])")
_CLI = re.compile(r"session-holds\.py|claude-wrapper session-holds")


def norm(text):
    return _AGE.sub("<AGE>", _TS.sub("<TS>", _CLI.sub("<CLI>", text)))


def load(scripts):
    path = os.path.join(scripts, "session-holds.py")
    spec = importlib.util.spec_from_file_location("session_holds", path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def apply_state(sh, state):
    """Point every module-level path at a fresh temp dir and seed the state."""
    root = tempfile.mkdtemp()
    sh.HOLDS = os.path.join(root, "session-holds.json")
    sh.LOCK = sh.HOLDS + ".lock"
    sh.ROLE_MAP = os.path.join(root, "wezterm-role-map.json")
    sh.REGISTRY = os.path.join(root, "sessions")
    os.makedirs(sh.REGISTRY)

    if "store_raw" in state:
        with open(sh.HOLDS, "w", encoding="utf-8") as handle:
            handle.write(state["store_raw"])
    elif "holds" in state:
        document = {"version": 1, "holds": {}}
        for sid, reason, held_at in state["holds"]:
            document["holds"][sid] = {
                "reason": reason, "held_at": held_at, "held_by": "operator"}
        with open(sh.HOLDS, "w", encoding="utf-8") as handle:
            json.dump(document, handle, indent=2, sort_keys=True)
            handle.write("\n")

    for index, (sid, name) in enumerate(state.get("registry", [])):
        with open(os.path.join(sh.REGISTRY, "%d.json" % index), "w", encoding="utf-8") as handle:
            json.dump({"sessionId": sid, "name": name}, handle)

    if "role_map" in state:
        with open(sh.ROLE_MAP, "w", encoding="utf-8") as handle:
            if isinstance(state["role_map"], str):
                handle.write(state["role_map"])
            else:
                json.dump(state["role_map"], handle)

    panes = state.get("panes", "empty")
    if panes == "failed":
        sh.panes = lambda: None
    elif isinstance(panes, str):
        sh.panes = lambda: []
    else:
        sh.panes = lambda: panes

    live = state.get("live")
    if live is not None:
        sh.live_sessions = lambda: set(live)
    else:
        sh.live_sessions = lambda: set()
    return root


def run(sh, argv):
    out, err = io.StringIO(), io.StringIO()
    with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
        rc = sh.main(argv)
    return rc, out.getvalue(), err.getvalue()


def main():
    scripts = sys.argv[1]
    outdir = sys.argv[2]
    sh = load(scripts)
    cases = []

    def case(name, argv, state=None):
        root = apply_state(sh, state or {})
        rc, stdout, stderr = run(sh, argv)
        cases.append({
            "name": name,
            "args": argv,
            "exit": rc,
            "stdout": norm(stdout.replace(root, "<REGISTRY>")),
            "stderr": norm(stderr.replace(root, "<REGISTRY>")),
            "state": state or {},
        })

    # -- is-held: the store's two directions, and its tolerant reader ---------
    case("is_held_store", ["is-held", HELD],
         {"holds": [[HELD, "operator: do not work on this", "2026-12-10T08:00:00Z"]]})
    case("is_held_near_miss", ["is-held", NEAR_MISS],
         {"holds": [[HELD, "held", "2026-12-10T08:00:00Z"],
                    [OTHER, "other", "2026-12-10T08:00:00Z"]]})
    case("is_held_empty_store", ["is-held", HELD])
    case("is_held_corrupt_store", ["is-held", HELD], {"store_raw": "{not json"})
    case("is_held_wrong_shape", ["is-held", HELD],
         {"store_raw": json.dumps({"version": 1, "holds": ["not", "a", "dict"]})})

    # -- hold: new, flag-first, re-hold keeps held_at, unresolvable -----------
    case("hold_new", ["hold", HELD, "--reason", "operator: leave it", "--by", "operator"])
    case("hold_flag_first", [HELD, "--reason", "bare target means hold", "--by", "operator"])
    case("hold_rehold", ["hold", HELD, "--reason", "second", "--by", "operator"],
         {"holds": [[HELD, "first", "2026-12-01T00:00:00Z"]]})
    case("hold_equals_form", ["hold", HELD, "--reason=operator: equals form", "--by=operator"])
    case("hold_unresolvable", ["hold", "not-a-uuid-and-not-a-pane", "--reason", "x"])

    # -- release -------------------------------------------------------------
    case("release_held", ["release", HELD],
         {"holds": [[HELD, "operator: leave it", "2026-12-01T00:00:00Z"]]})
    case("release_flag_first", ["--release", HELD],
         {"holds": [[HELD, "operator: leave it", "2026-12-01T00:00:00Z"]]})
    case("release_not_held", ["release", OTHER],
         {"holds": [[HELD, "held", "2026-12-01T00:00:00Z"]]})
    case("release_unresolvable", ["release", "not-a-uuid-and-not-a-pane"])

    # -- list: empty, flag-first, mixed, json --------------------------------
    case("list_empty", ["list"])
    case("list_flag", ["--list"])
    case("list_mixed", ["list"],
         {"holds": [[LIVE, "live one", "2026-12-01T00:00:00Z"],
                    [DEAD, "dead one", "2026-12-02T00:00:00Z"]],
          "registry": [[LIVE, "⚙ live"]],
          "live": [LIVE]})
    case("list_json", ["list", "--json"],
         {"holds": [[LIVE, "live one", "2026-12-01T00:00:00Z"],
                    [DEAD, "dead one", "2026-12-02T00:00:00Z"]]})

    # -- the Hold WINDOW: position alone is a hold, both directions -----------
    windows = {
        "role_map": {"Hold": {"window_id": HOLD_WINDOW},
                     "Agents": {"window_id": AGENT_WINDOW}},
        "registry": [[WINDOW_SESSION, WINDOW_NAME]],
        "panes": [{"pane_id": HOLD_PANE, "window_id": HOLD_WINDOW,
                   "title": "✳ " + WINDOW_NAME},
                  {"pane_id": AGENT_PANE, "window_id": AGENT_WINDOW,
                   "title": "✳ " + WINDOW_NAME}],
    }
    case("is_held_hold_window_pane", ["is-held", str(HOLD_PANE)], windows)
    case("is_held_outside_window", ["is-held", str(AGENT_PANE)], windows)
    case("is_held_hold_window_session", ["is-held", WINDOW_SESSION], windows)
    case("is_held_explicit_beats_window", ["is-held", WINDOW_SESSION],
         dict(windows, holds=[[WINDOW_SESSION, "operator: leave it", "2026-01-01T00:00:00Z"]]))

    # -- the fallback to explicit holds only ---------------------------------
    pane_only = {
        "registry": [[WINDOW_SESSION, WINDOW_NAME]],
        "panes": [{"pane_id": HOLD_PANE, "window_id": HOLD_WINDOW,
                   "title": "✳ " + WINDOW_NAME}],
    }
    case("is_held_missing_role_map", ["is-held", str(HOLD_PANE)], pane_only)
    case("is_held_role_map_without_hold", ["is-held", str(HOLD_PANE)],
         dict(pane_only, role_map={"Agents": {"window_id": AGENT_WINDOW}}))
    case("is_held_unreadable_role_map", ["is-held", str(HOLD_PANE)],
         {"role_map": "{not json"})
    case("is_held_non_integer_window", ["is-held", str(HOLD_PANE)],
         {"role_map": {"Hold": {"window_id": str(HOLD_WINDOW)}}})

    # -- the third state: a FAILED read is not "not held" --------------------
    case("is_held_failed_pane_read", ["is-held", str(HOLD_PANE)],
         dict(windows, panes="failed"))
    case("is_held_empty_pane_list", ["is-held", str(HOLD_PANE)],
         dict(windows, panes="empty"))

    document = {
        "source": "scripts/session-holds.py",
        "captured": "2026-12-10",
        "notes": "Each case carries the declarative state it ran against. "
                 "Timestamps -> <TS>, ages -> <AGE>, the registry dir -> <REGISTRY>, "
                 "the invocation -> <CLI>.",
        "cases": cases,
    }
    path = os.path.join(outdir, "session_holds.json")
    with open(path, "w", encoding="utf-8") as handle:
        json.dump(document, handle, indent=2, ensure_ascii=False)
        handle.write("\n")
    print("wrote %d cases to %s" % (len(cases), path))


if __name__ == "__main__":
    main()
