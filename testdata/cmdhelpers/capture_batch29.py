#!/usr/bin/env python3
"""Capture the parity fixture for the manager-predispatch staging slice from the PYTHON.

Covers the CLI modes ported in slice 1: --content-keys, --write-tracked,
--write-buckets, --write-verdicts, --write-payload, --compare-tracked (with
--heal), --blocked-verdicts and --staged-divergence, plus the shared usage and
vault-root boundary checks. The stateful gate modes (--check, --print, --save,
--predicate) are not part of this slice and are not captured here.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch29.py

Writes testdata/cmdhelpers/manager_predispatch.json. Never regenerated from the Go.
"""
import json
import os
import pathlib
import re
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / ("manager-predispatch" + ".py")
PYTHON_RUN = [sys.executable, "-c", "import sys; p=sys.argv.pop(1); sys.argv[0]='manager-predispatch'; g={'__name__':'__main__','__file__':p}; exec(compile(open(p, encoding='utf-8').read(), p, 'exec'), g)", str(SCRIPT)]
OUT = REPO / "testdata" / "cmdhelpers" / "manager_predispatch.json"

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
- [[Goal Two]]
"""


def full_set(**overrides):
    payload = {name: [] for name in DECLARED}
    payload.update(overrides)
    return payload


def task(name, status="in_progress", phase="execution", extra=""):
    return f"---\nstatus: {status}\nphase: {phase}\n{extra}---\n\n# Tasks\n\n- [ ] one\n"


def base_files():
    files = {
        "vault/24 Goals/Goal One.md": GOAL_PAGE,
        "vault/24 Goals/Goal Two.md": GOAL_PAGE,
        "vault/23 Topics/Topic One.md": TOPIC_PAGE,
        "vault/65 Runbooks/Manager Session.md": RUNBOOK,
        "vault/25 Tasks/Alpha Task.md": task("Alpha Task"),
        "vault/25 Tasks/Beta Task.md": task("Beta Task"),
        "vault/25 Tasks/Gamma Task.md": task("Gamma Task"),
    }
    return files


class World:
    def __init__(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self._tmp.name).resolve()
        self.files = {}
        self.dirs = []
        self.env = {}
        self.argv = []
        self.stdin = ""

    def file(self, rel, content):
        self.files[rel] = content

    def run(self):
        for rel in self.dirs:
            (self.root / rel).mkdir(parents=True, exist_ok=True)
        for rel, content in self.files.items():
            path = self.root / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content.replace("<ROOT>", str(self.root)), encoding="utf-8")
        env = dict(os.environ)
        for key in (
            "MANAGER_PREDISPATCH_STATE_DIR", "SWEEP_GATE_BASE", "TZ",
            "SUPERVISOR_OPEN_ITEMS_DIR", "CLAUDE_CODE_SESSION_ID",
            "ATTENTION_STATE_DIR", "SUPERVISOR_HEARTBEAT_DIR",
        ):
            env.pop(key, None)
        env["HOME"] = str(self.root)
        env["TZ"] = "UTC"
        env["MANAGER_PREDISPATCH_STATE_DIR"] = str(self.root / "state")
        env["SWEEP_GATE_BASE"] = str(self.root / "sweep-gate-loop")
        for key, value in self.env.items():
            env[key] = value.replace("<ROOT>", str(self.root))
        argv = [a.replace("<ROOT>", str(self.root)) for a in self.argv]
        proc = subprocess.run(
            PYTHON_RUN + argv,
            input=self.stdin.replace("<ROOT>", str(self.root)),
            capture_output=True,
            text=True,
            check=False,
            cwd=str(REPO),
            env=env,
        )
        roots = sorted({str(self.root), os.path.realpath(str(self.root))}, key=len, reverse=True)

        def scrub(text):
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
        return scrub(proc.stdout), scrub(proc.stderr), proc.returncode, after


def make_case(name, build):
    w = World()
    try:
        w.files.update(base_files())
        w.env = {"MANAGER_PREDISPATCH_STATE_DIR": "<ROOT>/state"}
        build(w)
        stdout, stderr, code, after = w.run()
        return {
            "name": name,
            "argv": w.argv,
            "env": w.env,
            "stdin": w.stdin,
            "files": w.files,
            "dirs": w.dirs,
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

    # ---- usage / boundary ----
    def missing_subject(w):
        w.argv = ["--vault", VAULT, "--content-keys"]
    one("usage missing subject", missing_subject)

    def missing_vault(w):
        w.argv = ["--subject", SUBJECT, "--content-keys"]
    one("usage missing vault", missing_vault)

    def no_mode(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT]
    one("usage no mode", no_mode)

    def two_modes(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--content-keys", "--write-tracked"]
    one("usage two modes", two_modes)

    def relative_vault(w):
        w.argv = ["--vault", "vault", "--subject", SUBJECT, "--content-keys"]
    one("vault relative path is a usage error", relative_vault)

    def missing_vault_dir(w):
        w.argv = ["--vault", "<ROOT>/nope", "--subject", SUBJECT, "--content-keys"]
    one("vault missing directory is a usage error", missing_vault_dir)

    def file_vault(w):
        w.file("not-a-dir", "x")
        w.argv = ["--vault", "<ROOT>/not-a-dir", "--subject", SUBJECT, "--content-keys"]
    one("vault file is a usage error", file_vault)

    def non_vault_root(w):
        w.dirs.append("plain")
        w.argv = ["--vault", "<ROOT>/plain", "--subject", SUBJECT, "--content-keys"]
    one("vault without markers is a usage error", non_vault_root)

    def heal_without_compare(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--heal", "--write-tracked"]
    one("heal without compare-tracked is a usage error", heal_without_compare)

    # ---- content-keys ----
    def content_key_row(w):
        w.file("rows/Row.md", (
            "---\n"
            "status: in_progress\n"
            "phase: execution\n"
            "mode: interactive\n"
            "last_auto_resume: 2026-01-01\n"
            "claude_session_id: abc-123\n"
            "metrics_sessions:\n"
            "    - session_id: one\n"
            "    - session_id: two\n"
            "goals:\n"
            "    - '[[Goal One]]'\n"
            "assignee: manager\n"
            "---\n\nbody\n"
        ))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--content-keys"]
        w.stdin = "<ROOT>/rows/Row.md\n"
    one("content-keys excludes the four tick fields with their blocks", content_key_row)

    def content_key_order_and_trim(w):
        w.file("rows/A.md", "---\nstatus: next\n---\n")
        w.file("rows/B.md", "---\nstatus: done\n---\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--content-keys"]
        w.stdin = "\n  <ROOT>/rows/A.md  \n\n<ROOT>/rows/B.md\n"
    one("content-keys keeps input order and trims paths", content_key_order_and_trim)

    def content_key_blank_ends_block(w):
        w.file("rows/Blank.md", (
            "---\n"
            "metrics_sessions:\n"
            "    - session_id: one\n"
            "\n"
            "    - session_id: kept\n"
            "status: next\n"
            "---\n"
        ))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--content-keys"]
        w.stdin = "<ROOT>/rows/Blank.md\n"
    one("content-keys blank line ends an excluded block", content_key_blank_ends_block)

    def content_key_unreadable(w):
        w.file("rows/A.md", "---\nstatus: next\n---\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--content-keys"]
        w.stdin = "<ROOT>/rows/A.md\n<ROOT>/rows/Missing.md\n"
    one("content-keys reports an unreadable path and exits 2", content_key_unreadable)

    def content_key_directory(w):
        w.dirs.append("rows/Dir.md")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--content-keys"]
        w.stdin = "<ROOT>/rows/Dir.md\n"
    one("content-keys reports a directory path unreadable", content_key_directory)

    # ---- write-tracked ----
    def write_tracked_plain(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-tracked"]
        w.stdin = "Alpha Task\nBeta Task\n"
    one("write-tracked writes the bare stems and prints the path", write_tracked_plain)

    def write_tracked_normalises(w):
        w.argv = ["--vault", VAULT, "--subject", "Goal One", "--write-tracked"]
        w.stdin = "25 Tasks/Alpha Task.md\nAlpha Task\nbeta task.md\nBeta Task\n"
    one("write-tracked normalises suffixes, paths and duplicates", write_tracked_normalises)

    def write_tracked_many_rewrites(w):
        names = "\n".join(f"Task {i}.md" for i in range(12))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-tracked"]
        w.stdin = names + "\n"
    one("write-tracked truncates the normalisation note past ten", write_tracked_many_rewrites)

    def write_tracked_empty(w):
        w.file("state/goal-one.tracked.txt", "Previous\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-tracked"]
        w.stdin = "\n   \n"
    one("write-tracked refuses an empty set and leaves the previous file", write_tracked_empty)

    def write_tracked_normalised_away(w):
        w.file("state/goal-one.tracked.txt", "Previous\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-tracked"]
        w.stdin = ".md\n"
    one("write-tracked refuses a set that normalises away", write_tracked_normalised_away)

    def write_tracked_slug(w):
        w.argv = ["--vault", VAULT, "--subject", "Some Subject!", "--write-tracked"]
        w.stdin = "Alpha Task\n"
    one("write-tracked keys the file on the subject slug", write_tracked_slug)

    # ---- write-buckets ----
    def write_buckets_ok(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps(full_set(**{"ready-to-start": ["Alpha Task"], "done": ["Beta Task"]}))
    one("write-buckets accepts a complete declared classification", write_buckets_ok)

    def write_buckets_one_empty(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps(full_set(progressing=["Alpha Task"]))
    one("write-buckets accepts empty buckets beside a populated one", write_buckets_one_empty)

    def write_buckets_invalid_json(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = "not json"
    one("write-buckets refuses invalid JSON", write_buckets_invalid_json)

    def write_buckets_empty_object(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = "{}"
    one("write-buckets refuses an empty object", write_buckets_empty_object)

    def write_buckets_count(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps({"progressing": 5})
    one("write-buckets refuses a count where names are required", write_buckets_count)

    def write_buckets_all_empty(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps({"done": []})
    one("write-buckets refuses an all-empty set", write_buckets_all_empty)

    def write_buckets_undeclared(w):
        payload = full_set()
        payload["orphan"] = ["Alpha Task"]
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps(payload)
    one("write-buckets refuses an undeclared key", write_buckets_undeclared)

    def write_buckets_missing(w):
        payload = full_set(progressing=["Alpha Task"])
        payload.pop("done")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps(payload)
    one("write-buckets refuses a missing declared bucket", write_buckets_missing)

    def write_buckets_no_runbook(w):
        w.files.pop("vault/65 Runbooks/Manager Session.md")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps(full_set(done=["Alpha Task"]))
    one("write-buckets refuses a vault with no runbook", write_buckets_no_runbook)

    def write_buckets_unparseable_runbook(w):
        w.file("vault/65 Runbooks/Manager Session.md", "# Runbook\n\nNo declaration here.\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-buckets"]
        w.stdin = json.dumps(full_set(done=["Alpha Task"]))
    one("write-buckets refuses an unparseable declaration", write_buckets_unparseable_runbook)

    def write_buckets_runbook_override(w):
        w.file("other.md", (
            "# Other\n\n"
            "Step 4 — Classify into the full bucket set ( alpha / beta ):\n\n"
            "- **Non-bucket dispositions — `gamma`.**\n"
        ))
        w.argv = [
            "--vault", VAULT, "--subject", SUBJECT,
            "--write-buckets", "--runbook", "<ROOT>/other.md",
        ]
        w.stdin = json.dumps({"alpha": ["A"], "beta": [], "gamma": ["B"]})
    one("write-buckets reads the --runbook override", write_buckets_runbook_override)

    # ---- write-verdicts ----
    def write_verdicts_ok(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({
            "Alpha Task": {"verdict": "blocked", "score": None, "content_key": "aaaa1111bbbb2222"},
            "Beta Task": {"verdict": "unfixable", "score": 3, "content_key": "cccc3333dddd4444", "reason": "needs a human"},
        })
    one("write-verdicts writes the cache and prints its path", write_verdicts_ok)

    def write_verdicts_invalid_json(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = "{oops"
    one("write-verdicts refuses invalid JSON", write_verdicts_invalid_json)

    def write_verdicts_non_object(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = "[]"
    one("write-verdicts refuses a non-object payload", write_verdicts_non_object)

    def write_verdicts_empty(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = "{}"
    one("write-verdicts refuses an empty cache", write_verdicts_empty)

    def write_verdicts_no_key(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "blocked", "score": None}})
    one("write-verdicts refuses an entry with no content_key", write_verdicts_no_key)

    def write_verdicts_no_verdict(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"content_key": "k"}})
    one("write-verdicts refuses an entry with no verdict", write_verdicts_no_verdict)

    def write_verdicts_needs_reason(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "needs-you", "content_key": "k"}})
    one("write-verdicts refuses a needs-you entry with no reason", write_verdicts_needs_reason)

    def write_verdicts_blank_reason(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "reframe", "content_key": "k", "reason": "  "}})
    one("write-verdicts refuses a blank reason on a verdict that needs one", write_verdicts_blank_reason)

    def write_verdicts_non_string_reason(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "blocked", "content_key": "k", "reason": 5}})
    one("write-verdicts refuses a non-string reason", write_verdicts_non_string_reason)

    def write_verdicts_bool_score(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "blocked", "content_key": "k", "score": True}})
    one("write-verdicts refuses a bool score", write_verdicts_bool_score)

    def write_verdicts_float_score(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "blocked", "content_key": "k", "score": 1.5}})
    one("write-verdicts refuses a float score", write_verdicts_float_score)

    def write_verdicts_grandfather(w):
        w.file("state/goal-one.verdicts.json", json.dumps({
            "Alpha Task": {"verdict": "needs-you", "content_key": "samekey"},
        }, indent=2))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({
            "Alpha Task": {"verdict": "needs-you", "content_key": "samekey"},
        })
    one("write-verdicts grandfathers an unchanged reasonless entry", write_verdicts_grandfather)

    def write_verdicts_moved_key_refused(w):
        w.file("state/goal-one.verdicts.json", json.dumps({
            "Alpha Task": {"verdict": "needs-you", "content_key": "oldkey"},
        }, indent=2))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({
            "Alpha Task": {"verdict": "needs-you", "content_key": "newkey"},
        })
    one("write-verdicts refuses a needs-you entry once its content_key moves", write_verdicts_moved_key_refused)

    def write_verdicts_abbreviation(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha…Task": {"verdict": "blocked", "content_key": "k"}})
    one("write-verdicts refuses a key carrying the abbreviation marker", write_verdicts_abbreviation)

    def write_verdicts_renamed(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"alpha task": {"verdict": "blocked", "content_key": "k"}})
    one("write-verdicts stores a resolvable name under the file's own title", write_verdicts_renamed)

    def write_verdicts_renamed_refusal(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"alpha task": {"verdict": "needs-you", "content_key": "k"}})
    one("write-verdicts names the re-keyed title on a refusal", write_verdicts_renamed_refusal)

    def write_verdicts_collision(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({
            "alpha task": {"verdict": "blocked", "content_key": "a"},
            "Alpha Task": {"verdict": "blocked", "content_key": "b"},
        })
    one("write-verdicts refuses two keys that resolve to one row", write_verdicts_collision)

    def write_verdicts_unresolvable_suffix(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Missing.md": {"verdict": "blocked", "content_key": "k"}})
    one("write-verdicts strips a suffix from an unresolvable name", write_verdicts_unresolvable_suffix)

    def write_verdicts_stored_collision(w):
        w.file("state/goal-one.verdicts.json", json.dumps({
            "alpha task": {"verdict": "needs-you", "content_key": "samekey"},
            "Alpha Task": {"verdict": "blocked", "content_key": "other"},
        }))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({
            "Alpha Task": {"verdict": "needs-you", "content_key": "samekey"},
        })
    one("write-verdicts tolerates a two-spelling stored cache and names the drop", write_verdicts_stored_collision)

    def write_verdicts_missing_tasks_dir(w):
        for rel in list(w.files):
            if rel.startswith("vault/25 Tasks/"):
                w.files.pop(rel)
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "blocked", "content_key": "k"}})
    one("write-verdicts notes an unreadable tasks dir", write_verdicts_missing_tasks_dir)

    def write_verdicts_empty_tasks_dir(w):
        for rel in list(w.files):
            if rel.startswith("vault/25 Tasks/"):
                w.files.pop(rel)
        w.dirs.append("vault/25 Tasks")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "blocked", "content_key": "k"}})
    one("write-verdicts notes an empty tasks dir", write_verdicts_empty_tasks_dir)

    def write_verdicts_refusal_leaves_cache(w):
        w.file("state/goal-one.verdicts.json", json.dumps({
            "Alpha Task": {"verdict": "blocked", "content_key": "good"},
        }))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-verdicts"]
        w.stdin = json.dumps({"Alpha Task": {"verdict": "needs-you", "content_key": "bad"}})
    one("write-verdicts refusal leaves the previous cache untouched", write_verdicts_refusal_leaves_cache)

    # ---- write-payload ----
    def write_payload_ok(w):
        w.file("state/goal-one.tracked.txt", "Alpha Task\nBeta Task\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-payload"]
        w.stdin = "┌ Table ┐\n│ Alpha Task │\n└────────────┘\n"
    one("write-payload writes the table and prints its path", write_payload_ok)

    def write_payload_strips_links(w):
        w.file("state/goal-one.tracked.txt", "Alpha Task\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-payload"]
        w.stdin = "row \x1b]8;;https://x\x1b\\Alpha Task\x1b]8;;\x1b\\ end\n"
    one("write-payload strips OSC 8 hyperlinks", write_payload_strips_links)

    def write_payload_empty(w):
        w.file("state/goal-one.table", "Previous table\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-payload"]
        w.stdin = "  \n"
    one("write-payload refuses an empty table and leaves the previous file", write_payload_empty)

    def write_payload_wrong_subject(w):
        w.file("state/goal-one.tracked.txt", "Alpha Task\n")
        w.file("state/goal-one.table", "Previous table\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-payload"]
        w.stdin = "│ Other Subject Row │\n"
    one("write-payload refuses a table sharing no name with the staged set", write_payload_wrong_subject)

    def write_payload_no_staged_set(w):
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-payload"]
        w.stdin = "│ Other Subject Row │\n"
    one("write-payload is unpoliced without a staged tracked set", write_payload_no_staged_set)

    def write_payload_prefix_match(w):
        long_name = "A Very Long Task Name That Exceeds Twenty Characters"
        w.file("state/goal-one.tracked.txt", long_name + "\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--write-payload"]
        w.stdin = "│ A Very Long Task Nam… │\n"
    one("write-payload accepts an elided long name by prefix", write_payload_prefix_match)

    # ---- compare-tracked ----
    def snapshot(w, tasks, recorded_at="2026-01-01T00:00:00+00:00"):
        w.file("sweep-gate-loop/vault/goal-one.snapshot.json", json.dumps({
            "recorded_at": recorded_at,
            "tasks": {name: {"status": "next"} for name in tasks},
        }))

    def compare_identical(w):
        w.file("state/goal-one.tracked.txt", "Goal One\n")
        snapshot(w, ["Goal One"])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked"]
    one("compare-tracked reports identical memberships", compare_identical)

    def compare_identical_heal(w):
        w.file("state/goal-one.tracked.txt", "Goal One\n")
        snapshot(w, ["Goal One"])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked", "--heal"]
    one("compare-tracked --heal reports complete on identical memberships", compare_identical_heal)

    def compare_healthy(w):
        w.file("state/topic-one.tracked.txt", "Goal One\nGoal Two\n")
        w.file("sweep-gate-loop/vault/topic-one.snapshot.json", json.dumps({
            "recorded_at": "2026-01-01T00:00:00+00:00",
            "tasks": {"Goal One": {}},
        }))
        w.argv = ["--vault", VAULT, "--subject", "Topic One", "--compare-tracked"]
    one("compare-tracked renders the healthy asymmetry without a warning", compare_healthy)

    def compare_suspect(w):
        w.file("state/topic-one.tracked.txt", "Goal One\n")
        w.file("sweep-gate-loop/vault/topic-one.snapshot.json", json.dumps({
            "recorded_at": "2026-01-01T00:00:00+00:00",
            "tasks": {"Goal One": {}, "Goal Two": {}},
        }))
        w.argv = ["--vault", VAULT, "--subject", "Topic One", "--compare-tracked"]
    one("compare-tracked reports caller-scan-suspect and exits 10", compare_suspect)

    def compare_suspect_heal(w):
        w.file("state/topic-one.tracked.txt", "Goal One\n")
        w.file("sweep-gate-loop/vault/topic-one.snapshot.json", json.dumps({
            "recorded_at": "2026-01-01T00:00:00+00:00",
            "tasks": {"Goal One": {}, "Goal Two": {}},
        }))
        w.argv = ["--vault", VAULT, "--subject", "Topic One", "--compare-tracked", "--heal"]
    one("compare-tracked --heal refreshes a strict subset", compare_suspect_heal)

    def compare_overshoot(w):
        w.file("state/goal-one.tracked.txt", "Goal One\nExtra\n")
        snapshot(w, ["Goal One"])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked", "--heal"]
    one("compare-tracked --heal never writes on caller-overshoot", compare_overshoot)

    def compare_both_moved(w):
        w.file("state/goal-one.tracked.txt", "Goal One\nExtra\n")
        snapshot(w, ["Goal One", "Gate Extra"])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked", "--heal"]
    one("compare-tracked --heal never writes when neither side is exonerated", compare_both_moved)

    def compare_format(w):
        w.file("state/goal-one.tracked.txt", "Caller A\n")
        snapshot(w, ["Gate B"])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked"]
    one("compare-tracked flags a disjoint pair as caller-format exit 11", compare_format)

    def compare_format_truncated(w):
        w.file("state/goal-one.tracked.txt", "\n".join(f"Caller {i}" for i in range(12)) + "\n")
        snapshot(w, [f"Gate {i}" for i in range(12)])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked"]
    one("compare-tracked truncates the name lists past ten", compare_format_truncated)

    def compare_unreadable_snapshot(w):
        w.file("state/goal-one.tracked.txt", "Goal One\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked"]
    one("compare-tracked never reports agreement when the snapshot is missing", compare_unreadable_snapshot)

    def compare_corrupt_snapshot(w):
        w.file("state/goal-one.tracked.txt", "Goal One\n")
        w.file("sweep-gate-loop/vault/goal-one.snapshot.json", "{bad")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked"]
    one("compare-tracked reports a corrupt snapshot unavailable", compare_corrupt_snapshot)

    def compare_empty_snapshot(w):
        w.file("state/goal-one.tracked.txt", "Goal One\n")
        snapshot(w, [])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked"]
    one("compare-tracked reports a snapshot with no tasks membership", compare_empty_snapshot)

    def compare_no_staged(w):
        snapshot(w, ["Goal One"])
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--compare-tracked"]
    one("compare-tracked without a staged set is a usage error", compare_no_staged)

    def compare_unclassified(w):
        w.file("vault/23 Topics/Broken Topic.md", "---\npage_type: topic\n---\n\nNo goals section.\n")
        w.file("state/broken-topic.tracked.txt", "Caller A\n")
        w.file("sweep-gate-loop/vault/broken-topic.snapshot.json", json.dumps({
            "recorded_at": "2026-01-01T00:00:00+00:00",
            "tasks": {"Gate B": {}},
        }))
        w.argv = ["--vault", VAULT, "--subject", "Broken Topic", "--compare-tracked"]
    one("compare-tracked says unclassified when the declaration cannot be read", compare_unclassified)

    # ---- blocked-verdicts ----
    def blocked_fixture(w):
        w.file("vault/25 Tasks/Done Task.md", task("Done Task", status="completed"))
        w.file("vault/25 Tasks/Open Task.md", task("Open Task", status="in_progress"))
        w.file("vault/25 Tasks/Done's Task.md", task("Done's Task", status="completed"))
        w.file("vault/25 Tasks/Ready Task.md", task("Ready Task"))
        w.file("vault/25 Tasks/Mixed Task.md", task(
            "Mixed Task",
            extra=(
                "blocked_by:\n"
                "    - '[[Done Task]]'\n"
                "    - '[[Open Task]]'\n"
                "    - '[[Missing Task]]'\n"
            ),
        ))
        w.file("vault/25 Tasks/All Met Task.md", task(
            "All Met Task", extra="blocked_by:\n    - '[[Done Task]]'\n",
        ))
        w.file("vault/25 Tasks/Escaped Task.md", task(
            "Escaped Task", extra="blocked_by:\n    - '[[Done''s Task]]'\n",
        ))
        w.file("vault/25 Tasks/Case Task.md", task(
            "Case Task", extra="blocked_by:\n    - '[[done task]]'\n",
        ))
        w.file("vault/25 Tasks/Unparsed Task.md", task(
            "Unparsed Task", extra="blocked_by:\n    - Plain Name\n",
        ))
        w.file("vault/25 Tasks/Declared Empty.md", task(
            "Declared Empty", extra="blocked_by: []\n",
        ))
        w.file("vault/25 Tasks/Unreadable Task.md", "no frontmatter here\n")

    def blocked_all(w):
        blocked_fixture(w)
        w.file("state/goal-one.tracked.txt", "\n".join([
            "Mixed Task", "All Met Task", "Ready Task", "Unparsed Task",
            "Escaped Task", "Case Task", "Declared Empty", "Unreadable Task",
            "Missing File", "open task",
        ]) + "\n")
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--blocked-verdicts"]
    one("blocked-verdicts classifies every staged row in order", blocked_all)

    def blocked_no_staged(w):
        blocked_fixture(w)
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--blocked-verdicts"]
    one("blocked-verdicts without a staged set is a usage error", blocked_no_staged)

    # ---- staged-divergence ----
    def divergence(w, stored, staged):
        if stored is not None:
            w.file("state/goal-one.json", stored if isinstance(stored, str) else json.dumps(stored))
        if staged is not None:
            w.file("state/goal-one.buckets.json", staged if isinstance(staged, str) else json.dumps(staged))
        w.argv = ["--vault", VAULT, "--subject", SUBJECT, "--staged-divergence"]

    def sd_no_store(w):
        divergence(w, None, None)
    one("staged-divergence with no store fails open", sd_no_store)

    def sd_store_unreadable(w):
        divergence(w, "{bad", None)
    one("staged-divergence reports an unreadable store as consistent", sd_store_unreadable)

    def sd_store_not_object(w):
        divergence(w, "[]", None)
    one("staged-divergence reports a non-object store as consistent", sd_store_not_object)

    def sd_no_staged(w):
        divergence(w, {"bucket_sets": {"done": ["A"]}, "recorded_at": "2026-01-01T00:00:00+00:00"}, None)
    one("staged-divergence with no staged classification is consistent", sd_no_staged)

    def sd_staged_unreadable(w):
        divergence(w, {"bucket_sets": {"done": ["A"]}}, "{bad")
    one("staged-divergence reports an unreadable staged file divergent", sd_staged_unreadable)

    def sd_staged_not_object(w):
        divergence(w, {"bucket_sets": {"done": ["A"]}}, "[]")
    one("staged-divergence reports a non-object staged file divergent", sd_staged_not_object)

    def sd_no_bucket_half(w):
        divergence(w, {"recorded_at": "2026-01-01T00:00:00+00:00"}, {"done": ["A", "B"]})
    one("staged-divergence reports a store with no bucket half divergent", sd_no_bucket_half)

    def sd_equal(w):
        payload = {"done": ["A"], "ready-to-start": ["B", "C"]}
        divergence(w, {"bucket_sets": payload, "recorded_at": "2026-01-01T00:00:00+00:00"}, payload)
    one("staged-divergence reports equal content consistent", sd_equal)

    def sd_differs(w):
        stored = {"done": ["B"], "ready-to-start": ["A"], "waiting-on-human": ["Old"]}
        staged = {"done": ["B"], "ready-to-start": ["C"], "stuck": ["D"]}
        divergence(w, {"bucket_sets": stored, "recorded_at": "2026-01-01T00:00:00+00:00"}, staged)
    one("staged-divergence names the moved buckets and exits 10", sd_differs)

    def sd_recorded_missing(w):
        divergence(w, {"bucket_sets": {"done": ["A"]}}, {"done": ["A"]})
    one("staged-divergence names an unstated recorded_at", sd_recorded_missing)

    OUT.write_text(json.dumps({"cases": cases}, indent=2, ensure_ascii=False) + "\n", encoding="utf-8")
    print(f"wrote {len(cases)} cases to {OUT}")


if __name__ == "__main__":
    main()
