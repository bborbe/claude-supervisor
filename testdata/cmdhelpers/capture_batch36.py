#!/usr/bin/env python3
"""Capture the parity fixture for `goal-finish-report` from the Python before the Go port.

Runs the real `scripts/goal-finish-report.py` `main()` over throwaway vault worlds.
Only the owner resolver and the two subprocess calls (`manager-liveness --stop`,
`vault-cli`) are stubbed, exactly as the Python suite does, so no case touches this
machine's live fleet or vaults. Each case records the argv the script ran, so the Go
parity test can pin the side effects as well as stdout/stderr/exit.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch36.py

Writes testdata/cmdhelpers/goal_finish_report.json. Never regenerated from the Go.
"""
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import re
import shutil
import sys
import tempfile

HERE = pathlib.Path(__file__).resolve().parent
ROOT = HERE.parent.parent
SCRIPT = ROOT / "scripts" / "goal-finish-report.py"

os.environ["CLAUDE_WRAPPER_BIN"] = "claude-wrapper"
spec = importlib.util.spec_from_file_location("goal_finish_report", str(SCRIPT))
gfr = importlib.util.module_from_spec(spec)
spec.loader.exec_module(gfr)

STATUS_RE = re.compile(r"^status:[ \t]*[\"']?([A-Za-z_-]+)", re.MULTILINE)
OPEN_BOX_RE = re.compile(r"^[ \t]*-[ \t]*\[( |/)\]", re.MULTILINE)


class Ownership:
    def __init__(self, verdict, reason, session="NONE", loop="NONE",
                 session_id="", detail=""):
        self.verdict = verdict
        self.reason = reason
        self.session = session
        self.loop = loop
        self.session_id = session_id
        self.detail = detail

    @property
    def is_owner(self):
        return self.verdict == "owner"

    def describe(self):
        return f"session {self.session}, loop {self.loop}"


class Unreadable(Exception):
    pass


class FakeOwner:
    KEEPER_FLEET = "fleet"
    KEEPER_TOPIC = "topic"
    Unreadable = Unreadable

    def __init__(self, keeper, declaring, unreadable=False):
        self._keeper = keeper
        self._declaring = declaring
        self._unreadable = unreadable

    @staticmethod
    def frontmatter(text):
        if not text.startswith("---"):
            return ""
        end = text.find("\n---", 3)
        return text[3:end] if end != -1 else ""

    @staticmethod
    def page_path(vault, goal, branch, directory):
        path = os.path.join(vault, directory, goal + ".md")
        return path if os.path.exists(path) else ""

    def keeper_above(self, vault, goal, topics_dir):
        return self._keeper

    def declaring_topic(self, vault, goal, topics_dir):
        if self._unreadable:
            raise Unreadable("topics folder unreadable")
        return self._declaring


def goal_page(status="completed", boxes="- [x] one\n", extra="", body=""):
    return (
        "---\n"
        f"status: {status}\n"
        "---\n"
        "# Success Criteria\n\n"
        f"{boxes}"
        f"{extra}"
        f"{body}"
    )


# Each case:
#   name, files {rel: content}, goal, argv, keeper (tier, Ownership|None),
#   declaring (str|"UNREADABLE"), subs dict:
#     stop: {rc, stdout, stderr}
#     config: {rc, stdout, stderr}
#     set: {rc, stdout, stderr}
#   held_out
CASES = [
    ("finished goal reports to a live declaring topic",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic", {}, False),
    ("finished goal with no declaring topic reports to the fleet",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("fleet", None), "", {}, False),
    ("an unfinished goal is refused",
     {"vault/24 Goals/A Goal.md": goal_page(status="in_progress", boxes="- [ ] one\n")},
     "A Goal", ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic", {}, False),
    ("a body status completed does not make a goal finished",
     {"vault/24 Goals/A Goal.md": goal_page(status="in_progress", body="\nstatus: completed\n")},
     "A Goal", ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic", {}, False),
    ("an undecidable declaring topic is refused",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("cannot-tell", "loop-unarmed", "LIVE", "UNARMED")),
     "A Topic", {}, False),
    ("a topic owner with no session id is undecidable",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "")), "A Topic", {}, False),
    ("an unreadable declaring topic is undecidable",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "UNREADABLE", {}, False),
    ("apply records the stand-down and clears running",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal", "--apply"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic",
     {"stop": {"rc": 0, "stdout": "stopped goal-a\n", "stderr": ""},
      "config": {"rc": 0, "stdout": '[{"name": "testvault", "path": "<ROOT>/vault"}]', "stderr": ""},
      "set": {"rc": 0, "stdout": "", "stderr": ""}}, False),
    ("a failing stand-down verb refuses",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal", "--apply"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic",
     {"stop": {"rc": 1, "stdout": "", "stderr": "REFUSED: no state dir\n"}}, True),
    ("a failing running clear refuses after the stop",
     {"vault/24 Goals/A Goal.md": goal_page()}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal", "--apply"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic",
     {"stop": {"rc": 0, "stdout": "stopped goal-a\n", "stderr": ""},
      "config": {"rc": 0, "stdout": '[{"name": "testvault", "path": "<ROOT>/vault"}]', "stderr": ""},
      "set": {"rc": 1, "stdout": "", "stderr": "vault-cli: refused\n"}}, False),
    ("a missing goal page is an argument error",
     {}, "A Goal", ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic", {}, False),
    ("missing --vault is an argparse refusal",
     {}, "A Goal", [], None, "", {}, False),
    ("--help prints the parser help",
     {}, "A Goal", ["--help"], None, "", {}, False),
    ("an unreadable goal page is an argument error",
     {"vault/24 Goals/A Goal.md/placeholder": ""}, "A Goal",
     ["--vault", "<ROOT>/vault", "--goal", "A Goal"],
     ("topic", Ownership("owner", "live-armed", "LIVE", "OK", "tm-1")), "A Topic", {}, False),
]


def run_case(case):
    name, files, goal, argv, keeper, declaring, subs, held_out = case
    root = pathlib.Path(tempfile.mkdtemp())
    for rel, content in files.items():
        path = root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(content, encoding="utf-8")
    if keeper is None:
        owner = None
    else:
        owner = FakeOwner(keeper, "" if declaring == "UNREADABLE" else declaring,
                          unreadable=(declaring == "UNREADABLE"))
    commands = []

    class Done:
        def __init__(self, rc, stdout, stderr):
            self.returncode, self.stdout, self.stderr = rc, stdout, stderr

    def fake_run(cmd, **_kwargs):
        rendered = [str(c).replace(str(root), "<ROOT>") for c in cmd]
        commands.append(rendered)
        if len(cmd) >= 2 and cmd[1] == "manager-liveness":
            spec_ = subs.get("stop", {"rc": 0, "stdout": "", "stderr": ""})
        elif len(cmd) >= 2 and cmd[0].endswith("vault-cli") and cmd[1] == "config":
            spec_ = subs.get("config", {"rc": 0, "stdout": "[]", "stderr": ""})
        else:
            spec_ = subs.get("set", {"rc": 0, "stdout": "", "stderr": ""})
        return Done(spec_["rc"],
                    spec_.get("stdout", "").replace("<ROOT>", str(root)),
                    spec_.get("stderr", ""))

    saved_owner, saved_run = gfr._owner, gfr.subprocess.run
    saved_argv0 = sys.argv[0]
    sys.argv[0] = "goal-finish-report.py"
    gfr._owner = (lambda: owner) if owner is not None else gfr._owner
    gfr.subprocess.run = fake_run
    stdout, stderr = io.StringIO(), io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            try:
                exit_code = gfr.main([a.replace("<ROOT>", str(root)) for a in argv])
            except SystemExit as exc:
                exit_code = exc.code if isinstance(exc.code, int) else 2
    finally:
        gfr._owner, gfr.subprocess.run = saved_owner, saved_run
        sys.argv[0] = saved_argv0
    record = {
        "name": name,
        "held_out": held_out,
        "index": case_index,
        "argv": argv,
        "files": files,
        "keeper": None if keeper is None else {
            "tier": keeper[0],
            "own": None if keeper[1] is None else {
                "verdict": keeper[1].verdict,
                "reason": keeper[1].reason,
                "session": keeper[1].session,
                "loop": keeper[1].loop,
                "session_id": keeper[1].session_id,
                "detail": keeper[1].detail,
            },
        },
        "declaring": declaring,
        "subs": subs,
        "commands": commands,
        "exit": exit_code,
        "stdout": stdout.getvalue().replace(str(root), "<ROOT>"),
        "stderr": stderr.getvalue().replace(str(root), "<ROOT>"),
    }
    shutil.rmtree(root, ignore_errors=True)
    return record


def main():
    records = []
    global case_index
    for case_index, case in enumerate(CASES):
        records.append(run_case(case))
    out = HERE / "goal_finish_report.json"
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for i, record in enumerate(records):
            handle.write(json.dumps(record) + (",\n" if i < len(records) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(records)} cases -> {out}")


if __name__ == "__main__":
    main()
