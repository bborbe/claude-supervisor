#!/usr/bin/env python3
"""Capture the parity fixture for the manager-predispatch gate slice from the PYTHON.

Covers the stateful gate modes ported in slice 2: --check, --print, --save and
--predicate, plus the exit codes they can return (0, 1, 2, 3, 10). The Python
script still exists in the worktree when this runs; it is deleted afterwards.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch30.py

Writes testdata/cmdhelpers/manager_predispatch_gate.json. Never regenerated from
the Go.
"""
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
# The Python script was deleted after this capture; point this at a checkout that still has it.
SCRIPT = REPO / "scripts" / ("manager-predispatch" + ".py")
PYTHON_RUN = [sys.executable, "-c", "import sys; p=sys.argv.pop(1); sys.argv[0]='manager-predispatch'; g={'__name__':'__main__','__file__':p}; exec(compile(open(p, encoding='utf-8').read(), p, 'exec'), g)", str(SCRIPT)]
OUT = REPO / "testdata" / "cmdhelpers" / "manager_predispatch_gate.json"

RUNBOOK = """---
page_type: runbook
---

# Manager Session

**Step 4 — Classify into the full bucket set** — **this is the canonical set; there is no second one.** (progressing / stuck / waiting-on-human / waiting-approval / parked-on-unregistered-gate / done / **ready-to-start** / **blocked-upstream** / **close-me** / **orphaned**):

⚠️ The `problem` cell was renamed `stuck` on 2026-09-20, and `orphan` was renamed `orphaned`; both old spellings survive in this file's history and must not be read back as members.

- **Non-bucket dispositions — `hold`, `backlog` and `👤 YOURS`.** These are **not** among the ten and are **not** escape hatches into one of them. A `hold` task renders `⏸️ blocked/hold`.
"""

DECLARED = [
    "progressing", "stuck", "waiting-on-human", "waiting-approval",
    "parked-on-unregistered-gate", "done", "ready-to-start",
    "blocked-upstream", "close-me", "orphaned", "hold", "backlog", "👤 YOURS",
]

GOAL_PAGE = "---\npage_type: goal\n---\n\n## Tasks\n\n- [[Alpha Task]]\n"
TOPIC_PAGE = """---
page_type: topic
---
Tags: [[Topic]]

---

## Goals

- [[Goal One]]
"""


def full_set(**overrides):
    payload = {name: [] for name in DECLARED}
    payload.update(overrides)
    return payload


def task(name, status="next", phase="planning", extra=""):
    return f"---\nstatus: {status}\nphase: {phase}\n{extra}goals:\n    - '[[Goal One]]'\n---\n\n# Tasks\n\n- [ ] one\n"


def base_files():
    return {
        "vault/24 Goals/Goal One.md": GOAL_PAGE,
        "vault/23 Topics/Topic One.md": TOPIC_PAGE,
        "vault/65 Runbooks/Manager Session.md": RUNBOOK,
        "vault/25 Tasks/Alpha Task.md": task("Alpha Task"),
        "vault/25 Tasks/Beta Task.md": task("Beta Task", status="completed", phase="execution"),
    }


def build_claude_wrapper():
    target = pathlib.Path(tempfile.mkdtemp(prefix="predispatch-gate-bin-")) / "claude-wrapper"
    subprocess.run(["go", "build", "-o", str(target), "."], cwd=str(REPO), check=True)
    return str(target)


BIN = build_claude_wrapper()


class World:
    def __init__(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self._tmp.name).resolve()
        self.files = {}
        self.dirs = []
        self.mtimes = {}
        self.env = {
            "HOME": "<ROOT>",
            "TZ": "UTC",
            "MANAGER_PREDISPATCH_STATE_DIR": "<ROOT>/state",
            "SWEEP_GATE_BASE": "<ROOT>/state/sweep-gate-loop",
            "PATH": "<ROOT>/bin",
            "ATTENTION_STATE_DIR": "<ROOT>/attention",
            "SUPERVISOR_HEARTBEAT_DIR": "<ROOT>/heartbeat",
            "SUPERVISOR_OPEN_ITEMS_DIR": "<ROOT>/open-items",
            "SUPERVISOR_SESSION_HOLDS": "<ROOT>/session-holds.json",
            "SUPERVISOR_ROLE_MAP": "<ROOT>/wezterm-role-map.json",
        }
        self.argv = []
        self.stdin = ""
        self.block_stdin = False

    def file(self, rel, content):
        self.files[rel] = content

    def remove(self, rel):
        self.files.pop(rel, None)
        path = self.root / rel
        if path.exists():
            path.unlink()

    def edit(self, rel, fn):
        path = self.root / rel
        content = path.read_text(encoding="utf-8")
        content = fn(content)
        path.write_text(content, encoding="utf-8")
        self.files[rel] = content

    def _env(self):
        env = dict(os.environ)
        for key in (
            "MANAGER_PREDISPATCH_STATE_DIR", "SWEEP_GATE_BASE", "TZ",
            "SUPERVISOR_OPEN_ITEMS_DIR", "CLAUDE_CODE_SESSION_ID",
            "ATTENTION_STATE_DIR", "SUPERVISOR_HEARTBEAT_DIR",
            "SUPERVISOR_SESSION_HOLDS", "SUPERVISOR_ROLE_MAP",
            "XDG_STATE_HOME", "CLAUDE_WRAPPER_BIN",
        ):
            env.pop(key, None)
        for key, value in self.env.items():
            env[key] = value.replace("<ROOT>", str(self.root))
        env["CLAUDE_WRAPPER_BIN"] = BIN
        return env

    def _materialize(self):
        for rel in self.dirs:
            (self.root / rel).mkdir(parents=True, exist_ok=True)
        for rel, content in self.files.items():
            path = self.root / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content.replace("<ROOT>", str(self.root)), encoding="utf-8")
        for rel, stamp in self.mtimes.items():
            path = self.root / rel
            if path.exists():
                os.utime(path, (stamp, stamp))

    def prepare(self, argv, stdin=""):
        self._materialize()
        argv = [a.replace("<ROOT>", str(self.root)) for a in argv]
        proc = subprocess.run(
            PYTHON_RUN + argv,
            input=stdin,
            capture_output=True,
            text=True,
            check=False,
            cwd=str(REPO),
            env=self._env(),
        )
        for path in sorted(self.root.rglob("*")):
            if path.is_file():
                rel = path.relative_to(self.root).as_posix()
                if rel.startswith(("state/", "attention/", "heartbeat/", "open-items/")) or rel in (
                    "session-holds.json", "wezterm-role-map.json",
                ):
                    self.files[rel] = path.read_text(encoding="utf-8").replace("manager-predispatch" + ".py", "manager-predispatch")
        return proc

    def run(self):
        self._materialize()
        argv = [a.replace("<ROOT>", str(self.root)) for a in self.argv]
        env = self._env()
        if self.block_stdin:
            proc = subprocess.Popen(
                PYTHON_RUN + argv,
                stdin=subprocess.PIPE,
                stdout=subprocess.PIPE,
                stderr=subprocess.PIPE,
                text=True,
                cwd=str(REPO),
                env=env,
            )
            try:
                proc.wait(timeout=15)
            except subprocess.TimeoutExpired:
                proc.kill()
                proc.wait()
            stdout = proc.stdout.read()
            stderr = proc.stderr.read()
            code = proc.returncode
            try:
                proc.stdin.close()
            except Exception:
                pass
        else:
            proc = subprocess.run(
                PYTHON_RUN + argv,
                input=self.stdin.replace("<ROOT>", str(self.root)),
                capture_output=True,
                text=True,
                check=False,
                cwd=str(REPO),
                env=env,
            )
            stdout, stderr, code = proc.stdout, proc.stderr, proc.returncode
        roots = sorted({str(self.root), os.path.realpath(str(self.root))}, key=len, reverse=True)

        def scrub(text):
            text = text.replace("manager-predispatch" + ".py", "manager-predispatch")
            for value in roots:
                text = text.replace(value, "<ROOT>")
            text = re.sub(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}[+-]\d{2}:\d{2}", "<ISO>", text)
            return text

        after = {}
        state_dir = self.root / "state"
        if state_dir.exists():
            for path in sorted(state_dir.rglob("*")):
                if path.is_file():
                    rel = path.relative_to(self.root).as_posix()
                    after[rel] = scrub(path.read_text(encoding="utf-8"))
        return scrub(stdout), scrub(stderr), code, after


def make_case(name, build):
    w = World()
    try:
        w.files.update(base_files())
        build(w)
        stdout, stderr, code, after = w.run()
        return {
            "name": name,
            "argv": w.argv,
            "env": w.env,
            "stdin": w.stdin,
            "stdin_block": w.block_stdin,
            "files": w.files,
            "dirs": w.dirs,
            "mtimes": w.mtimes,
            "stdout": stdout,
            "stderr": stderr,
            "exit": code,
            "after": after,
        }
    finally:
        w._tmp.cleanup()


def main():
    cases = []

    def one(name, build):
        cases.append(make_case(name, build))

    VAULT = "<ROOT>/vault"
    SUBJECT = "Goal One"
    PAYLOAD = "│ Alpha Task │ next │ planning │\n"

    def check_argv(*extra):
        return ["--vault", VAULT, "--subject", SUBJECT, "--check", *extra]

    def save_argv(*extra):
        return ["--vault", VAULT, "--subject", SUBJECT, "--save", *extra]

    def prepare_save(w, *extra, payload=PAYLOAD):
        w.file("state/goal-one.table", payload)
        w.prepare(save_argv(*extra))

    # ---- --check ----
    def check_first_run(w):
        w.argv = check_argv()
    one("check first run reports CHANGE", check_first_run)

    def check_no_change(w):
        prepare_save(w)
        w.argv = check_argv()
    one("check after a save reports NOCHANGE", check_no_change)

    def check_actionable_differs(w):
        prepare_save(w)
        w.file("vault/25 Tasks/Alpha Task.md", task("Alpha Task", status="completed", phase="execution"))
        w.argv = check_argv()
    one("check actionable set moved reports CHANGE", check_actionable_differs)

    def check_actionable_waiting(w):
        w.file("state/goal-one.buckets.json", json.dumps(full_set(**{"ready-to-start": ["Alpha Task"]})))
        prepare_save(w)
        w.argv = check_argv()
    one("check reports a stored ready-to-start row", check_actionable_waiting)

    def check_digest_only(w):
        prepare_save(w)
        w.file("vault/25 Tasks/Alpha Task.md", task("Alpha Task", phase="execution"))
        w.argv = check_argv()
    one("check ignores a digest-only move", check_digest_only)

    def check_parked_moved(w):
        w.file("vault/25 Tasks/Alpha Task.md", task("Alpha Task", extra="claude_session_id: 'sid-parked'\n"))
        w.file("heartbeat/sid-parked.json", "{}")
        w.mtimes["heartbeat/sid-parked.json"] = 4102444800.0
        w.file("attention/sid-parked.needs.json", json.dumps({
            "session_id": "sid-parked", "kind": "permission", "state": "open", "detail": "x",
        }))
        prepare_save(w)
        w.remove("attention/sid-parked.needs.json")
        w.argv = check_argv()
    one("check reports a parked set move", check_parked_moved)

    def check_defer_due(w):
        w.file("vault/25 Tasks/Beta Task.md", task("Beta Task", status="completed", phase="execution",
                                                   extra='defer_date: "2099-01-01"\n'))
        prepare_save(w)
        w.file("vault/25 Tasks/Beta Task.md", task("Beta Task", status="completed", phase="execution",
                                                   extra='defer_date: "2000-01-01"\n'))
        w.argv = check_argv()
    one("check reports a defer that came due", check_defer_due)

    def check_fail_open_subject(w):
        w.argv = ["--vault", VAULT, "--subject", "Missing Subject", "--check"]
    one("check fails open on an unresolvable subject", check_fail_open_subject)

    def check_fail_open_tracked(w):
        w.remove("vault/25 Tasks/Alpha Task.md")
        w.remove("vault/25 Tasks/Beta Task.md")
        w.argv = check_argv()
    one("check fails open when the tracked set is unreadable", check_fail_open_tracked)

    # ---- --print ----
    def print_changed(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--print"]
    one("print on first run reports CHANGE", print_changed)

    def print_replay(w):
        prepare_save(w, payload="│ Alpha Task │ next │ planning │\n│ Beta Task │ done │ — │\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--print"]
    one("print replays the stored table on no change", print_replay)

    def print_replay_no_recorded_at(w):
        prepare_save(w)
        w.edit("state/goal-one.json", lambda text: json.dumps(
            {k: v for k, v in json.loads(text).items() if k != "recorded_at"}, indent=2))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--print"]
    one("print names the last sweep when recorded_at is absent", print_replay_no_recorded_at)

    # ---- --save ----
    def save_first_run(w):
        w.file("state/goal-one.table", PAYLOAD)
        w.argv = save_argv()
    one("save records a first run and writes the snapshot", save_first_run)

    def save_with_buckets_flag(w):
        w.file("state/goal-one.table", PAYLOAD)
        w.file("buckets.json", json.dumps(full_set(**{"ready-to-start": ["Alpha Task"]})))
        w.argv = save_argv("--buckets", "<ROOT>/buckets.json")
    one("save persists explicitly named bucket sets", save_with_buckets_flag)

    def save_with_staged_buckets(w):
        w.file("state/goal-one.table", PAYLOAD)
        w.file("state/goal-one.buckets.json", json.dumps(full_set(done=["Beta Task"])))
        w.argv = save_argv()
    one("save folds in the default staged bucket file", save_with_staged_buckets)

    def save_no_change(w):
        prepare_save(w)
        w.argv = save_argv()
    one("save reports no-change without rewriting the snapshot", save_no_change)

    def save_digest_differs(w):
        prepare_save(w)
        w.file("vault/25 Tasks/Alpha Task.md", task("Alpha Task", phase="execution"))
        w.argv = save_argv()
    one("save heals a stale digest and reports digest differs", save_digest_differs)

    def save_buckets_differ(w):
        prepare_save(w)
        w.file("state/goal-one.buckets.json", json.dumps(full_set(done=["Beta Task"])))
        w.argv = save_argv()
    one("save reports bucket sets differ", save_buckets_differ)

    def save_empty_table(w):
        w.file("state/goal-one.table", "")
        w.argv = save_argv()
    one("save refuses an empty table with CHANGE", save_empty_table)

    def save_table_on_stdin(w):
        w.file("state/goal-one.table", PAYLOAD)
        w.stdin = PAYLOAD
        w.argv = save_argv()
    one("save refuses a table on stdin", save_table_on_stdin)

    def save_stdin_timeout(w):
        w.file("state/goal-one.table", PAYLOAD)
        w.block_stdin = True
        w.argv = save_argv()
    one("save exits 3 when stdin never EOFs", save_stdin_timeout)

    def save_wrong_subject(w):
        w.file("state/goal-one.table", "│ Other Task │ next │\n")
        w.file("state/goal-one.tracked.txt", "Alpha Task\n")
        w.argv = save_argv()
    one("save refuses a wrong-subject payload", save_wrong_subject)

    def save_unreadable_buckets(w):
        w.file("state/goal-one.table", PAYLOAD)
        w.argv = save_argv("--buckets", "<ROOT>/missing.json")
    one("save refuses unreadable bucket sets", save_unreadable_buckets)

    def save_bad_bucket_shape(w):
        w.file("state/goal-one.table", PAYLOAD)
        w.file("buckets.json", json.dumps({"ready-to-start": ["Alpha Task"]}))
        w.argv = save_argv("--buckets", "<ROOT>/buckets.json")
    one("save refuses bucket sets that cannot gate", save_bad_bucket_shape)

    def save_custom_payload(w):
        w.file("payloads/custom.table", PAYLOAD)
        w.argv = save_argv("--payload", "<ROOT>/payloads/custom.table")
    one("save reads a payload named with --payload", save_custom_payload)

    def save_snapshot_heals(w):
        prepare_save(w)
        w.remove("state/sweep-gate-loop/vault/goal-one.snapshot.json")
        w.argv = save_argv()
    one("save rewrites a missing loop snapshot even on no change", save_snapshot_heals)

    def save_missing_payload(w):
        w.argv = save_argv()
    one("save with no payload file reports CHANGE", save_missing_payload)

    # ---- --predicate ----
    def pred_no_record(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate with no stored record is NOT-FROZEN", pred_no_record)

    def pred_unreadable_record(w):
        w.file("state/goal-one.json", "{bad")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate with a corrupt record names it unreadable", pred_unreadable_record)

    def pred_frozen(w):
        prepare_save(w)
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate is FROZEN after a matching save", pred_frozen)

    def pred_actionable_differs(w):
        prepare_save(w)
        w.file("vault/25 Tasks/Alpha Task.md", task("Alpha Task", status="in_progress", phase="execution"))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate is NOT-FROZEN when the actionable set moved", pred_actionable_differs)

    def pred_open_ask(w):
        prepare_save(w)
        w.env["CLAUDE_CODE_SESSION_ID"] = "sid-self"
        w.file("open-items/sid-self.json", json.dumps({
            "items": [{"kind": "asked-of-you", "state": "open", "text": "answer me"}],
        }))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate is NOT-FROZEN with an open asked-of-you", pred_open_ask)

    def pred_live_moved(w):
        w.file("vault/25 Tasks/Alpha Task.md", task("Alpha Task", extra="claude_session_id: 'sid-live'\n"))
        prepare_save(w)
        w.file("heartbeat/sid-live.json", "{}")
        w.mtimes["heartbeat/sid-live.json"] = 4102444800.0
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate is NOT-FROZEN when liveness death moved", pred_live_moved)

    def pred_defer_moved(w):
        w.file("vault/25 Tasks/Beta Task.md", task("Beta Task", status="completed", phase="execution",
                                                   extra='defer_date: "2099-01-01"\n'))
        prepare_save(w)
        w.file("vault/25 Tasks/Beta Task.md", task("Beta Task", status="completed", phase="execution",
                                                   extra='defer_date: "2000-01-01"\n'))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate names a row whose defer moved", pred_defer_moved)

    def pred_no_deferred_field(w):
        prepare_save(w)
        w.edit("state/goal-one.json", lambda text: json.dumps(
            {k: v for k, v in json.loads(text).items() if k != "deferred"}, indent=2))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate reports a record with no deferred set", pred_no_deferred_field)

    def pred_empty_tracked(w):
        w.remove("vault/25 Tasks/Alpha Task.md")
        w.remove("vault/25 Tasks/Beta Task.md")
        w.dirs.append("vault/25 Tasks")
        prepare_save(w)
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--predicate"]
    one("predicate is FROZEN with zero tracked rows", pred_empty_tracked)

    OUT.write_text(json.dumps({"cases": cases}, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"wrote {len(cases)} cases to {OUT}")


if __name__ == "__main__":
    main()
