#!/usr/bin/env python3
"""Capture goldens for the who-needs-me function surface from the Python reference.

Every golden here is produced by calling the Python implementation in
`scripts/who-needs-me.py` — never by hand, and never from Go output. Re-run this
after any change to the Python reference; a golden that disagrees with the Python
is the bug.

    python3 testdata/wnmsurface/capture.py

Writes `<case>/input.json` and `<case>/golden.json` beside this file.

Isolation: `SESSIONS_DIR`, `PROJECTS_DIR` and `ATTENTION_STATE_DIR` are pointed at
a temp tree before the reference is imported, and `OBSIDIAN` is monkeypatched per
case, so no capture reads this host's live state. Transcript fixtures are supplied
through the record's own `transcript` key (the reference honours it), which keeps
each case's input self-describing.
"""

import importlib.util
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
import time

# Importing the reference must not write `scripts/__pycache__/`, which the repo
# tracks: a regenerated .pyc shows the worktree dirty after every capture run and
# would land in the PR as noise.
sys.dont_write_bytecode = True

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent.parent
REFERENCE = REPO / "scripts" / "who-needs-me.py"

_TMP = tempfile.mkdtemp(prefix="wnm-capture-")
_TMP_PATH = pathlib.Path(_TMP)
(_TMP_PATH / "projects" / "proj").mkdir(parents=True)
(_TMP_PATH / "sessions").mkdir()
(_TMP_PATH / "state").mkdir()

os.environ["PROJECTS_DIR"] = str(_TMP_PATH / "projects")
os.environ["SESSIONS_DIR"] = str(_TMP_PATH / "sessions")
os.environ["ATTENTION_STATE_DIR"] = str(_TMP_PATH / "state")
# Point the attention store at a dead port and shorten the timeout, so `load()`
# exercises its event-log/legacy fallback instead of reading this host's live
# store. Without this the capture leaks real gate rows into a committed golden.
os.environ["ATTENTION_STORE_URL"] = "http://127.0.0.1:1"
os.environ["ATTENTION_STORE_TIMEOUT"] = "0.2"


def load_reference():
    spec = importlib.util.spec_from_file_location("who_needs_me", REFERENCE)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def write(case, given, golden):
    d = HERE / case
    d.mkdir(parents=True, exist_ok=True)
    (d / "input.json").write_text(json.dumps(given, indent=2, sort_keys=True) + "\n")
    (d / "golden.json").write_text(json.dumps(golden, indent=2, sort_keys=True) + "\n")
    print(f"  {case}: {json.dumps(golden, sort_keys=True)[:110]}")


def transcript(name, *blocks):
    """Write a transcript whose assistant blocks are the given texts, in order."""
    path = _TMP_PATH / "projects" / "proj" / f"{name}.jsonl"
    lines = [
        json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": b}]}})
        for b in blocks
    ]
    path.write_text("\n".join(lines) + "\n")
    return str(path)


def transcript_for(sid, *blocks):
    """A transcript resolvable by session id, for the age probe."""
    path = _TMP_PATH / "projects" / "proj" / f"{sid}.jsonl"
    lines = [
        json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": b}]}})
        for b in blocks
    ]
    path.write_text("\n".join(lines) + "\n")
    return path


# --- is_live ---------------------------------------------------------------
#
# Two clauses: a READABLE pane map that lacks the pane drops the row (None keeps
# it, {} drops everything), except a store-vouched row with pane "" which is
# exempt; and a `quiet` set drops the row unless the registry was unreadable.

def capture_is_live(wnm):
    panes = {"134": {"pane_id": 134}, "6": {"pane_id": 6}}
    cases = {
        "live-vouched-paneless-survives": (
            {"session_id": "s1", "pane": "", "store_vouched": True},
            panes,
            set(),
        ),
        "live-unvouched-paneless-drops": (
            {"session_id": "s2", "pane": "", "store_vouched": False},
            panes,
            set(),
        ),
        "live-readable-map-missing-pane-drops": (
            {"session_id": "s3", "pane": "999", "store_vouched": False},
            panes,
            set(),
        ),
        "live-nil-map-keeps": (
            {"session_id": "s4", "pane": "999", "store_vouched": False},
            None,
            set(),
        ),
        "live-empty-map-drops-everything": (
            {"session_id": "s5", "pane": "134", "store_vouched": True},
            {},
            set(),
        ),
        "live-quiet-drops": (
            {"session_id": "s6", "pane": "134", "store_vouched": True},
            panes,
            {"s6"},
        ),
        "live-not-quiet-keeps": (
            {"session_id": "s7", "pane": "134", "store_vouched": True},
            panes,
            {"other"},
        ),
    }
    for name, (rec, pmap, quiet) in cases.items():
        write(
            f"is_live/{name}",
            {"rec": rec, "pmap": pmap, "quiet": sorted(quiet)},
            bool(wnm.is_live(rec, pmap, quiet)),
        )


# --- wezterm_panes ---------------------------------------------------------
#
# The reference shells out to `wezterm cli list --format json`. A stub binary on
# PATH exercises the real parse and the pane_id keying without a live mux; a
# failing stub exercises the None refusal.

def capture_wezterm_panes(wnm):
    listing = HERE / "wezterm_panes" / "live-listing.json"
    with tempfile.TemporaryDirectory() as tmp:
        stub = pathlib.Path(tmp) / "wezterm"
        stub.write_text(
            "#!/bin/sh\n"
            "if [ \"$STUB_FAIL\" = \"1\" ]; then echo 'mux not running' >&2; exit 1; fi\n"
            f"cat {listing}\n"
        )
        stub.chmod(0o755)
        old_path = os.environ["PATH"]
        os.environ["PATH"] = tmp + os.pathsep + old_path
        try:
            os.environ.pop("STUB_FAIL", None)
            got = wnm.wezterm_panes()
            write(
                "wezterm_panes/live-listing",
                {"source": "wezterm_panes/live-listing.json", "stub": "exit 0"},
                {k: v["pane_id"] for k, v in got.items()},
            )
            os.environ["STUB_FAIL"] = "1"
            write(
                "wezterm_panes/unreadable-is-none",
                {"source": "none", "stub": "exit 1"},
                wnm.wezterm_panes(),
            )
        finally:
            os.environ.pop("STUB_FAIL", None)
            os.environ["PATH"] = old_path


# --- closer_from_transcript ------------------------------------------------
#
# Dialect order: a `👤 You:` line wins; a resume block is read only when no
# `👤 You:` line exists; a condensed `📌` closer or a standalone `⏰ Ends:` line
# is returned whole. The golden is whatever the reference returns — this table is
# the input, not the expectation.

def capture_closer_from_transcript(wnm):
    cases = {
        "closer-you-line": ["👤 You: approve: gh pr merge 12 --merge"],
        "closer-you-line-wins-over-next": [
            "👤 You: approve: run the migration\n⏰ Next: wait for CI"
        ],
        "closer-next-only": ["⏰ Next: run `make precommit`"],
        "closer-panel": ["📌 Task: [Foo](obsidian://open?vault=v&file=25%20Tasks%2FFoo)"],
        "closer-ends-only": ["⏰ Ends: when the build finishes"],
        "closer-absent": ["Just prose with no closer line at all."],
        "closer-nothing": ["👤 You: nothing"],
        "closer-parked": ["👤 You: later (on CI green): merge the PR"],
    }
    for name, blocks in cases.items():
        path = transcript(name, *blocks)
        rec = {"session_id": name, "transcript": path}
        write(
            f"closer_from_transcript/{name}",
            {"blocks": blocks},
            wnm.closer_from_transcript(rec),
        )


# --- reclassify_idle -------------------------------------------------------
#
# An `idle` record is re-derived from the transcript. An absent, `nothing`, or
# parked closer leaves it idle; anything else becomes a `question` carrying the
# ask as `detail`.

def capture_reclassify_idle(wnm):
    cases = {
        "idle-with-ask-becomes-question": (
            {"session_id": "r1", "kind": "idle"},
            ["👤 You: approve: deploy the fix"],
        ),
        "idle-nothing-stays-idle": (
            {"session_id": "r2", "kind": "idle"},
            ["👤 You: nothing"],
        ),
        "idle-parked-stays-idle": (
            {"session_id": "r3", "kind": "idle"},
            ["👤 You: later (on CI green): merge"],
        ),
        "idle-no-closer-stays-idle": (
            {"session_id": "r4", "kind": "idle"},
            ["plain prose, no closer"],
        ),
        "non-idle-passes-through": (
            {"session_id": "r5", "kind": "permission"},
            ["👤 You: approve: deploy the fix"],
        ),
    }
    for name, (rec, blocks) in cases.items():
        rec = dict(rec, transcript=transcript(name, *blocks))
        got = wnm.reclassify_idle(rec)
        # The record is echoed back with the `transcript` key, whose value is a
        # temp path — strip it so the committed golden is reproducible.
        got = {k: v for k, v in got.items() if k != "transcript"}
        write(
            f"reclassify_idle/{name}",
            {"rec": {k: v for k, v in rec.items() if k != "transcript"}, "blocks": blocks},
            got,
        )


# --- is_open_gate ----------------------------------------------------------
#
# `open_panes` and `task_status` carry the context-dependent classes; both default
# to absent, which degrades to the text-only rule. `include_panels` separates a
# block from a soft signal.

def capture_is_open_gate(wnm):
    base = {"session_id": "g0", "pane": "134", "ts": 1}
    cases = {
        "gate-open-question": (dict(base, kind="question", state="open"), {}, False),
        "gate-answered": (dict(base, kind="question", state="answered"), {}, False),
        "gate-kind-idle": (dict(base, kind="idle", state="open"), {}, False),
        "gate-parked-detail": (
            dict(base, kind="question", state="open",
                 detail="later (on CI green): merge the PR"),
            {},
            False,
        ),
        "gate-stop-panel-excluded": (
            dict(base, kind="question", state="open", event="Stop",
                 detail="👤 You: approve: deploy"),
            {},
            False,
        ),
        "gate-stop-panel-included": (
            dict(base, kind="question", state="open", event="Stop",
                 detail="👤 You: approve: deploy"),
            {"include_panels": True},
            True,
        ),
        "gate-peer-pane-named": (
            dict(base, kind="question", state="open", event="Notification",
                 detail="the approval in pane 999 is yours alone"),
            {"open_panes": frozenset({"999"})},
            False,
        ),
    }
    for name, (rec, kwargs, _) in cases.items():
        got = wnm.is_open_gate(rec, **kwargs)
        write(
            f"is_open_gate/{name}",
            {
                "rec": rec,
                "open_panes": sorted(kwargs.get("open_panes", ())),
                "include_panels": kwargs.get("include_panels", False),
            },
            bool(got),
        )


# --- rendered_panels -------------------------------------------------------
#
# Rendered closers still waiting on the operator, oldest first; a superseded row
# (busy or resumed) leaves the list.

def capture_rendered_panels(wnm):
    recs = [
        {"session_id": "p1", "pane": "1", "ts": 20, "kind": "question",
         "state": "open", "event": "Stop", "detail": "👤 You: approve: second"},
        {"session_id": "p2", "pane": "2", "ts": 10, "kind": "question",
         "state": "open", "event": "Stop", "detail": "👤 You: approve: first"},
        {"session_id": "p3", "pane": "3", "ts": 30, "kind": "question",
         "state": "answered", "event": "Stop", "detail": "👤 You: approve: answered"},
        {"session_id": "p4", "pane": "4", "ts": 40, "kind": "permission",
         "state": "open", "event": "Notification", "detail": "approve: x"},
    ]
    got = wnm.rendered_panels(recs)
    write(
        "rendered_panels/default",
        {"records": recs, "busy_ids": [], "resumed_ids": []},
        [r["session_id"] for r in got],
    )
    got_sup = wnm.rendered_panels(recs, busy_ids=frozenset({"p2"}))
    write(
        "rendered_panels/superseded-leaves-list",
        {"records": recs, "busy_ids": ["p2"], "resumed_ids": []},
        [r["session_id"] for r in got_sup],
    )


# --- quiet_session_ids -----------------------------------------------------
#
# Quiet is BOTH signals: absent from the registry AND a transcript stale beyond
# LIVE_WINDOW. A store-vouched row is never quiet. An unreadable registry
# (`live_ids=None`) proves nothing, so nothing is quiet.

def capture_quiet_session_ids(wnm):
    old_window = wnm.LIVE_WINDOW
    wnm.LIVE_WINDOW = 300
    try:
        stale = transcript_for("q1", "old")
        old = time.time() - 3600
        os.utime(stale, (old, old))
        fresh = transcript_for("q2", "new")
        no_file = "q3"  # absent transcript reads as stale (inf)

        cases = {
            "quiet-unreadable-registry-is-empty": (
                [{"session_id": "q1"}], None
            ),
            "quiet-absent-and-stale": (
                [{"session_id": "q1"}], set()
            ),
            "quiet-absent-no-transcript-is-stale": (
                [{"session_id": no_file}], set()
            ),
            "quiet-fresh-transcript-is-live": (
                [{"session_id": "q2"}], set()
            ),
            "quiet-in-registry-is-live": (
                [{"session_id": "q1"}], {"q1"}
            ),
            "quiet-store-vouched-is-never-quiet": (
                [{"session_id": "q1", "store_vouched": True}], set()
            ),
        }
        for name, (records, live_ids) in cases.items():
            # Record the transcript ages too: the verdict depends on them, so a
            # golden without them cannot be replayed by a port that injects the age
            # probe rather than touching the filesystem.
            ages = {}
            for rec in records:
                sid = rec["session_id"]
                path = wnm.transcript_path(sid)
                ages[sid] = None if path is None else int(time.time() - os.path.getmtime(path))
            write(
                f"quiet_session_ids/{name}",
                {
                    "records": records,
                    "live_ids": None if live_ids is None else sorted(live_ids),
                    "ages_seconds": ages,
                    "live_window_seconds": 300,
                },
                sorted(wnm.quiet_session_ids(records, live_ids)),
            )
    finally:
        wnm.LIVE_WINDOW = old_window


# --- task_status_from_closer ----------------------------------------------
#
# The closer names its own task; the reference reads that vault file's
# `status:`. `OBSIDIAN` is monkeypatched to a temp vault so the case is portable.

def capture_task_status_from_closer(wnm):
    vault = _TMP_PATH / "obsidian" / "private-personal"
    task_dir = vault / "25 Tasks"
    task_dir.mkdir(parents=True, exist_ok=True)
    (task_dir / "Fixture Task.md").write_text("---\nstatus: completed\n---\n\n# Body\n")
    old = wnm.OBSIDIAN
    wnm.OBSIDIAN = str(_TMP_PATH / "obsidian")
    try:
        closer = (
            "📌 Task: [Fixture Task](obsidian://open?vault=private-personal"
            "&file=25%20Tasks%2FFixture%20Task)\n👤 You: approve: x"
        )
        cases = {
            "status-from-anchored-task": [closer],
            "status-none-without-anchor": ["👤 You: approve: no anchor here"],
            "status-none-when-file-missing": [
                "📌 Task: [Gone](obsidian://open?vault=private-personal"
                "&file=25%20Tasks%2FGone)\n👤 You: approve: x"
            ],
        }
        for name, blocks in cases.items():
            path = transcript(name, *blocks)
            rec = {"session_id": name, "transcript": path}
            write(
                f"task_status_from_closer/{name}",
                {"blocks": blocks},
                wnm.task_status_from_closer(rec),
            )
    finally:
        wnm.OBSIDIAN = old


# --- load ------------------------------------------------------------------
#
# who-needs-me's own feed reader: the store first, the `<sid>.events.jsonl` log
# second, the legacy `.<suffix>.json` snapshot merged last for sessions the
# primary did not cover, and the caller's own session dropped throughout.

def capture_load(wnm):
    """Each case owns its own state tree under `<case>/state/`.

    A shared tree cannot exercise the legacy-drop clause: the event log and the
    `.needs.json` snapshots must name the same session for the reference to have
    a covered row to drop, and the other cases must stay free of that overlap.
    The Go loader copies `<case>/state/` into a temp dir per case.
    """
    cases = {
        "needs-both-sources": (
            {"suffix": "needs", "me": None},
            {
                "s1.events.jsonl": json.dumps(
                    {"type": "open", "item_id": "i1", "session_id": "s1",
                     "kind": "question", "detail": "approve: x"}) + "\n",
                "s2.needs.json": json.dumps(
                    {"session_id": "s2", "kind": "permission", "detail": "approve: y"}),
            },
        ),
        "self-excluded": (
            {"suffix": "needs", "me": "s1"},
            {
                "s1.events.jsonl": json.dumps(
                    {"type": "open", "item_id": "i1", "session_id": "s1",
                     "kind": "question", "detail": "approve: self"}) + "\n",
                "s2.needs.json": json.dumps(
                    {"session_id": "s2", "kind": "permission", "detail": "approve: y"}),
            },
        ),
        "tool-suffix": (
            {"suffix": "tool", "me": None},
            {
                "s3.tool.json": json.dumps(
                    {"session_id": "s3", "kind": "question", "detail": "approve: z"}),
            },
        ),
        "legacy-covered-session-dropped": (
            {"suffix": "needs", "me": None},
            {
                "s1.events.jsonl": json.dumps(
                    {"type": "open", "item_id": "i1", "session_id": "s1",
                     "kind": "question", "detail": "approve: x"}) + "\n",
                "s1.needs.json": json.dumps(
                    {"session_id": "s1", "kind": "permission",
                     "detail": "approve: stale duplicate"}),
            },
        ),
    }
    old_state = wnm.STATE
    old_me = os.environ.pop("CLAUDE_CODE_SESSION_ID", None)
    try:
        for name, (given, files) in cases.items():
            state = HERE / "load" / name / "state"
            if state.exists():
                shutil.rmtree(state)
            state.mkdir(parents=True, exist_ok=True)
            for fname, body in files.items():
                (state / fname).write_text(body)
            wnm.STATE = str(state)
            os.environ.pop("CLAUDE_CODE_SESSION_ID", None)
            if given["me"]:
                os.environ["CLAUDE_CODE_SESSION_ID"] = given["me"]
            write(f"load/{name}", given, wnm.load(given["suffix"]))
    finally:
        wnm.STATE = old_state
        os.environ.pop("CLAUDE_CODE_SESSION_ID", None)
        if old_me is not None:
            os.environ["CLAUDE_CODE_SESSION_ID"] = old_me


def main():
    if not REFERENCE.exists():
        sys.exit(f"reference not found: {REFERENCE}")
    wnm = load_reference()
    print(f"capturing from {REFERENCE}")
    capture_is_live(wnm)
    capture_wezterm_panes(wnm)
    capture_closer_from_transcript(wnm)
    capture_reclassify_idle(wnm)
    capture_is_open_gate(wnm)
    capture_rendered_panels(wnm)
    capture_quiet_session_ids(wnm)
    capture_task_status_from_closer(wnm)
    capture_load(wnm)
    print("done")


if __name__ == "__main__":
    main()
