#!/usr/bin/env python3
"""Capture the owner CLI parity fixture from the Python.

Run from the repo root, with `scripts/owner.py` still present at the pinned
revision `bda4163ae`:

    python3 pkg/owner/testdata/capture_cli.py \
        > pkg/owner/testdata/cli_golden.jsonl

One JSON object per line: `name` the case, the inputs (`page_texts`,
`sessions`, `loops`, `argv`), and `want` the exit code, stdout and stderr.
The probes (`session_verdict`, `loop_state`) are stubbed in-process the way the
Python test suite does. `argv` placeholders: `<VAULT>` is the temp vault root,
`<TMP>` the temp parent directory.
"""
import importlib.util
import io
import json
import os
import tempfile
from contextlib import redirect_stderr, redirect_stdout

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "owner.py")

spec = importlib.util.spec_from_file_location("owner", SCRIPT)
o = importlib.util.module_from_spec(spec)
spec.loader.exec_module(o)


def emit(row):
    print(json.dumps(row, ensure_ascii=False, sort_keys=True))


def run_case(name, argv, page_texts=None, sessions=None, loops=None):
    tmp = tempfile.mkdtemp()
    vault = os.path.join(tmp, "vault")
    os.makedirs(vault, exist_ok=True)
    for rel, text in (page_texts or {}).items():
        path = os.path.join(vault, rel)
        os.makedirs(os.path.dirname(path), exist_ok=True)
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)
    sessions = sessions or {}
    loops = loops or {}
    saved = (o.session_verdict, o.loop_state, o.MANAGER_DIR, o._VAULT_ROOTS)
    o.session_verdict = lambda sid: sessions.get(sid, "ABSENT")
    o.loop_state = lambda subject, branch="goal", vault="": loops.get(
        (subject, branch), ("UNARMED", ""))
    o.MANAGER_DIR = os.path.join(tmp, "worker-manager")
    os.makedirs(o.MANAGER_DIR, exist_ok=True)
    o._VAULT_ROOTS = {}
    real_argv = [a.replace("<VAULT>", vault).replace("<TMP>", tmp) for a in argv]
    out = io.StringIO()
    err = io.StringIO()
    code = None
    try:
        with redirect_stdout(out), redirect_stderr(err):
            code = o.main(real_argv)
    except SystemExit as exc:
        code = exc.code if isinstance(exc.code, int) else 1
    finally:
        o.session_verdict, o.loop_state, o.MANAGER_DIR, o._VAULT_ROOTS = saved
    stdout = out.getvalue().replace(vault, "<VAULT>").replace(tmp, "<TMP>")
    stderr = err.getvalue().replace(vault, "<VAULT>").replace(tmp, "<TMP>")
    emit({
        "fn": "cli",
        "name": name,
        "argv": argv,
        "page_texts": page_texts or {},
        "sessions": sessions,
        "loops": {f"{k[0]}|{k[1]}": {"state": v[0], "detail": v[1]}
                  for k, v in loops.items()},
        "want": {"code": code, "stdout": stdout, "stderr": stderr},
    })


def page(front, body=""):
    return "---\n" + front + "---\n" + body


GOAL_OWNER = page("claude_session_id: caller-1\n")
GOAL_PREFIX = page("claude_session_id: 30fae0ae-1111-2222-3333-444455556666\n")
GOAL_OTHER = page("claude_session_id: someone-else\n")
GOAL_NO_SESSION = page("status: in_progress\n")
TOPIC_OWNER = page("claude_session_id: caller-1\n")
TASK_OWNER = page("claude_session_id: caller-1\n")

# The two live call lines (commands/defer.md:104, commands/stop.md:48) pass
# --session, --subject, --branch and --vault.
run_case("caller-owner", ["--session", "caller-1", "--subject", "A Goal",
                          "--branch", "goal", "--vault", "<VAULT>"],
         {"24 Goals/A Goal.md": GOAL_OWNER})
run_case("caller-prefix", ["--session", "30fae0ae", "--subject", "A Goal",
                           "--branch", "goal", "--vault", "<VAULT>"],
         {"24 Goals/A Goal.md": GOAL_PREFIX})
run_case("caller-other-session", ["--session", "caller-1", "--subject", "A Goal",
                                  "--branch", "goal", "--vault", "<VAULT>"],
         {"24 Goals/A Goal.md": GOAL_OTHER})
run_case("caller-no-session", ["--session", "caller-1", "--subject", "A Goal",
                               "--branch", "goal", "--vault", "<VAULT>"],
         {"24 Goals/A Goal.md": GOAL_NO_SESSION})
run_case("caller-missing-page", ["--session", "caller-1", "--subject", "A Goal",
                                 "--branch", "goal", "--vault", "<VAULT>"])
run_case("caller-topic-branch", ["--session", "caller-1", "--subject", "A Topic",
                                 "--branch", "topic", "--vault", "<VAULT>"],
         {"23 Topics/A Topic.md": TOPIC_OWNER})
run_case("caller-task-branch", ["--session", "caller-1", "--subject", "A Task",
                                "--branch", "task", "--vault", "<VAULT>"],
         {"25 Tasks/A Task.md": TASK_OWNER})
run_case("caller-empty-session", ["--session", "", "--subject", "A Goal",
                                  "--branch", "goal", "--vault", "<VAULT>"],
         {"24 Goals/A Goal.md": GOAL_OWNER})
run_case("caller-empty-vault", ["--session", "caller-1", "--subject", "A Goal",
                                "--branch", "goal", "--vault", "  "],
         {"24 Goals/A Goal.md": GOAL_OWNER})
run_case("cli-no-args", [])
run_case("subject-without-vault", ["--subject", "A Goal"])

# The --keeper verb test_owner.py exercises.
run_case("keeper-goal", ["--keeper", "--vault", "<VAULT>", "--goal", "A Goal"],
         {"24 Goals/A Goal.md": page("claude_session_id: gm-1\n")},
         sessions={"gm-1": "LIVE"},
         loops={("A Goal", "goal"): ("OK", "")})
run_case("keeper-topic", ["--keeper", "--vault", "<VAULT>", "--goal", "A Goal"],
         {"24 Goals/A Goal.md": page("claude_session_id: gm-gone\n"),
          "23 Topics/A Topic.md": page("claude_session_id: tm-1\n",
                                       "## Goals\n\n- [[A Goal]]\n")},
         sessions={"tm-1": "LIVE"},
         loops={("A Goal", "goal"): ("OK", ""), ("A Topic", "topic"): ("OK", "")})
run_case("keeper-fleet", ["--keeper", "--vault", "<VAULT>", "--goal", "A Goal"],
         {"24 Goals/A Goal.md": page("claude_session_id: gm-gone\n")},
         loops={("A Goal", "goal"): ("OK", "")})
run_case("keeper-cannot-tell", ["--keeper", "--vault", "<VAULT>", "--goal", "A Goal"],
         {"24 Goals/A Goal.md": page("claude_session_id: gm-gone\n"),
          "23 Topics/A Topic.md": page("claude_session_id: tm-1\n",
                                       "## Goals\n\n- [[A Goal]]\n")},
         sessions={"tm-1": "UNKNOWN"},
         loops={("A Goal", "goal"): ("OK", ""), ("A Topic", "topic"): ("OK", "")})
run_case("keeper-task-topic", ["--keeper", "--vault", "<VAULT>",
                               "--task-topic", "A Topic"],
         {"23 Topics/A Topic.md": page("claude_session_id: tm-1\n")},
         sessions={"tm-1": "LIVE"},
         loops={("A Topic", "topic"): ("OK", "")})
run_case("keeper-requires-vault", ["--keeper", "--goal", "A Goal"])
