#!/usr/bin/env python3
"""Capture the parity fixture for `session-scope` from the Python before the Go port.

Runs the real `scripts/session-scope.py` `main()` over throwaway vault fixtures. Only
the ownership probe is stubbed (`owner.of_session`), exactly as the Python suite does,
so no test reads this machine's live session state. `owner.declared_goals` delegates
to the real parser.

Run: python3 testdata/cmdhelpers/capture_batch32.py
Writes: testdata/cmdhelpers/session_scope.json
"""
import contextlib
import importlib.util
import io
import json
import os
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
ROOT = os.path.dirname(os.path.dirname(HERE))
SCRIPT = os.path.join(ROOT, "scripts", "session-scope.py")
OWNER = os.path.join(ROOT, "scripts", "owner.py")

spec = importlib.util.spec_from_file_location("session_scope", SCRIPT)
ss = importlib.util.module_from_spec(spec)
spec.loader.exec_module(ss)

owner_spec = importlib.util.spec_from_file_location("owner_real", OWNER)
real_owner = importlib.util.module_from_spec(owner_spec)
owner_spec.loader.exec_module(real_owner)


class Verdict:
    def __init__(self, verdict, reason):
        self.verdict, self.reason = verdict, reason
        self.session, self.loop, self.session_id, self.detail = "LIVE", "OK", "", ""

    def describe(self):
        return f"session {self.session}, loop {self.loop}"


class OwnerStub:
    NOT_OWNER = "not-owner"

    def __init__(self, verdict="owner", reason="live-armed"):
        self.verdict, self.reason = verdict, reason

    def of_session(self, sid, subject="", branch="goal"):
        return Verdict(self.verdict, self.reason)

    @staticmethod
    def declared_goals(text):
        return real_owner.declared_goals(text)


ME = "49b471f1-a8a6-48b0-b2b2-14b9cb2437e3"
OWN_TASK_SESSION = "aaaaaaaa-1111-4111-8111-111111111111"
FOREIGN_SESSION = "bbbbbbbb-2222-4222-8222-222222222222"
NO_GOAL_SESSION = "cccccccc-3333-4333-8333-333333333333"
METRICS_SESSION = "dddddddd-4444-4444-8444-444444444444"
SECOND_PAGE_SESSION = "eeeeeeee-5555-4555-8555-555555555555"
TOPIC_ME = "51515151-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
TOPIC_TASK_SESSION = "61616161-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
TOPIC_FOREIGN_SESSION = "71717171-cccc-4ccc-8ccc-cccccccccccc"
FLEET_ME = "81818181-dddd-4ddd-8ddd-dddddddddddd"
WORKER_ME = "91919191-eeee-4eee-8eee-eeeeeeeeeeee"
SELF_GOAL = "Managers Unblock Their Own Workers and Approve Routine Permissions Within Policy"
MEMBER_GOAL = "A Member Goal"
OTHER_GOAL = "Some Other Goal"


def page(front, body="\n# Impact\n\nstub\n"):
    return "---\n" + front + "page_type: task\n---\nTags: [[Task]]\n\n---\n" + body


def goal_page(front, links):
    body = "\n# Impact\n\nstub\n\n# Tasks\n\n" + "".join(
        f"- [ ] [[{link}]] (→ SC1)\n" for link in links
    ) + "\n# Progress\n\nnothing\n"
    return page(front, body)


def topic_page(front, goals):
    body = "\n# Impact\n\nstub\n\n## Goals\n\n" + "".join(
        f"- [[{g}]] — supports G1\n" for g in goals
    ) + "\n## Current Reading\n\nnothing\n"
    return page(front, body)


def base_files():
    return {
        "vault/24 Goals/" + SELF_GOAL + ".md": goal_page(
            f"claude_session_id: {ME}\n", ["Own Task"]
        ),
        "vault/25 Tasks/Own Task.md": page(f"claude_session_id: {OWN_TASK_SESSION}\n"),
        "vault/25 Tasks/Foreign Task.md": page(
            f"claude_session_id: {FOREIGN_SESSION}\ngoals:\n    - '[[{OTHER_GOAL}]]'\n"
        ),
        "vault/25 Tasks/No Goal Task.md": page(f"claude_session_id: {NO_GOAL_SESSION}\n"),
        "vault/25 Tasks/Metrics Task.md": page(
            "claude_session_id: 99999999-9999-4999-8999-999999999999\n"
            f"goals:\n    - '[[Third Goal]]'\nmetrics_sessions:\n    - session_id: {METRICS_SESSION}\n"
        ),
        "vault/25 Tasks/Unlisted.md": page(
            f"claude_session_id: 88888888-8888-4888-8888-888888888888\ngoals:\n    - '[[{SELF_GOAL}]]'\n"
        ),
    }


def topic_files():
    return {
        "vault/23 Topics/The Topic.md": topic_page(
            f"claude_session_id: {TOPIC_ME}\n", [MEMBER_GOAL]
        ),
        "vault/24 Goals/" + MEMBER_GOAL + ".md": goal_page(
            f"claude_session_id: 12121212-1212-4212-8212-121212121212\n", ["Member Task"]
        ),
        "vault/24 Goals/" + OTHER_GOAL + ".md": goal_page(
            "claude_session_id: 13131313-1313-4313-8313-131313131313\n", ["Other Task"]
        ),
        "vault/25 Tasks/Member Task.md": page(f"claude_session_id: {TOPIC_TASK_SESSION}\n"),
        "vault/25 Tasks/Other Task.md": page(
            f"claude_session_id: {TOPIC_FOREIGN_SESSION}\ngoals:\n    - '[[{OTHER_GOAL}]]'\n"
        ),
    }


def mixed_files():
    files = base_files()
    files["vault/24 Goals/" + SELF_GOAL + ".md"] = goal_page(
        "manager_session_id: 77777777-7777-4777-8777-777777777777\n"
        f"claude_session_id: {ME}\n",
        ["Own Task"],
    )
    return files


def double_stamp_files():
    files = base_files()
    files["vault/25 Tasks/Second Own.md"] = page(
        f"claude_session_id: {SECOND_PAGE_SESSION}\ngoals:\n    - '[[{SELF_GOAL}]]'\n"
    )
    files["vault/25 Tasks/Also Second.md"] = page(
        f"claude_session_id: {SECOND_PAGE_SESSION}\ngoals:\n    - '[[{SELF_GOAL}]]'\n"
    )
    return files


def worker_files():
    return {
        "vault/25 Tasks/My Task.md": page(
            f"claude_session_id: {WORKER_ME}\ngoals:\n    - '[[{MEMBER_GOAL}]]'\n"
        ),
        "vault/24 Goals/" + MEMBER_GOAL + ".md": goal_page(
            "claude_session_id: 12121212-1212-4212-8212-121212121212\n", ["My Task"]
        ),
    }


def fleet_files():
    files = base_files()
    files["wm/" + FLEET_ME + ".json"] = json.dumps(
        {"branch": "fleet", "resolved_at": "2026-12-17T10:00:00Z"}
    )
    return files


CASES = [
    ("a goal manager scopes to its tasks list", base_files(), "owner",
     ["--self", ME, "--vault", "<ROOT>/vault", "--json"], {}, False),
    ("a goal manager text render lists own and excluded sessions", base_files(), "owner",
     ["--self", ME, "--vault", "<ROOT>/vault", "--session", OWN_TASK_SESSION,
      "--session", FOREIGN_SESSION, "--session", NO_GOAL_SESSION], {}, False),
    ("a mixed goal page resolves claude_session_id first", mixed_files(), "owner",
     ["--self", ME, "--vault", "<ROOT>/vault", "--json"], {}, False),
    ("a task-stamped worker session resolves its own task", worker_files(), "owner",
     ["--self", WORKER_ME, "--vault", "<ROOT>/vault", "--json"], {}, False),
    ("the fleet manager scopes to every goal", fleet_files(), "owner",
     ["--self", FLEET_ME, "--vault", "<ROOT>/vault", "--json"],
     {"SUPERVISOR_WORKER_MANAGER_DIR": "<ROOT>/wm"}, False),
    ("a not-owner manager stamp is unresolved", base_files(), "not-owner",
     ["--self", ME, "--vault", "<ROOT>/vault", "--json"], {}, False),
    ("a session stamped on no page is unresolved", base_files(), "owner",
     ["--self", "00000000-0000-4000-8000-000000000000", "--vault", "<ROOT>/vault", "--json"], {}, False),
    ("an unreadable vault path is unresolved", base_files(), "owner",
     ["--self", ME, "--vault", "<ROOT>/missing", "--json"], {}, False),
    ("a session stamped on two pages is unattributed", double_stamp_files(), "owner",
     ["--self", ME, "--vault", "<ROOT>/vault", "--json", "--session", SECOND_PAGE_SESSION], {}, False),
    ("a topic manager scopes to its member goals", topic_files(), "owner",
     ["--self", TOPIC_ME, "--vault", "<ROOT>/vault", "--json",
      "--session", TOPIC_TASK_SESSION, "--session", TOPIC_FOREIGN_SESSION], {}, True),
    ("a goal and topic stamp prefers the goal branch", {
        **base_files(),
        "vault/23 Topics/The Topic.md": topic_page(f"claude_session_id: {ME}\n", [MEMBER_GOAL]),
    }, "owner", ["--self", ME, "--vault", "<ROOT>/vault", "--json"], {}, False),
    ("a metrics_sessions stamp is attributed", base_files(), "owner",
     ["--self", ME, "--vault", "<ROOT>/vault", "--session", METRICS_SESSION], {}, False),
    ("no vault-cli falls back to probing the vaults root", {
        **base_files(),
    }, "owner", ["--self", ME, "--json"],
     {"PATH": "/nonexistent", "SUPERVISOR_VAULTS_ROOT": "<ROOT>"}, False),
    ("an unlisted task declaring the goal stays in scope", base_files(), "owner",
     ["--self", ME, "--vault", "<ROOT>/vault", "--session",
      "88888888-8888-4888-8888-888888888888"], {}, False),
    ("missing --self is an argparse refusal", {}, "owner", [], {}, False),
]


def main():
    cases = []
    original_owner = ss._OWNER
    try:
        for index, (name, files, verdict, argv, env, held_out) in enumerate(CASES):
            root = tempfile.mkdtemp()
            for rel, content in files.items():
                path = os.path.join(root, rel)
                os.makedirs(os.path.dirname(path), exist_ok=True)
                with open(path, "w", encoding="utf-8") as handle:
                    handle.write(content.replace("<ROOT>", root))
            saved_env = {}
            for key in ("SUPERVISOR_WORKER_MANAGER_DIR", "WORKER_MANAGER_STATE_DIR",
                        "SUPERVISOR_VAULTS_ROOT", "PATH"):
                saved_env[key] = os.environ.get(key)
            if verdict == "not-owner":
                ss._OWNER = OwnerStub("not-owner", "session DEAD, loop NONE")
            else:
                ss._OWNER = OwnerStub()
            for key, value in env.items():
                os.environ[key] = value.replace("<ROOT>", root)
            argv_resolved = [a.replace("<ROOT>", root) for a in argv]
            saved_vaults_root, saved_argv0 = ss.VAULTS_ROOT, sys.argv[0]
            if "SUPERVISOR_VAULTS_ROOT" in env:
                ss.VAULTS_ROOT = env["SUPERVISOR_VAULTS_ROOT"].replace("<ROOT>", root)
            sys.argv[0] = "session-scope.py"
            stdout, stderr = io.StringIO(), io.StringIO()
            try:
                with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
                    try:
                        exit_code = ss.main(argv_resolved)
                    except SystemExit as exc:
                        exit_code = exc.code if isinstance(exc.code, int) else 2
            finally:
                ss.VAULTS_ROOT, sys.argv[0] = saved_vaults_root, saved_argv0
                for key, value in saved_env.items():
                    if value is None:
                        os.environ.pop(key, None)
                    else:
                        os.environ[key] = value
            record = {
                "name": name,
                "held_out": held_out,
                "index": index,
                "argv": argv,
                "env": env,
                "owner": verdict,
                "owner_reason": "session DEAD, loop NONE" if verdict == "not-owner" else "live-armed",
                "files": files,
                "exit": exit_code,
                "stdout": stdout.getvalue().replace(root, "<ROOT>"),
                "stderr": stderr.getvalue().replace(root, "<ROOT>"),
            }
            cases.append(record)
    finally:
        ss._OWNER = original_owner
    out = os.path.join(HERE, "session_scope.json")
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for i, record in enumerate(cases):
            line = json.dumps(record)
            handle.write(line + (",\n" if i < len(cases) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(cases)} cases -> {out}")


if __name__ == "__main__":
    main()
