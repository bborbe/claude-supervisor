#!/usr/bin/env python3
"""Capture the parity fixture for `open-items` from the PYTHON, before deletion.

Every case ran the Python open-items script in a self-contained temp tree whose ambient inputs
are shims on PATH:

  * `wezterm`     — answers `wezterm cli list --format json` from `$FIXTURE_PANES`
  * `vault-cli`   — answers `vault-cli --output json config list` from `$FIXTURE_VAULT_CONFIG`
                    (defaulting to `<ROOT>/home/vault-a`)
  * `python3`     — `exec "$@"`, so the sibling `attention-ask.py` fake (a shell script) runs
                    without a real Python interpreter on the replayed PATH
  * `attention-ask.py` — a shell fake reading `$FAKE_ATTENTION_CONFIG`

Run from the repo root:

    python3 testdata/cmdhelpers/capture_open_items.py

Writes testdata/cmdhelpers/open_items.json. The fixture is the oracle and is never
regenerated from the Go.
"""
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / ("open-items" + ".py")
OUT = REPO / "testdata" / "cmdhelpers" / "open_items.json"
SOURCE_REVISION = "0ac0236c6"

TS_RE = re.compile(r"\d{4}-\d{2}-\d{2}T\d{2}:\d{2}:\d{2}Z")
AGE_RE = re.compile(r" · \d+[mhd](?= · |\n|$)")

WEZTERM_SHIM = """#!/bin/sh
if [ "$FIXTURE_PANES" = "FAIL" ]; then
  exit 1
fi
if [ -n "$FIXTURE_PANES" ]; then
  printf '%s\\n' "$FIXTURE_PANES"
else
  printf '[]\\n'
fi
"""

VAULT_CLI_SHIM = """#!/bin/sh
if [ "$FIXTURE_VAULT_CONFIG" = "FAIL" ]; then
  exit 1
fi
if [ -n "$FIXTURE_VAULT_CONFIG" ]; then
  printf '%s\\n' "$FIXTURE_VAULT_CONFIG"
else
  printf '[{"path":"%s/home/vault-a","tasks_dir":"25 Tasks"}]\\n' "$FIXTURE_ROOT"
fi
"""

PYTHON_SHIM = """#!/bin/sh
script="$1"
shift
exec "$script" "$@"
"""

ATTENTION_FAKE = """#!/bin/sh
conf="$FAKE_ATTENTION_CONFIG"
if [ -n "$FAKE_ATTENTION_LOG" ]; then
  printf 'CALL\\n' >> "$FAKE_ATTENTION_LOG"
  for arg in "$@"; do
    printf 'ARG:%s\\n' "$arg" >> "$FAKE_ATTENTION_LOG"
  done
fi
verb="$1"
if [ "$verb" = "post" ]; then
  if grep -q '^post_exit=' "$conf" 2>/dev/null; then
    exit_code=$(grep '^post_exit=' "$conf" | cut -d= -f2-)
  else
    exit_code=0
  fi
  if grep -q '^post_stdout=' "$conf" 2>/dev/null; then
    out=$(grep '^post_stdout=' "$conf" | cut -d= -f2-)
  else
    out="ITEM_ID: card-1"
  fi
  if grep -q '^post_stderr=' "$conf" 2>/dev/null; then
    err=$(grep '^post_stderr=' "$conf" | cut -d= -f2-)
  else
    err=""
  fi
  [ -n "$err" ] && printf '%s\\n' "$err" >&2
  [ -n "$out" ] && printf '%s\\n' "$out"
  exit "$exit_code"
fi
if [ "$verb" = "poll" ]; then
  item="$2"
  if grep -q "^poll_exit_${item}=" "$conf" 2>/dev/null; then
    exit_code=$(grep "^poll_exit_${item}=" "$conf" | cut -d= -f2-)
  else
    exit_code=0
  fi
  if grep -q "^poll_stdout_${item}=" "$conf" 2>/dev/null; then
    out=$(grep "^poll_stdout_${item}=" "$conf" | cut -d= -f2-)
  else
    out="OPEN"
  fi
  if grep -q "^poll_stderr_${item}=" "$conf" 2>/dev/null; then
    err=$(grep "^poll_stderr_${item}=" "$conf" | cut -d= -f2-)
  else
    err=""
  fi
  [ -n "$err" ] && printf '%s\\n' "$err" >&2
  [ -n "$out" ] && printf '%s\\n' "$out"
  exit "$exit_code"
fi
exit 1
"""

DRIVER = r"""
import importlib.util, os, sys
script = sys.argv[1]
spec = importlib.util.spec_from_file_location("open_items_under_test", script)
mod = importlib.util.module_from_spec(spec)
spec.loader.exec_module(mod)
sys.executable = os.path.join(os.environ["FIXTURE_ROOT"], "bin", "python3")
sys.argv = [script] + sys.argv[2:]
try:
    rc = mod.main()
    code = rc if isinstance(rc, int) else 0
except SystemExit as exc:
    if exc.code is None:
        code = 0
    elif isinstance(exc.code, int):
        code = exc.code
    else:
        print(exc.code, file=sys.stderr)
        code = 1
sys.exit(code)
"""

SETUP_FILES = {
    "bin/wezterm": WEZTERM_SHIM,
    "bin/vault-cli": VAULT_CLI_SHIM,
    "bin/python3": PYTHON_SHIM,
    "home/.claude/plugins/marketplaces/claude-supervisor/scripts/attention-ask.py":
        ATTENTION_FAKE,
}


def item(**overrides):
    base = {
        "id": "entry-one",
        "kind": "asked-of-me",
        "text": "do it",
        "created_at": "2026-12-01T10:00:00Z",
        "resolves_on": "task file status: completed",
        "task": None,
        "task_path": None,
        "held_in_pane": None,
        "origin_pane": None,
        "origin_session": None,
        "state": "open",
        "answer": None,
        "answered_at": None,
        "note": None,
        "noted_at": None,
        "closed_at": None,
        "closed_evidence": None,
        "card_item_id": None,
        "card_options": None,
        "card_recommend": None,
    }
    base.update(overrides)
    return base


def ledger(items, session_id="s1", origin_session_id=None):
    data = {
        "session_id": session_id,
        "updated_at": "2026-12-01T10:00:00Z",
        "items": items,
        "origin_session_id": origin_session_id or session_id,
    }
    return json.dumps(data, indent=2) + "\n"


def task_file(title, status="completed"):
    return "---\nstatus: %s\n---\n" % status


def write_file(root, rel, content):
    path = os.path.join(root, rel)
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(content.replace("<ROOT>", root))
    os.chmod(path, 0o755)


def normalize_text(text, root):
    text = text.replace(root, "<ROOT>")
    text = TS_RE.sub("<TS>", text)
    text = re.sub(r"added ([0-9a-f]{8}) ", "added <ID> ", text)
    text = re.sub(r"for entry ([0-9a-f]{8})", "for entry <ID>", text)
    text = re.sub(r"entry ([0-9a-f]{8})", "entry <ID>", text)
    text = re.sub(r"--id ([0-9a-f]{8})", "--id <ID>", text)
    text = re.sub(r"could not post a card for ([0-9a-f]{8})", "could not post a card for <ID>", text)
    text = re.sub(r'"id": "([0-9a-f]{8})"', '"id": "<ID>"', text)
    text = re.sub(r"open-items:([0-9a-f]{8})", "open-items:<ID>", text)
    return text


def normalize_stdout(text, root):
    return AGE_RE.sub(" · <AGE>", normalize_text(text, root))


def snapshot(root):
    tree = {}
    for directory, subdirs, names in os.walk(root):
        rel_dir = os.path.relpath(directory, root)
        subdirs[:] = [d for d in subdirs if not (
            rel_dir == "." and d == "bin"
            or rel_dir.startswith("home/.claude/plugins")
            or os.path.join(rel_dir, d).startswith("home/.claude/plugins")
        )]
        for name in sorted(names):
            path = os.path.join(directory, name)
            rel = os.path.relpath(path, root)
            if rel.startswith("home/.claude/plugins") or rel.startswith("bin/"):
                continue
            with open(path, encoding="utf-8", errors="replace") as handle:
                tree[rel] = handle.read()
    return tree


def run_case(script, name, argv, files=None, env_extra=None):
    root = tempfile.mkdtemp(prefix="open-items-")
    try:
        for rel, content in SETUP_FILES.items():
            write_file(root, rel, content)
        script_dir = os.path.join(
            root, "home", ".claude", "plugins", "marketplaces",
            "claude-supervisor", "scripts",
        )
        os.makedirs(script_dir, exist_ok=True)
        copied = os.path.join(script_dir, "open-items" + ".py")
        shutil.copyfile(script, copied)
        input_files = {}
        for rel, content in (files or {}).items():
            write_file(root, rel, content)
            input_files[rel] = content
        env = {
            "HOME": os.path.join(root, "home"),
            "FIXTURE_ROOT": root,
            "PATH": os.path.join(root, "bin") + ":/usr/bin:/bin",
            "LC_ALL": "C.UTF-8",
            "TZ": "UTC",
        }
        for key, value in (env_extra or {}).items():
            env[key] = value.replace("<ROOT>", root)
        expanded_argv = [a.replace("<ROOT>", root) for a in argv]
        proc = subprocess.run(
            [sys.executable, "-c", DRIVER, copied] + expanded_argv,
            capture_output=True, text=True, cwd=root, env=env, check=False,
        )
        after = {}
        for rel, content in snapshot(root).items():
            after[rel] = normalize_text(content, root)
        normalized_env = {
            key: value.replace(root, "<ROOT>") for key, value in env.items()
        }
        return {
            "name": name,
            "argv": argv,
            "env": normalized_env,
            "files": input_files,
            "files_after": after,
            "stdout": normalize_stdout(proc.stdout, root),
            "stderr": normalize_text(proc.stderr, root),
            "exit": proc.returncode,
        }
    finally:
        shutil.rmtree(root, True)


def main():
    if not SCRIPT.is_file():
        raise SystemExit("capture: %s does not exist" % SCRIPT)
    cases = []

    def one(name, argv, files=None, env=None):
        cases.append(run_case(SCRIPT, name, argv, files=files, env_extra=env))

    S = ["--session", "s1"]
    LEDGER = "home/.claude/state/open-items/s1.json"
    TASK_OK = "home/vault-a/25 Tasks/Ship the ledger.md"
    TASK_NEW = "home/vault-a/25 Tasks/New title.md"
    CONF = "fake-attention.conf"

    # ---- session / empty renders
    one("no-session-id", ["list"])
    one("list-empty", S + ["list"])
    one("list-empty-env-session", ["list"], env={"CLAUDE_CODE_SESSION_ID": "s1"})
    one("list-empty-legacy-session-env", ["list"], env={"CLAUDE_SESSION_ID": "s2"})

    # ---- add
    one("add-asked-of-me-resolvable",
        S + ["add", "--kind", "asked-of-me", "--text", "Ship the ledger",
             "--task", "Ship the ledger"],
        files={TASK_OK: task_file("Ship the ledger")})
    one("add-asked-of-me-unresolvable",
        S + ["add", "--kind", "asked-of-me", "--text", "missing", "--task", "Missing Task"],
        files={TASK_OK: task_file("Ship the ledger")})
    one("add-asked-of-me-not-checked",
        S + ["--tasks-dir", "<ROOT>/no-such-dir", "add", "--kind", "asked-of-me",
             "--text", "unchecked", "--task", "Missing Task"])
    one("add-asked-of-you-card-posted",
        S + ["add", "--kind", "asked-of-you", "--text", "Pick one",
             "--option", "Do A", "--option", "Do B", "--recommend", "Do A"],
        files={CONF: "post_stdout=ITEM_ID: card-1\n"},
        env={"WEZTERM_PANE": "7", "FAKE_ATTENTION_CONFIG": "<ROOT>/" + CONF,
             "FAKE_ATTENTION_LOG": "<ROOT>/attention.log"})
    one("add-asked-of-you-no-options",
        S + ["add", "--kind", "asked-of-you", "--text", "No options"])
    one("add-asked-of-you-post-failed",
        S + ["add", "--kind", "asked-of-you", "--text", "Pick one",
             "--option", "Do A", "--option", "Do B"],
        files={CONF: "post_exit=1\npost_stdout=\npost_stderr=boom\n"},
        env={"FAKE_ATTENTION_CONFIG": "<ROOT>/" + CONF})
    one("add-asked-of-you-held-in-pane-refused",
        S + ["add", "--kind", "asked-of-you", "--text", "Gate",
             "--held-in-pane", "7"])
    one("add-pushed-tick-summary-refused",
        S + ["add", "--kind", "pushed", "--text",
             "Manager-loop tick 9 (2026-10-05) summary"])
    one("add-pushed-tick-summary-bullet-refused",
        S + ["add", "--kind", "pushed", "--text",
             "- [ ] Manager-loop tick 9 (2026-10-05) summary"])
    one("add-asked-of-me-quoting-tick-accepted",
        S + ["add", "--kind", "asked-of-me", "--text",
             "Manager-loop tick 9 (2026-10-05) said X"])
    one("add-pushed-ordinal-accepted",
        S + ["add", "--kind", "pushed", "--text", "1) Fix the thing"])

    # ---- set
    one("set-task-success-replaced",
        S + ["set", "--id", "entry-one", "--task", "New title",
             "--resolves-on", "task file status: completed"],
        files={LEDGER: ledger([item(task="Old title")]),
               TASK_NEW: task_file("New title")})
    one("set-task-unresolvable-warning",
        S + ["set", "--id", "entry-one", "--task", "Missing"],
        files={LEDGER: ledger([item()]), TASK_OK: task_file("Ship the ledger")})
    one("set-closed-refused",
        S + ["set", "--id", "entry-one", "--task", "X"],
        files={LEDGER: ledger([item(state="closed", closed_evidence="done")])})
    one("set-asked-of-you-refused",
        S + ["set", "--id", "entry-one", "--task", "X"],
        files={LEDGER: ledger([item(kind="asked-of-you",
                                    resolves_on="the operator's explicit answer")])})
    one("set-empty-task-refused",
        S + ["set", "--id", "entry-one", "--task", "   "],
        files={LEDGER: ledger([item()])})
    one("set-empty-resolves-on-refused",
        S + ["set", "--id", "entry-one", "--task", "X", "--resolves-on", "  "],
        files={LEDGER: ledger([item()])})

    # ---- answer / note
    one("answer-asked-of-you-closes",
        S + ["answer", "--id", "entry-one", "--answer", "yes do it"],
        files={LEDGER: ledger([item(kind="asked-of-you",
                                    resolves_on="the operator's explicit answer")])})
    one("answer-asked-of-me-notes",
        S + ["answer", "--id", "entry-one", "--answer", "note text"],
        files={LEDGER: ledger([item()])})
    one("note-adds-note",
        S + ["note", "--id", "entry-one", "--text", "evidence"],
        files={LEDGER: ledger([item()])})

    # ---- withdraw
    one("withdraw-pushed",
        S + ["withdraw", "--id", "entry-one", "--reason", "operator said drop it"],
        files={LEDGER: ledger([item(kind="pushed", text="pushed it")])})
    one("withdraw-asked-of-you-refused",
        S + ["withdraw", "--id", "entry-one", "--reason", "no"],
        files={LEDGER: ledger([item(kind="asked-of-you")])})
    one("withdraw-closed-refused",
        S + ["withdraw", "--id", "entry-one", "--reason", "no"],
        files={LEDGER: ledger([item(state="closed", closed_evidence="prior")])})
    one("withdraw-blank-reason-refused",
        S + ["withdraw", "--id", "entry-one", "--reason", "   "],
        files={LEDGER: ledger([item()])})

    # ---- close
    one("close-with-evidence",
        S + ["close", "--id", "entry-one", "--evidence", "task reads status: completed"],
        files={LEDGER: ledger([item()])})
    one("close-empty-evidence-refused",
        S + ["close", "--id", "entry-one", "--evidence", ""],
        files={LEDGER: ledger([item()])})

    # ---- options
    one("options-too-few-refused",
        S + ["options", "--id", "entry-one", "--option", "only"],
        files={LEDGER: ledger([item(kind="asked-of-you")])})
    one("options-posted",
        S + ["options", "--id", "entry-one", "--option", "A", "--option", "B",
             "--recommend", "B"],
        files={LEDGER: ledger([item(kind="asked-of-you", card_options=[])]),
               CONF: "post_stdout=ITEM_ID: card-2\n"},
        env={"FAKE_ATTENTION_CONFIG": "<ROOT>/" + CONF,
             "FAKE_ATTENTION_LOG": "<ROOT>/attention.log"})
    one("options-post-failed",
        S + ["options", "--id", "entry-one", "--option", "A", "--option", "B"],
        files={LEDGER: ledger([item(kind="asked-of-you", card_options=[])]),
               CONF: "post_exit=1\npost_stdout=\npost_stderr=boom\n"},
        env={"FAKE_ATTENTION_CONFIG": "<ROOT>/" + CONF})
    one("options-non-asked-of-you-refused",
        S + ["options", "--id", "entry-one", "--option", "A", "--option", "B"],
        files={LEDGER: ledger([item(kind="pushed")])})

    # ---- card-answer
    one("card-answer-closes",
        S + ["card-answer", "--item-id", "card-9", "--text", "Option A"],
        files={LEDGER: ledger([item(kind="asked-of-you", card_item_id="card-9")])})
    one("card-answer-no-match-refused",
        S + ["card-answer", "--item-id", "card-9", "--text", "Option A"],
        files={LEDGER: ledger([item(kind="asked-of-you")])})
    one("card-answer-multiple-refused",
        S + ["card-answer", "--item-id", "card-9", "--text", "Option A"],
        files={LEDGER: ledger([
            item(id="entry-b", kind="asked-of-you", card_item_id="card-9"),
            item(id="entry-a", kind="asked-of-you", card_item_id="card-9"),
        ])})
    one("card-answer-already-closed-refused",
        S + ["card-answer", "--item-id", "card-9", "--text", "Option A"],
        files={LEDGER: ledger([item(kind="asked-of-you", state="closed",
                                    card_item_id="card-9",
                                    closed_evidence="prior")])})

    # ---- card-sync
    sync_items = [
        item(id="entry-open-answered", kind="asked-of-you", card_item_id="card-1",
             card_options=["A", "B"]),
        item(id="entry-open-notanswered", kind="asked-of-you", card_item_id="card-2",
             card_options=["A", "B"]),
        item(id="entry-open-open", kind="asked-of-you", card_item_id="card-3",
             card_options=["A", "B"]),
        item(id="entry-open-failed", kind="asked-of-you", card_item_id="card-4",
             card_options=["A", "B"]),
        item(id="entry-needs-options", kind="asked-of-you", card_options=[]),
        item(id="entry-no-id-with-options", kind="asked-of-you", card_options=["A", "B"]),
        item(id="entry-closed", kind="asked-of-you", state="closed",
             card_item_id="card-6"),
    ]
    one("card-sync-mixed",
        S + ["card-sync"],
        files={
            LEDGER: ledger(sync_items),
            CONF: (
                "poll_stdout_card-1=ANSWERED: Yes\n"
                "poll_stdout_card-2=NOT_OPERATOR_ANSWERED: nope\n"
                "poll_stdout_card-3=OPEN\n"
                "poll_exit_card-4=1\n"
                "poll_stdout_card-4=garbage\n"
                "post_stdout=ITEM_ID: card-5\n"
            ),
        },
        env={"FAKE_ATTENTION_CONFIG": "<ROOT>/" + CONF,
             "FAKE_ATTENTION_LOG": "<ROOT>/attention.log"})
    one("card-sync-empty", S + ["card-sync"])

    # ---- list
    list_items = [
        item(id="entry-ok", text="do the thing", task="Ship the ledger",
             held_in_pane="5", note="some note"),
        item(id="entry-unres", text="missing thing", task="Missing Task"),
        item(id="entry-none", kind="pushed", text="no task thing", task=None),
        item(id="entry-asked", kind="asked-of-you", text="a question",
             task="Missing Task", resolves_on="the operator's explicit answer"),
        item(id="entry-closed", text="old thing", state="closed",
             closed_evidence="done", task="Missing Task"),
    ]
    one("list-text-markers-and-details", S + ["list"],
        files={LEDGER: ledger(list_items),
               TASK_OK: task_file("Ship the ledger")})
    one("list-json-default", S + ["list", "--format", "json"],
        files={LEDGER: ledger(list_items),
               TASK_OK: task_file("Ship the ledger")})
    one("list-state-all", S + ["list", "--state", "all"],
        files={LEDGER: ledger(list_items), TASK_OK: task_file("Ship the ledger")})
    one("list-state-all-include-closed",
        S + ["list", "--state", "all", "--include-closed"],
        files={LEDGER: ledger(list_items), TASK_OK: task_file("Ship the ledger")})
    one("list-state-closed", S + ["list", "--state", "closed"],
        files={LEDGER: ledger(list_items)})
    one("list-unknown-task-dirs",
        S + ["--tasks-dir", "<ROOT>/dead", "list"],
        files={LEDGER: ledger([item(task="Ship the ledger")])})
    one("list-forked-warnings", S + ["list"],
        files={
            LEDGER: ledger([item(id="entry-shared")],
                           origin_session_id="deadbeef-1111"),
            "home/.claude/state/open-items/s2.json":
                ledger([item(id="entry-shared")], session_id="s2"),
        })

    # ---- classify
    classify_items = [
        item(id="entry-live", kind="asked-of-you", origin_pane="1",
             origin_session="s1"),
        item(id="entry-gone", kind="asked-of-you", origin_pane="2",
             origin_session="s1"),
        item(id="entry-legacy", kind="asked-of-you"),
        item(id="entry-closed", kind="asked-of-you", state="closed",
             origin_pane="1"),
    ]
    one("classify-text", S + ["classify"],
        files={LEDGER: ledger(classify_items)},
        env={"FIXTURE_PANES": '[{"pane_id":1},{"pane_id":"3"}]'})
    one("classify-json", S + ["classify", "--format", "json"],
        files={LEDGER: ledger(classify_items)},
        env={"FIXTURE_PANES": '[{"pane_id":1},{"pane_id":"3"}]'})
    one("classify-panes-unreadable", S + ["classify"],
        files={LEDGER: ledger(classify_items)},
        env={"FIXTURE_PANES": "FAIL"})
    one("classify-json-panes-unreadable", S + ["classify", "--format", "json"],
        files={LEDGER: ledger(classify_items)},
        env={"FIXTURE_PANES": "FAIL"})
    one("classify-empty", S + ["classify"])

    # ---- migrate on read
    legacy_items = [
        item(id="legacy-asked-you", kind="asked-of-you", state="answered",
             answer="yes", answered_at="2026-11-01T10:00:00Z"),
        item(id="legacy-asked-me", kind="asked-of-me", state="answered",
             answer="did it", answered_at="2026-11-01T10:00:00Z"),
        item(id="legacy-asked-me-narrow", kind="asked-of-me", state="open",
             answer=None, answered_at="2026-11-01T10:00:00Z"),
    ]
    legacy_json = json.dumps({
        "session_id": "s1",
        "updated_at": "2026-11-01T10:00:00Z",
        "items": [
            {k: v for k, v in it.items() if k in (
                "id", "kind", "state", "answer", "answered_at")}
            for it in legacy_items
        ],
        "origin_session_id": "s1",
    }, indent=2) + "\n"
    one("migrate-heal-on-read",
        S + ["list", "--state", "all", "--include-closed", "--format", "json"],
        files={LEDGER: legacy_json})

    # ---- find refusals
    one("find-empty-id-refused",
        S + ["note", "--id", "", "--text", "x"],
        files={LEDGER: ledger([item()])})
    one("find-unknown-id-refused",
        S + ["note", "--id", "zzz", "--text", "x"],
        files={LEDGER: ledger([item()])})

    # ---- argparse usage errors (exit 2)
    one("usage-missing-subcommand", [])
    one("usage-unknown-subcommand", ["bogus"])
    one("usage-add-invalid-choice",
        S + ["add", "--kind", "bogus", "--text", "x"])
    one("usage-add-missing-required", S + ["add", "--kind", "asked-of-me"])
    one("usage-unknown-flag", S + ["list", "--bogus"])
    one("usage-options-missing-option", S + ["options", "--id", "x"])
    one("usage-list-bad-state", S + ["list", "--state", "zzz"])
    one("usage-card-answer-missing", S + ["card-answer"])

    payload = {
        "source_revision": SOURCE_REVISION,
        "script": "scripts/" + "open-items" + ".py",
        "note": "Oracle captured from the Python before deletion. Never regenerate from the Go.",
        "setup_files": SETUP_FILES,
        "cases": cases,
    }
    OUT.parent.mkdir(parents=True, exist_ok=True)
    with open(OUT, "w", encoding="utf-8") as handle:
        json.dump(payload, handle, separators=(",", ":"), sort_keys=True)
        handle.write("\n")
    print("wrote %s (%d cases)" % (OUT, len(cases)))
    return 0


if __name__ == "__main__":
    sys.exit(main())
