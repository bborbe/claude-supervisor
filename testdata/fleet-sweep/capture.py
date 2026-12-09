#!/usr/bin/env python3
"""Capture golden fixtures from claude-supervisor's fleet-sweep helper scripts.

Run against a checkout of claude-supervisor at a pinned revision:

    TZ=Europe/Berlin python3 -I capture.py <supervisor-checkout>/scripts <out-dir>

Emits one JSON file per module. The Go ports are asserted against these files, so
the oracle is the Python itself, captured before any deletion — never the Go's own
output.

The four modules captured here are the ones whose `.py` this port deletes:
`sweep-buckets.py`, `expired-defer.py`, `a2a-liveness.py` and `unclaimable-tasks.py`.
"""

import importlib.util
import json
import os
import shutil
import sys
import tempfile


def load(scripts_dir, name, filename):
    path = os.path.join(scripts_dir, filename)
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def write(out_dir, name, payload):
    target = os.path.join(out_dir, name + ".json")
    with open(target, "w") as handle:
        json.dump(payload, handle, indent=2, sort_keys=True, ensure_ascii=False)
        handle.write("\n")
    print("wrote", target)


def sweep_buckets(scripts_dir):
    module = load(scripts_dir, "sweep_buckets", "sweep-buckets.py")

    base_urls = [
        None, "", "http://localhost:18090", "http://localhost:18090/",
        "http://localhost:18090/sweep", "localhost:18090", "http://x?q=1",
        "http://x#frag", "  http://localhost:18090  ", "http://127.0.0.1:18091",
    ]
    resolved = []
    for value in base_urls:
        origin, problem = module.resolve_base_url(value)
        resolved.append({"in": value, "origin": origin, "problem": problem})

    subjects = ["Deploy", "", "a..b", "a/b", "a\\b", "a b", "Fleet", "Ünïcode"]
    refusals = [
        {"in": subject, "problem": module.refuse_unsafe_subject(subject)}
        for subject in subjects
    ]

    row_sets = [
        [],
        [{"bucket": "waiting", "name": "a"}, {"bucket": "waiting", "name": "b"}],
        [
            {"bucket": "waiting", "name": "a"},
            {"bucket": "hold", "name": "b"},
            {"bucket": "probe-a", "name": "c"},
            {"bucket": "done", "name": "d"},
            {"bucket": "done", "name": "e"},
        ],
        [{"bucket": "waiting"}, {"bucket": "waiting"}, {"bucket": "waiting"}],
    ]
    counts = []
    for rows in row_sets:
        counting = module.count_buckets(rows)
        counts.append({
            "in": rows,
            "counts": dict(counting),
            "line": module.render_pages_line(counting),
        })

    return {"resolve_base_url": resolved, "refuse_unsafe_subject": refusals,
            "count_buckets": counts}


def expired_defer(scripts_dir):
    module = load(scripts_dir, "expired_defer", "expired-defer.py")
    today = __import__("datetime").date(2026, 12, 8)

    blocks = [
        ("plain-expired", "status: in_progress\ndefer_date: 2026-12-01\n"),
        ("plain-future", "status: in_progress\ndefer_date: 2026-12-31\n"),
        ("today", "status: in_progress\ndefer_date: 2026-12-08\n"),
        ("not-in-progress", "status: next\ndefer_date: 2026-12-01\n"),
        ("no-defer", "status: in_progress\n"),
        ("no-status", "defer_date: 2026-12-01\n"),
        ("quoted-date", "status: in_progress\ndefer_date: \"2026-12-01\"\n"),
        ("quoted-status", "status: 'in_progress'\ndefer_date: 2026-12-01\n"),
        ("recurring-creator", "status: in_progress\ndefer_date: 2026-12-01\ncreated_by: recurring-task-creator\n"),
        ("recurring-creator-quoted", "status: in_progress\ndefer_date: 2026-12-01\ncreated_by: 'recurring-task-creator'\n"),
        ("recurring-key", "status: in_progress\ndefer_date: 2026-12-01\nrecurring: daily\n"),
        ("recurring-bare", "status: in_progress\ndefer_date: 2026-12-01\nrecurring:\n"),
        ("recurring-empty", "status: in_progress\ndefer_date: 2026-12-01\nrecurring: \"\"\n"),
        ("other-creator", "status: in_progress\ndefer_date: 2026-12-01\ncreated_by: claude\n"),
        ("rfc3339-same-day", "status: in_progress\ndefer_date: 2026-12-08T23:00:00Z\n"),
        ("bad-date", "status: in_progress\ndefer_date: 2026-13-01\n"),
        ("indented-status", "  status: in_progress\ndefer_date: 2026-12-01\n"),
    ]
    expired = [
        {"case": label, "block": block, "defer_date": module.expired(block, today)}
        for label, block in blocks
    ]

    root = tempfile.mkdtemp(prefix="fleet-sweep-expired-")
    try:
        os.makedirs(os.path.join(root, "nested"))
        files = {
            "Expired Task.md": "---\nstatus: in_progress\ndefer_date: 2026-12-01\n---\n\nbody\n",
            "Future Task.md": "---\nstatus: in_progress\ndefer_date: 2026-12-31\n---\n",
            "No Frontmatter.md": "no frontmatter here\n",
            "Not Markdown.txt": "status: in_progress\ndefer_date: 2026-12-01\n",
            "nested/Deep Task.md": "---\nstatus: in_progress\ndefer_date: 2026-11-15\n---\n",
        }
        for relative, body in files.items():
            with open(os.path.join(root, relative), "w") as handle:
                handle.write(body)

        scanned, problems = module.scan([root, os.path.join(root, "missing")], today)
        scanned = sorted(scanned, key=lambda row: row["path"])
        scanned = [
            {"path": os.path.relpath(row["path"], root), "defer_date": row["defer_date"]}
            for row in scanned
        ]
        problems = [problem.replace(root, "<root>") for problem in problems]

        frontmatter_rows = []
        for relative in sorted(files):
            with open(os.path.join(root, relative), encoding="utf-8") as handle:
                frontmatter_rows.append({
                    "file": relative,
                    "block": module.frontmatter(handle),
                })
    finally:
        shutil.rmtree(root, ignore_errors=True)

    return {"expired": expired, "scan": {"rows": scanned, "problems": problems},
            "frontmatter": frontmatter_rows}


def a2a_liveness(scripts_dir):
    module = load(scripts_dir, "a2a_liveness", "a2a-liveness.py")

    bodies = [
        ("array-empty", "[]"),
        ("array-two", '[{"session_id": "a", "target": "docker"}, {"session_id": "b", "target": "k8s"}]'),
        ("array-mixed", '[{"session_id": "a"}, 3, null, {"session_id": "b"}]'),
        ("object", '{"rows": []}'),
        ("null", "null"),
        ("string", '"nope"'),
        ("garbage", "not json"),
    ]
    parsed = []
    for label, body in bodies:
        try:
            decoded = json.loads(body)
        except ValueError:
            decoded = "<unparseable>"
        rows = module.parse_ledger_rows(decoded) if decoded != "<unparseable>" else None
        parsed.append({"case": label, "body": body, "rows": rows})

    stop_rows = [
        ("absent", {}),
        ("null", {"stopped_at": None}),
        ("empty", {"stopped_at": ""}),
        ("iso-date", {"stopped_at": "2026-12-01"}),
        ("iso-datetime", {"stopped_at": "2026-12-01T10:00:00+01:00"}),
        ("iso-zulu", {"stopped_at": "2026-12-01T10:00:00Z"}),
        ("iso-space", {"stopped_at": "2026-12-01 10:00"}),
        ("bool", {"stopped_at": True}),
        ("number", {"stopped_at": 0}),
        ("dict", {"stopped_at": {}}),
        ("garbage", {"stopped_at": "yesterday"}),
        ("trailing", {"stopped_at": "2026-12-01\n"}),
    ]
    stopped = [
        {"case": label, "row": row, "state": module.stopped_state(row)}
        for label, row in stop_rows
    ]

    remote_cases = [
        ("matching-docker", [{"session_id": "a", "target": "docker"}], ["a"]),
        ("matching-k8s", [{"session_id": "a", "target": "k8s"}], ["a"]),
        ("local-target", [{"session_id": "a", "target": "tab"}], ["a"]),
        ("no-target", [{"session_id": "a"}], ["a"]),
        ("other-id", [{"session_id": "z", "target": "docker"}], ["a"]),
        ("both-ids", [{"session_id": "a", "target": "docker"}, {"session_id": "b", "target": "k8s"}], ["a", "b"]),
    ]
    remote = [
        {"case": label, "rows": rows, "ids": ids,
         "out": module.remote_rows(rows, ids)}
        for label, rows, ids in remote_cases
    ]

    live, absent, unknown = 0, 1, 2
    verdict_cases = [
        ("unreadable-ledger", None, ["a"], {"a": live}),
        ("no-ids", [], [], {}),
        ("not-remote", [{"session_id": "a", "target": "tab"}], ["a"], {"a": live}),
        ("probe-failed", [{"session_id": "a", "target": "docker"}], ["a"], {"a": None}),
        ("live-wins-over-stop",
         [{"session_id": "a", "target": "docker", "stopped_at": "2026-12-01"}],
         ["a"], {"a": live}),
        ("stopped-is-finished",
         [{"session_id": "a", "target": "docker", "stopped_at": "2026-12-01"}],
         ["a"], {"a": absent}),
        ("malformed-stop-is-unverified",
         [{"session_id": "a", "target": "docker", "stopped_at": True}],
         ["a"], {"a": absent}),
        ("orphan", [{"session_id": "a", "target": "docker"}], ["a"], {"a": absent}),
        ("unknown-code-is-unverified",
         [{"session_id": "a", "target": "docker"}], ["a"], {"a": unknown}),
        ("one-live-of-two", [
            {"session_id": "a", "target": "docker"},
            {"session_id": "b", "target": "docker"},
        ], ["a", "b"], {"a": absent, "b": live}),
        ("one-absent-one-unknown", [
            {"session_id": "a", "target": "docker"},
            {"session_id": "b", "target": "docker"},
        ], ["a", "b"], {"a": absent, "b": unknown}),
    ]
    verdicts = [
        {"case": label, "rows": rows, "ids": ids, "liveness": liveness,
         "verdict": module.verdict(rows, ids, liveness)}
        for label, rows, ids, liveness in verdict_cases
    ]

    return {"parse_ledger_rows": parsed, "stopped_state": stopped,
            "remote_rows": remote, "verdict": verdicts}


def unclaimable_tasks(scripts_dir):
    module = load(scripts_dir, "unclaimable_tasks", "unclaimable-tasks.py")

    root = tempfile.mkdtemp(prefix="fleet-sweep-unclaimable-")
    try:
        files = {
            "Recent Task.md": (
                "---\ntask_type: build-fix\ntask_identifier: 11111111\n"
                "status: backlog\ncreated_date: 2026-12-01T10:00:00Z\n---\n"),
            "Old Task.md": (
                "---\ntask_type: pr-review\ntask_identifier: 22222222\n"
                "status: next\ncreated_date: 2026-10-01\n---\n"),
            "Job Started.md": (
                "---\ntask_type: github-release\ntask_identifier: 33333333\n"
                "status: backlog\njob_started_at: 2026-12-05\n---\n"),
            "Undated Task.md": (
                "---\ntask_type: dark-factory-implement\ntask_identifier: 44444444\n"
                "status: todo\n---\n"),
            "Claimed Task.md": (
                "---\ntask_type: build-fix\ntarget_vault: private-agent\n"
                "created_date: 2026-12-01\n---\n"),
            "No Task Type.md": "---\nstatus: next\ncreated_date: 2026-12-01\n---\n",
            "No Frontmatter.md": "nothing here\n",
            "Quoted Values.md": (
                "---\ntask_type: \"build-fix\"\ntask_identifier: '55555555'\n"
                "status: \"next\"\ncreated_date: \"2026-12-02\"\n---\n"),
        }
        for relative, body in files.items():
            with open(os.path.join(root, relative), "w") as handle:
                handle.write(body)

        found, recent, undated = module.rows("2026-11-01", [root])
        order = [row["file"] for row in found]
        found = [
            {"file": row["file"], "task_identifier": row["task_identifier"],
             "task_type": row["task_type"], "status": row["status"],
             "touched": row["touched"]}
            for row in found
        ]
        frontmatter = []
        for relative in sorted(files):
            frontmatter.append({
                "file": relative,
                "fields": module.frontmatter(os.path.join(root, relative)),
            })
        window = [
            {"fields": fields, "window": module.window_date(fields)}
            for fields in [
                {},
                {"created_date": "2026-12-01T10:00:00Z"},
                {"job_started_at": "2026-12-05"},
                {"created_date": "2026-12-01", "job_started_at": "2026-12-05"},
                {"created_date": ""},
            ]
        ]
    finally:
        shutil.rmtree(root, ignore_errors=True)

    return {
        "rows": {
            "found": found,
            "order": order,
            "recent": [row["file"] for row in recent],
            "undated": [row["file"] for row in undated],
        },
        "frontmatter": frontmatter,
        "window_date": window,
    }


def main():
    if len(sys.argv) != 3:
        print(__doc__, file=sys.stderr)
        return 2
    scripts_dir, out_dir = sys.argv[1], sys.argv[2]
    write(out_dir, "sweep_buckets", sweep_buckets(scripts_dir))
    write(out_dir, "expired_defer", expired_defer(scripts_dir))
    write(out_dir, "a2a_liveness", a2a_liveness(scripts_dir))
    write(out_dir, "unclaimable_tasks", unclaimable_tasks(scripts_dir))
    return 0


if __name__ == "__main__":
    sys.exit(main())
