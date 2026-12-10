#!/usr/bin/env python3
"""Capture the decision-park fixtures from `scripts/decision-park-resume.py`.

This is the ORACLE step for the Go port. It runs the real Python over a fixed case
set and records each case's `decide()` output as JSON in `cases.json`. The Go test
(`pkg/decision_park_test.go`) replays the same inputs through the Go decider and
asserts the same rows, unread set and candidate count.

Kept in testdata for provenance — it needs the Python, which the port deletes, so
it is a one-time capture, not a test. Regeneration is byte-identical: run it from
the repo root with the Python still present:

    python3 testdata/decisionpark/capture.py
"""
import importlib.util
import io
import json
import os
import shutil
import tempfile
from contextlib import redirect_stderr, redirect_stdout

HERE = os.path.dirname(os.path.abspath(__file__))
SCRIPTS = os.path.join(os.path.dirname(os.path.dirname(HERE)), "scripts")
_spec = importlib.util.spec_from_file_location(
    "decision_park_resume", os.path.join(SCRIPTS, "decision-park-resume.py"))
dpr = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(dpr)

NOW = 1_800_000_000.0
TURN = "2026-11-05T00:00:00Z"
AFTER = "2026-11-06T00:00:00Z"
BEFORE = "2026-11-04T00:00:00Z"

# Each case: tasks (name -> frontmatter dict), deps (name -> frontmatter dict),
# transcripts (sid -> last_message), verdicts (sid -> word), store (task -> [epochs]).
CASES = [
    {
        "name": "kind_a_fires_when_approval_later",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": AFTER}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "kind_a_requires_approval_to_postdate_turn",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": BEFORE}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "kind_a_fires_for_reapproved_row",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": BEFORE, "reapproved_at": AFTER}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "kind_a_control_preserved_approval_not_reapproved",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": BEFORE}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "kind_d_fires_when_dependency_completed_after",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "blocked_by": "'[[Dep Done]]'"}},
        "deps": {"Dep Done": {"status": "completed", "claude_session_id": "", "completed_date": AFTER}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "kind_d_hold_does_not_fire",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "blocked_by": "'[[Dep Held]]'"}},
        "deps": {"Dep Held": {"status": "hold", "claude_session_id": ""}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "empty_blocked_by_is_not_a_cleared_wait",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "blocked_by": "[]"}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "resume_cap_crash_loop",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": AFTER}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
        "store": {"A Row": [NOW - 60, NOW - 60, NOW - 60]},
    },
    {
        "name": "unread_reapproved_at",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": AFTER, "reapproved_at": "not-a-date"}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "unread_dependency_no_completed_date",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "blocked_by": "'[[Dep Undated]]'"}},
        "deps": {"Dep Undated": {"status": "completed", "claude_session_id": ""}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "ABSENT"},
    },
    {
        "name": "live_session_not_candidate",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": AFTER}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "LIVE"},
    },
    {
        "name": "unknown_verdict_unread",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "sid-1", "approved_at": AFTER}},
        "transcripts": {"sid-1": TURN},
        "verdicts": {"sid-1": "UNKNOWN"},
    },
    {
        "name": "null_session_id_not_candidate",
        "tasks": {"A Row": {"status": "in_progress", "claude_session_id": "null", "approved_at": AFTER}},
        "verdicts": {"null": "ABSENT"},
    },
    {
        "name": "terminal_task_not_candidate",
        "tasks": {"Done Row": {"status": "completed", "claude_session_id": "sid-9", "approved_at": AFTER}},
        "verdicts": {"sid-9": "ABSENT"},
    },
    {
        "name": "unreadable_tasks_dir",
        "tasks": {},
        "missing_tasks_dir": True,
        "verdicts": {},
    },
]


def task_body(fm):
    return "---\n" + "".join(f"{k}: {v}\n" for k, v in fm.items()) + "---\n\n# Impact\n"


def run_case(case):
    root = tempfile.mkdtemp()
    try:
        vault = os.path.join(root, "vault")
        tasks = os.path.join(vault, "25 Tasks")
        projects = os.path.join(root, "projects")
        store_dir = os.path.join(root, "store")
        handback = os.path.join(root, "handback")
        for d in (tasks, projects, store_dir, handback):
            os.makedirs(d, exist_ok=True)
        for name, fm in case.get("tasks", {}).items():
            with open(os.path.join(tasks, name + ".md"), "w", encoding="utf-8") as fh:
                fh.write(task_body(fm))
        for name, fm in case.get("deps", {}).items():
            with open(os.path.join(tasks, name + ".md"), "w", encoding="utf-8") as fh:
                fh.write(task_body(fm))
        project = os.path.join(projects, "-Users-someone-vault")
        os.makedirs(project, exist_ok=True)
        for sid, last in case.get("transcripts", {}).items():
            with open(os.path.join(project, sid + ".jsonl"), "w", encoding="utf-8") as fh:
                fh.write(json.dumps({"type": "user", "timestamp": "2026-11-01T00:00:00Z"}) + "\n")
                fh.write(json.dumps({"type": "assistant", "timestamp": last}) + "\n")
        verdicts = case.get("verdicts", {})

        orig_projects = dpr.PROJECTS_DIR
        orig_store = dpr.store_path
        k = dpr.keepalive()
        orig_verdict = k.session_verdict
        try:
            dpr.PROJECTS_DIR = projects
            k.session_verdict = lambda sid: verdicts.get(sid, "ABSENT")
            dpr.store_path = lambda v, task: os.path.join(store_dir, task.replace(" ", "-") + ".json")
            for name, stamps in case.get("store", {}).items():
                for stamp in stamps:
                    dpr.record(vault, name, "sid-1", stamp)
            tasks_dir = os.path.join(root, "nope") if case.get("missing_tasks_dir") else tasks
            digest = os.path.join(handback, "2026-11-13T00-15Z.digest")
            argv = ["--vault", vault, "--tasks-dir", tasks_dir, "--now", str(NOW),
                    "--persist-beside", digest, "--json"]
            out = io.StringIO()
            with redirect_stdout(out), redirect_stderr(io.StringIO()):
                rc = dpr.main(argv)
            # `--json` only emits JSON on the ok path; a failed read prints text and
            # returns 1, so record just the ok flag for it (the Go test asserts the
            # same failure without comparing the OS-specific reason text).
            result = json.loads(out.getvalue()) if rc == 0 else {"ok": False}
        finally:
            dpr.PROJECTS_DIR = orig_projects
            k.session_verdict = orig_verdict
            dpr.store_path = orig_store
        return {"name": case["name"], "case": case, "exit": rc, "expect": result}
    finally:
        shutil.rmtree(root, ignore_errors=True)


def main():
    captured = [run_case(case) for case in CASES]
    out_path = os.path.join(HERE, "cases.json")
    with open(out_path, "w", encoding="utf-8") as fh:
        json.dump({"captured_at_claude_supervisor": "9c01b8b49", "now": NOW, "cases": captured},
                  fh, indent=2, sort_keys=True)
        fh.write("\n")
    print(f"wrote {len(captured)} cases to {out_path}")


if __name__ == "__main__":
    main()
