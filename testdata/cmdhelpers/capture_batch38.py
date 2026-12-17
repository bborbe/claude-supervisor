#!/usr/bin/env python3
"""Capture the parity fixture for `subject-reap` from the Python before the Go port."""
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile
HERE = pathlib.Path(__file__).resolve().parent
SCRIPT = HERE.parent.parent / "scripts" / "subject-reap.py"
spec = importlib.util.spec_from_file_location("subject_reap", str(SCRIPT))
sr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(sr)
SID = "32d5e57c-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
FIXED_STAMP = "2026-12-17T12:00:00Z"
def page(status, session_key="claude_session_id", session=SID):
    line = f"{session_key}: {session}\n" if session else ""
    return f"---\nstatus: {status}\n{line}---\n# Goal\n"
# name, files {rel: content}, argv, config, checks {sid: rc}, roster, card_rc, card_out, held_out
CASES = [
    ("a terminal goal with a live manager is reapable",
     {"vault/24 Goals/G.md": page("completed")},
     ["--vault-root", "<ROOT>/vault"], None, {SID: 0},
     [{"sessionId": SID, "name": "Goal Manager"}], 0, "", False),
    ("an absent manager is silent",
     {"vault/24 Goals/G.md": page("completed")},
     ["--vault-root", "<ROOT>/vault"], None, {SID: 1}, [], 0, "", False),
    ("an unknown probe is reported",
     {"vault/24 Goals/G.md": page("completed")},
     ["--vault-root", "<ROOT>/vault"], None, {SID: 2}, [], 0, "", False),
    ("a page with no session id is silent",
     {"vault/24 Goals/G.md": page("completed", session="")},
     ["--vault-root", "<ROOT>/vault"], None, {}, [], 0, "", False),
    ("a non-terminal subject is not scanned",
     {"vault/24 Goals/G.md": page("in_progress")},
     ["--vault-root", "<ROOT>/vault"], None, {SID: 0}, [], 0, "", False),
    ("a topic page falls back to manager_session_id",
     {"vault/23 Topics/T.md": page("aborted", session_key="manager_session_id")},
     ["--vault-root", "<ROOT>/vault"], None, {SID: 0}, [], 0, "", False),
    ("the json form",
     {"vault/24 Goals/G.md": page("completed")},
     ["--vault-root", "<ROOT>/vault", "--json"], None, {SID: 0},
     [{"sessionId": SID, "name": "Goal Manager"}], 0, "", False),
    ("post cards posts an ack card",
     {"vault/24 Goals/G.md": page("completed")},
     ["--vault-root", "<ROOT>/vault", "--post-cards"], None, {SID: 0},
     [], 0, "ITEM_ID: card-1\n", True),
    ("a missing vault root is refused",
     {}, ["--vault-root", "<ROOT>/missing"], None, {}, [], 0, "", False),
    ("a root with neither goals nor topics is refused",
     {"vault/other/x.txt": "x"},
     ["--vault-root", "<ROOT>/vault"], None, {}, [], 0, "", False),
    ("config mode scans configured vaults",
     {"vault/24 Goals/G.md": page("completed"), "vault/25 Tasks/x.txt": "x"},
     [], "config", {SID: 0}, [], 0, "", False),
    ("a failing vault-cli config is refused",
     {}, [], "fail", {}, [], 0, "", False),
    ("a probe that cannot run is unknown",
     {"vault/24 Goals/G.md": page("completed")},
     ["--vault-root", "<ROOT>/vault"], None, {SID: "raise"}, [], 0, "", False),
    ("--help prints the parser help",
     {}, ["--help"], None, {}, [], 0, "", False),
]
def run_case(index, case):
    name, files, argv, config, checks, roster, card_rc, card_out, held_out = case
    root = pathlib.Path(tempfile.mkdtemp())
    for rel, content in files.items():
        path = root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    class Done:
        def __init__(self, rc, out="", err=""):
            self.returncode, self.stdout, self.stderr = rc, out, err
    def fake_run(cmd, **_kwargs):
        rendered = [str(c) for c in cmd]
        if any("liveness-oracle" in c for c in rendered):
            if "--list" in rendered:
                return Done(0, json.dumps(roster), "")
            sid = rendered[rendered.index("--check") + 1]
            rc = checks.get(sid, 1)
            if rc == "raise":
                raise subprocess.TimeoutExpired(cmd, 30)
            return Done(rc, "", "")
        if any("attention-ask" in c for c in rendered):
            return Done(card_rc, card_out, "")
        if rendered and rendered[0].endswith("vault-cli"):
            if config == "fail":
                return Done(1, "", "boom\n")
            if config == "config":
                return Done(0, json.dumps([{
                    "name": "testvault", "path": str(root / "vault"),
                    "tasks_dir": "25 Tasks", "goals_dir": "24 Goals",
                }]), "")
            return Done(0, "[]", "")
        return Done(0, "", "")
    saved_run = sr.subprocess.run
    saved_stamp = sr.reap.stamp
    saved_argv = list(sys.argv)
    sr.subprocess.run = fake_run
    sr.reap.stamp = lambda now=None: FIXED_STAMP
    sys.argv = ["subject-reap.py"] + [a.replace("<ROOT>", str(root)) for a in argv]
    stdout, stderr = io.StringIO(), io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            try:
                exit_code = sr.main([a.replace("<ROOT>", str(root)) for a in argv])
            except SystemExit as exc:
                exit_code = exc.code if isinstance(exc.code, int) else 2
    finally:
        sr.subprocess.run = saved_run
        sr.reap.stamp = saved_stamp
        sys.argv = saved_argv
    record = {
        "name": name, "held_out": held_out, "index": index, "files": files,
        "argv": argv, "config": config, "checks": checks, "roster": roster,
        "card_rc": card_rc, "card_out": card_out, "exit": exit_code,
        "stdout": stdout.getvalue().replace(str(root), "<ROOT>"),
        "stderr": stderr.getvalue().replace(str(root), "<ROOT>"),
    }
    shutil.rmtree(root, ignore_errors=True)
    return record
def main():
    records = [run_case(i, c) for i, c in enumerate(CASES)]
    out = HERE / "subject_reap.json"
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for i, record in enumerate(records):
            handle.write(json.dumps(record) + (",\n" if i < len(records) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(records)} cases -> {out}")
if __name__ == "__main__":
    main()
