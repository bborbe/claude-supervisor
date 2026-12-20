#!/usr/bin/env python3
"""Capture the keeper-census CLI parity fixture from the Python.

Run from the repo root, with `scripts/keeper-census.py` still present:

    python3 pkg/keepercensus/testdata/capture_cli.py \
        > pkg/keepercensus/testdata/cli_golden.jsonl

One JSON object per line: `fn` names the case kind, `name` the case, the inputs
(`page_texts`, `live`, `states`, `legs_text`, `argv`), and `want` the exit code,
stdout and stderr. The probes (`read_live`, `fleet_session`, `cadence`, `notify`)
are stubbed in-process the way the Python test suite does.
"""
import importlib.util
import io
import json
import os
import tempfile
from contextlib import redirect_stderr, redirect_stdout

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "keeper-census.py")

spec = importlib.util.spec_from_file_location("keeper_census", SCRIPT)
k = importlib.util.module_from_spec(spec)
spec.loader.exec_module(k)


def emit(row):
    print(json.dumps(row, ensure_ascii=False, sort_keys=True))


def page(kind, name, sid="", status="in_progress", phase="execution", goals=(), topics=(),
         body=""):
    lines = ["---", f"page_type: {kind}", f"status: {status}", f"phase: {phase}"]
    if sid:
        lines.append(f"claude_session_id: {sid}")
    if goals:
        lines.append("goals:")
        lines += [f"    - '[[{g}]]'" for g in goals]
    if topics:
        lines.append("topics:")
        lines += [f"    - '[[{t}]]'" for t in topics]
    lines.append("---")
    return "\n".join(lines) + "\n\n" + body


PAGE_DIRS = {"topic": "23 Topics", "goal": "24 Goals", "task": "25 Tasks"}

LEGS_ALL = (
    '[ "--vault", vault, "--subject", name, "--branch", "topic", "--dir", topics ]\n'
    '[ "--vault", vault, "--task", name, "--dir", tasks, "--goals-dir", goals ]\n'
    '[ "--vault", vault, "--subject", name, "--branch", "goal" ]\n'
)
LEGS_NO_GOAL = (
    '[ "--vault", vault, "--subject", name, "--branch", "topic", "--dir", topics ]\n'
    '[ "--vault", vault, "--task", name, "--dir", tasks, "--goals-dir", goals ]\n'
)


def run_case(name, files=None, live=None, states=None, legs_text=LEGS_ALL,
             vault_missing=False, no_page_dirs=False, read_live_none=False,
             argv_extra=None, now=None):
    tmp = tempfile.mkdtemp()
    vault = os.path.join(tmp, "vault")
    os.makedirs(vault, exist_ok=True)
    if not no_page_dirs:
        for kind_dir in ("23 Topics", "24 Goals", "25 Tasks"):
            os.makedirs(os.path.join(vault, kind_dir), exist_ok=True)
    texts = {}
    for spec_ in (files or []):
        kind, pname = spec_["kind"], spec_["name"]
        text = spec_.get("text")
        if text is None:
            text = page(kind, pname, sid=spec_.get("sid", ""),
                        status=spec_.get("status", "in_progress"),
                        phase=spec_.get("phase", "execution"),
                        goals=spec_.get("goals", ()),
                        topics=spec_.get("topics", ()),
                        body=spec_.get("body", ""))
        rel = PAGE_DIRS[kind] + "/" + pname + ".md"
        texts[rel] = text
        with open(os.path.join(vault, rel), "w", encoding="utf-8") as fh:
            fh.write(text)
    legs_path = os.path.join(tmp, "legs.md")
    with open(legs_path, "w", encoding="utf-8") as fh:
        fh.write(legs_text)

    live_records = live or {}
    states = states or {}
    state_dir = os.path.join(tmp, "state")
    os.makedirs(state_dir, exist_ok=True)
    saved = (k.read_live, k.fleet_session, k.cadence, k.notify, k.STATE_DIR, k.EPISODES)
    k.STATE_DIR = state_dir
    k.EPISODES = os.path.join(state_dir, "episodes.json")
    k.read_live = (lambda: None) if read_live_none else (
        lambda: {sid: {"sessionId": sid, "name": nm} for sid, nm in live_records.items()})
    k.fleet_session = lambda: None
    k.cadence = lambda subject, branch, vault: states.get(f"{branch}:{subject}", "UNREADABLE")
    posts = []
    k.notify = lambda dedup, payload, options, context="": (
        posts.append(dedup) or f"item-{len(posts)}")

    argv = ["--vault", os.path.join(tmp, "missing") if vault_missing else vault]
    if argv_extra is not None:
        argv = list(argv_extra)
        argv = [a.replace("<VAULT>", vault).replace("<LEGS>", legs_path) for a in argv]
    else:
        argv += ["--no-card", "--leg-file", legs_path]
    if now is not None:
        argv += ["--now", str(now)]
    out = io.StringIO()
    err = io.StringIO()
    code = None
    try:
        with redirect_stdout(out), redirect_stderr(err):
            code = k.main(argv)
    except SystemExit as exc:  # argparse exits 2 on a usage error
        code = exc.code if isinstance(exc.code, int) else 1
    finally:
        (k.read_live, k.fleet_session, k.cadence, k.notify, k.STATE_DIR,
         k.EPISODES) = saved
    # argparse names the program after sys.argv[0] (this capture script): record
    # the name the real script prints.
    stdout = out.getvalue().replace(vault, "<VAULT>").replace(tmp, "<TMP>")
    stderr = err.getvalue().replace(vault, "<VAULT>").replace(tmp, "<TMP>")
    stdout = stdout.replace("capture_cli.py", "keeper-census.py")
    stderr = stderr.replace("capture_cli.py", "keeper-census.py")
    emit({"fn": "cli", "name": name, "page_texts": texts, "live": live_records,
          "states": states, "legs_text": legs_text, "vault_missing": vault_missing,
          "no_page_dirs": no_page_dirs, "read_live_none": read_live_none,
          "argv_extra": argv_extra, "now": now,
          "want": {"code": code, "stdout": stdout, "stderr": stderr, "posts": posts}})


run_case("cli-missing-vault", vault_missing=True)
run_case("cli-unreadable-registry", read_live_none=True)
run_case("cli-no-page-dirs", no_page_dirs=True)
run_case("cli-clean-no-card",
         files=[{"kind": "topic", "name": "T", "sid": "topic-sid",
                 "body": "## Goals\n- [[G]]\n\n## Non-goals\n"},
                {"kind": "goal", "name": "G", "sid": "goal-sid"},
                {"kind": "task", "name": "W", "sid": "worker-sid", "goals": ["G"]}],
         live={"topic-sid": "topic", "goal-sid": "goal", "worker-sid": "worker"},
         states={"topic:T": "OK", "goal:G": "OK"})
run_case("cli-red-no-card",
         files=[{"kind": "goal", "name": "Orphan", "sid": "g-sid"}],
         live={"g-sid": "manager"}, states={"goal:Orphan": "OK"},
         legs_text=LEGS_NO_GOAL)
run_case("cli-missing-required", argv_extra=[])
run_case("cli-bad-now", argv_extra=["--vault", "<VAULT>", "--no-card", "--leg-file",
                                    "<LEGS>", "--now", "abc"])
run_case("cli-unknown-arg", argv_extra=["--vault", "<VAULT>", "--bogus"])
run_case("cli-help", argv_extra=["--help"])
run_case("cli-card-posts",
         files=[{"kind": "goal", "name": "Orphan", "sid": "g-sid"}],
         live={"g-sid": "manager"}, states={"goal:Orphan": "OK"},
         legs_text=LEGS_NO_GOAL,
         argv_extra=["--vault", "<VAULT>", "--leg-file", "<LEGS>", "--now", "1797700000"])
