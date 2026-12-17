#!/usr/bin/env python3
"""Capture the parity fixture for `regression-sweep` and `regression-repair-file`
from the PYTHON, before deletion.

Each case builds a temp vault world (topic page, task pages, optional history
dir), runs a copy of the Python with its clock and UUID pinned, and records the
world description plus stdout, stderr, exit code and every file written. The Go
parity test rebuilds the world and replays the command.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch34.py

Writes testdata/cmdhelpers/regression_sweep.json. Never regenerated from the Go.
"""
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SWEEP = pathlib.Path.home() / ".claude" / "scripts" / "regression-sweep.py"
REPAIR = pathlib.Path.home() / ".claude" / "scripts" / "regression-repair-file.py"
OUT = REPO / "testdata" / "cmdhelpers" / "regression_sweep.json"

NOW = "2026-12-17T17:00:00+01:00"
TODAY = "2026-12-17"
UUID = "11111111-2222-4333-8444-555555555555"
ROUND = 1765968000
TOPIC = "Development Pipeline Throughput"
GOAL = "Throughput Is Measured as Goals Delivered per Week at Bounded Operator Attention"
VAULT_ARG = "<VAULT_ARG>"


def task(title, goals, created, body):
    goal_list = [goals] if isinstance(goals, str) else goals
    goals_yaml = "".join(f"    - '[[{g}]]'\n" for g in goal_list)
    return (
        "---\n"
        f"created_date: \"{created}\"\n"
        "page_type: task\n"
        "status: next\n"
        "goals:\n"
        f"{goals_yaml}"
        "---\n"
        "Tags: [[Task]]\n\n"
        "---\n\n"
        f"{body}\n"
    )


def metric_body(summary="The row regresses silently."):
    return (
        f"{summary}\n\n"
        "# Regression metric\n\n"
        "**Command:**\n\n"
        "```\nclaude-wrapper progress-window --session x\n```\n\n"
        "**Reading:** 12 rows\n"
    )


def plain_body(summary="The row regresses silently."):
    return f"{summary}\n"


def build_world(root, variant):
    vault = root / "vault"
    (vault / "23 Topics").mkdir(parents=True, exist_ok=True)
    (vault / "25 Tasks").mkdir(parents=True, exist_ok=True)
    (vault / "23 Topics" / f"{TOPIC}.md").write_text(
        "# Topic\n\n## Goals\n\n"
        f"- [[{GOAL}]] — the goal\n"
        "- [[Other Goal]] — not linked by any task\n\n"
        "## Notes\n\n- [[Another Goal]]\n",
        encoding="utf-8",
    )
    tasks = {
        "Has Metric.md": task("Has Metric", GOAL, "2026-11-01", metric_body()),
        "Departs.md": task("Departs", GOAL, "2026-11-06", metric_body()),
        "Missing Metric One.md": task("Missing Metric One", GOAL, "2026-11-02", plain_body()),
        "Missing Metric Two.md": task("Missing Metric Two", GOAL, "2026-11-03", plain_body()),
        "Hollow Heading.md": task(
            "Hollow Heading", GOAL, "2026-11-04",
            "Hollow.\n\n# Regression metric\n\nprose only\n",
        ),
        "Unrelated.md": task("Unrelated", "Unlisted Goal", "2026-11-05", plain_body()),
    }
    if variant >= 2:
        # round 2: one missing row gains the metric, one new metric-less arrives,
        # one metric-carrying row loses its metric (dropped), one departs.
        tasks["Missing Metric One.md"] = task("Missing Metric One", GOAL, "2026-11-02", metric_body())
        tasks["Has Metric.md"] = task("Has Metric", GOAL, "2026-11-01", plain_body("Lost its metric."))
        tasks["Arrived Missing.md"] = task("Arrived Missing", GOAL, "2026-12-01", plain_body("Arrived without a metric."))
        tasks.pop("Departs.md")
    tasks_dir = vault / "25 Tasks"
    for existing in tasks_dir.glob("*.md"):
        existing.unlink()
    for name, content in tasks.items():
        (tasks_dir / name).write_text(content, encoding="utf-8")
    return vault


def main():
    if not SWEEP.exists() or not REPAIR.exists():
        raise SystemExit("missing python scripts")
    tmp = tempfile.TemporaryDirectory()
    root = pathlib.Path(tmp.name)
    sweep_py = root / "regression-sweep.py"
    repair_py = root / "regression-repair-file.py"
    sweep_src = SWEEP.read_text()
    sweep_src = sweep_src.replace(
        'dt.datetime.now().astimezone().isoformat(timespec="seconds")',
        'os.environ["RS_NOW"]',
    )
    sweep_py.write_text(sweep_src)
    repair_src = REPAIR.read_text()
    repair_src = repair_src.replace('dt.date.today().isoformat()', 'os.environ["RR_TODAY"]')
    repair_src = repair_src.replace("uuid.uuid4()", 'os.environ["RR_UUID"]')
    repair_py.write_text(repair_src)

    vault = build_world(root, 1)
    hist = root / "history"
    out_dir = root / "out"
    out_dir.mkdir()
    vault_resolved = str(vault.resolve())
    cases = []

    def scrub(text):
        return (
            text.replace("python3 ~" + "/.claude/scripts/regression-sweep.py", "claude-wrapper regression-sweep")
            .replace(vault_resolved, "<VAULT>")
            .replace(str(vault), "<VAULT>")
            .replace(str(root.resolve()), "<ROOT>")
            .replace(str(root), "<ROOT>")
        )

    def snapshot_tree():
        files = {}
        for d in ("vault", "history", "out", "no-goals", "no-tasks"):
            base = root / d
            if not base.exists():
                continue
            for p in sorted(base.rglob("*")):
                if p.is_file():
                    files[str(p.relative_to(root))] = scrub(p.read_text(encoding="utf-8"))
        return files

    def run_case(name, argv, tool, tracked=None):
        before = snapshot_tree()
        env = dict(os.environ)
        env["RS_NOW"] = NOW
        env["RR_TODAY"] = TODAY
        env["RR_UUID"] = UUID
        resolved = [a.replace("<VAULT>", vault_resolved).replace("<ROOT>", str(root)) for a in argv]
        proc = subprocess.run(
            [sys.executable, str(tool), *resolved],
            capture_output=True, text=True, env=env,
        )
        after = snapshot_tree()
        cases.append({
            "name": name,
            "argv": [scrub(a) for a in argv],
            "stdout": scrub(proc.stdout),
            "stderr": scrub(proc.stderr),
            "exit": proc.returncode,
            "files_before": before,
            "files_after": after,
        })

    vault_files = list((vault / "25 Tasks").glob("*.md")) + list((vault / "23 Topics").glob("*.md"))
    out1 = out_dir / "reading1.json"
    run_case("round1 json", [
        "--topic", TOPIC, "--vault", "<VAULT>", "--out", str(out1),
        "--history-dir", str(hist),
    ], sweep_py, [out1, hist / "0001.json"])

    # round 2
    build_world(root, 2)
    out2 = out_dir / "reading2.json"
    run_case("round2 diff", [
        "--topic", TOPIC, "--vault", "<VAULT>", "--out", str(out2),
        "--history-dir", str(hist),
    ], sweep_py, [out2, hist / "0002.json"])

    # round 3: same population as round 2, so round 2's pending rows become uncaught
    out3 = out_dir / "reading3.json"
    run_case("round3 uncaught", [
        "--topic", TOPIC, "--vault", "<VAULT>", "--out", str(out3),
        "--history-dir", str(hist),
    ], sweep_py, [out3, hist / "0003.json"])

    # repair-file files one repair per uncaught row
    repair_before = set(str(p.relative_to(root)) for p in (vault / "25 Tasks").glob("*.md"))
    run_case("repair file", [
        "--reading", str(out3), "--vault", "<VAULT>", "--topic", TOPIC,
        "--goal", GOAL, "--history-dir", str(hist),
    ], repair_py, [out3] + list((vault / "25 Tasks").glob("*.md")))
    repair_written = sorted(
        set(str(p.relative_to(root)) for p in (vault / "25 Tasks").glob("*.md")) - repair_before
    )
    # re-run is idempotent
    run_case("repair file idempotent", [
        "--reading", str(out3), "--vault", "<VAULT>", "--topic", TOPIC,
        "--goal", GOAL, "--history-dir", str(hist),
    ], repair_py, [out3] + list((vault / "25 Tasks").glob("*.md")))

    # round receipt: one write per round, then skip
    receipt = out_dir / "receipt.json"
    receipt.write_text(json.dumps({"round_started_at": ROUND}), encoding="utf-8")
    out4 = out_dir / "reading4.json"
    run_case("round receipt first", [
        "--topic", TOPIC, "--vault", "<VAULT>", "--out", str(out4),
        "--history-dir", str(hist), "--round-receipt", str(receipt),
    ], sweep_py, [out4, hist / "0004.json"])
    run_case("round receipt skip", [
        "--topic", TOPIC, "--vault", "<VAULT>", "--out", str(out4),
        "--history-dir", str(hist), "--round-receipt", str(receipt),
    ], sweep_py, [out4])
    bad_receipt = out_dir / "bad-receipt.json"
    bad_receipt.write_text(json.dumps({"other": 1}), encoding="utf-8")
    run_case("round receipt missing field", [
        "--topic", TOPIC, "--vault", "<VAULT>", "--out", str(out4),
        "--round-receipt", str(bad_receipt),
    ], sweep_py, [out4])
    run_case("round receipt without out", [
        "--topic", TOPIC, "--vault", "<VAULT>", "--round-receipt", str(receipt),
    ], sweep_py, [])

    # error cases
    err_out = out_dir / "err.json"
    run_case("topic not found", [
        "--topic", "No Such Topic", "--vault", "<VAULT>", "--out", str(err_out),
    ], sweep_py, [err_out])
    no_goals_vault = root / "no-goals"
    (no_goals_vault / "23 Topics").mkdir(parents=True)
    (no_goals_vault / "25 Tasks").mkdir(parents=True)
    (no_goals_vault / "23 Topics" / f"{TOPIC}.md").write_text("# Topic\n\n## Goals\n\n- none\n", encoding="utf-8")
    run_case("no goals declared", [
        "--topic", TOPIC, "--vault", str(no_goals_vault),
    ], sweep_py, [])
    no_tasks_vault = root / "no-tasks"
    (no_tasks_vault / "23 Topics").mkdir(parents=True)
    (no_tasks_vault / "25 Tasks").mkdir(parents=True)
    (no_tasks_vault / "23 Topics" / f"{TOPIC}.md").write_text(
        f"# Topic\n\n## Goals\n\n- [[{GOAL}]]\n", encoding="utf-8",
    )
    run_case("zero linked tasks", [
        "--topic", TOPIC, "--vault", str(no_tasks_vault),
    ], sweep_py, [])

    result = {
        "captured_from": "regression-sweep.py + regression-repair-file.py",
        "cases": cases,
    }
    OUT.write_text(json.dumps(result, indent=1, ensure_ascii=False) + "\n")
    print(f"wrote {OUT} with {len(cases)} cases; repair files: {repair_written}")


if __name__ == "__main__":
    main()
