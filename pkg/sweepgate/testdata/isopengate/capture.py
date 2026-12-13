#!/usr/bin/env python3
"""Capture `testdata/isopengate/golden.jsonl` from the Python reference.

The reference is `scripts/who-needs-me.py` in this repo. Its `is_open_gate` is
the rule `pkg/sweepgate.IsOpenGate` ports; a case that disagrees with this
golden is the port's bug, never the golden's.

Regenerate after ANY change to the reference's gate rule:

    python3 pkg/sweepgate/testdata/isopengate/capture.py

The script imports the reference as a module (its `main()` runs only under
`__main__`), so nothing in the script's top level executes.
"""

import importlib.util
import json
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", "..", ".."))
REFERENCE = os.path.join(REPO, "scripts", "who-needs-me.py")
OUT = os.path.join(HERE, "golden.jsonl")


def load_reference():
    spec = importlib.util.spec_from_file_location("who_needs_me_ref", REFERENCE)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


# Each case: the record, the pane set that is itself open gates, the anchored
# task's status (None = no task store), and whether panels are counted.
CASES = [
    # --- the four branches the port already had -----------------------------
    {
        "name": "answered is not a gate",
        "record": {"session_id": "s1", "kind": "permission", "state": "answered"},
        "note": "answered() short-circuits before any context branch",
    },
    {
        "name": "idle kind is not a gate",
        "record": {"session_id": "s1", "kind": "idle", "state": "open"},
        "note": "only permission and question kinds can be gates",
    },
    {
        "name": "parked verb is not a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "detail": "later (on CI): re-run the suite",
        },
        "note": "is_parked_verb short-circuits on the later (on form",
    },
    {
        "name": "raised permission gate",
        "record": {
            "session_id": "s1",
            "kind": "permission",
            "state": "open",
            "detail": "Allow?",
        },
        "note": "the plain positive case",
    },
    # --- rendered panel ------------------------------------------------------
    {
        "name": "rendered Stop panel is not a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "event": "Stop",
            "detail": "👤 You: pick — 1. ship it · 2. hold",
        },
        "note": "is_rendered_panel with include_panels false",
    },
    {
        "name": "rendered Stop panel counts when include_panels",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "event": "Stop",
            "detail": "👤 You: pick — 1. ship it · 2. hold",
        },
        "include_panels": True,
        "note": "the knob: the same record IS a gate for enumeration",
    },
    # --- reapable ------------------------------------------------------------
    {
        "name": "close gate on a completed task is not a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "detail": "👤 You: approve: /vault-cli:session-close",
        },
        "task_status": "completed",
        "note": "is_reapable: the work is done, nothing is blocked",
    },
    {
        "name": "close gate on an in_progress task is a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "detail": "👤 You: approve: /vault-cli:session-close",
        },
        "task_status": "in_progress",
        "note": "same closer, live task — a real gate",
    },
    {
        "name": "close gate with no task store is a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "detail": "👤 You: approve: /vault-cli:session-close",
        },
        "task_status": None,
        "note": "fails safe: no resolver leaves it a gate",
    },
    {
        "name": "pick-form close gate on a completed task is not a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "detail": "👤 You: pick — 1. /vault-cli:session-close (recommended) · 2. keep working",
        },
        "task_status": "completed",
        "note": "the second sanctioned close form, through _PICK_FIRST",
    },
    {
        "name": "pick-form menu whose first disposition is not close is a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "detail": "👤 You: pick — 1. keep SC3 as designed · 2. narrow it",
        },
        "task_status": "completed",
        "note": "a pick menu offering other work is not a close gate",
    },
    {
        "name": "parked verb mentioning session-close is not a close gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "detail": "later (on CI): approve: /vault-cli:session-close",
        },
        "task_status": "completed",
        "note": "a deferral that names the verb is not a close gate",
    },
    # --- peer gate -----------------------------------------------------------
    {
        "name": "closer restating an open pane is not a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "pane": "17",
            "detail": "👤 You: review: the approval in pane 285 is yours alone",
        },
        "open_panes": ["285"],
        "note": "names_peer_gate: pane 285 already carries the decision",
    },
    {
        "name": "closer naming a pane that is not open is a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "pane": "17",
            "detail": "👤 You: review: the approval in pane 285 is yours alone",
        },
        "open_panes": ["300"],
        "note": "a mention that is not an open gate is left alone",
    },
    {
        "name": "closer naming its own pane is a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "pane": "285",
            "detail": "👤 You: approve: pane 285 is waiting on you",
        },
        "open_panes": ["285"],
        "note": "mine is excluded from the peer test",
    },
    {
        "name": "closer with no pane set is a gate",
        "record": {
            "session_id": "s1",
            "kind": "question",
            "state": "open",
            "pane": "17",
            "detail": "👤 You: review: the approval in pane 285 is yours alone",
        },
        "open_panes": [],
        "note": "empty pane set degrades to the text-only rule",
    },
]


def main():
    ref = load_reference()
    with open(OUT, "w", encoding="utf-8") as handle:
        for case in CASES:
            record = case["record"]
            panes = frozenset(case.get("open_panes") or [])
            status = case.get("task_status")
            task_status = None if status is None else (lambda _rec, s=status: s)
            want = ref.is_open_gate(
                record,
                open_panes=panes,
                task_status=task_status,
                include_panels=case.get("include_panels", False),
            )
            row = {
                "name": case["name"],
                "record": record,
                "open_panes": sorted(panes),
                "task_status": status,
                "include_panels": case.get("include_panels", False),
                "want": want,
                "note": case.get("note", ""),
            }
            handle.write(json.dumps(row, ensure_ascii=False) + "\n")
    print("wrote", OUT, len(CASES), "cases")


if __name__ == "__main__":
    sys.exit(main())
