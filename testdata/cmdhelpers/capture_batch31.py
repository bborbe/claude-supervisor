#!/usr/bin/env python3
"""Capture the parity fixture for `progress-window` from the PYTHON, before deletion.

Each case builds a temp world (git vault + code repo, transcript, registry, optional
coverage/stub wrapper), runs `scripts/progress-window.py`, and records the world
description plus stdout, stderr and exit code. The Go parity test rebuilds the world
from the description and replays the command.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch31.py

Writes testdata/cmdhelpers/progress_window.json. Never regenerated from the Go.
"""
import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "progress-window.py"
OUT = REPO / "testdata" / "cmdhelpers" / "progress_window.json"

SID = "11111111-2222-3333-4444-555555555555"
SESSION_START = "2026-10-18T10:00:00Z"
SINCE = "2026-10-18T11:45:00Z"
UNTIL = "2026-10-18T12:00:00Z"


def anchor_text(sc=("[ ] SC1: first criterion", "[ ] SC2: second criterion"),
                dod=("[ ] make precommit green",), progress=(), out_of_scope=(),
                tasks=("- [ ] do the work",)):
    return "\n".join([
        "---", "goals:", "    - '[[The Goal]]'", "---", "Tags: [[Task]]", "", "---", "",
        "Summary line.", "", "# Success Criteria", "",
        *["- " + line for line in sc], "", "# Definition of Done", "",
        *["- " + line for line in dod], "", "# Tasks", "", *tasks, "",
        "# Out of Scope", "", *["- " + line for line in out_of_scope], "",
        "# Progress", "", *progress, "",
    ])


def iso_at(minutes):
    import datetime
    base = datetime.datetime(2026, 10, 18, 11, 45, tzinfo=datetime.timezone.utc)
    return (base + datetime.timedelta(minutes=minutes)).strftime("%Y-%m-%dT%H:%M:%SZ")


class World:
    def __init__(self):
        self._tmp = tempfile.TemporaryDirectory()
        self.root = pathlib.Path(self._tmp.name)
        self.repos = {}
        self.transcript = []
        self.registry = None
        self.coverage = None
        self.stub = ""
        self.tick_sha = ""
        self.argv = []
        self.env = {}
        self._n = 0
        for d in ("projects/proj", "sessions", "state", "vault/25 Tasks", "vault/24 Goals"):
            (self.root / d).mkdir(parents=True, exist_ok=True)
        self.files = {}
        self.files["vault/24 Goals/The Goal.md"] = "# Tasks\n\n- [ ] [[T]] — closes SC2: worker tier\n"
        self.files["vault/25 Tasks/T.md"] = anchor_text()
        self.repos["vault"] = []
        self.repos["code"] = []

    def commit(self, repo, message, when, files):
        entry = {"message": message, "when": when, "files": files}
        self.repos.setdefault(repo, []).append(entry)

    def record(self, obj):
        self.transcript.append(obj)

    def call(self, name, data, when, result="ok", took=5, pending=False):
        self._n += 1
        ident = "toolu_%04d" % self._n
        self.record({"type": "assistant", "timestamp": when, "message": {
            "role": "assistant", "content": [{"type": "tool_use", "id": ident, "name": name, "input": data}]}})
        self.record({"type": "api-request-blob", "timestamp": when, "message": {
            "content": [{"type": "tool_use", "id": ident + "x", "name": name, "input": data}]}})
        if not pending:
            import datetime
            base = datetime.datetime.strptime(when, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
            done = (base + datetime.timedelta(seconds=took)).strftime("%Y-%m-%dT%H:%M:%SZ")
            self.record({"type": "user", "timestamp": done, "message": {
                "role": "user", "content": [{"type": "tool_result", "tool_use_id": ident, "content": result}]}})

    def bash(self, command, when, result="ok", **kw):
        self.call("Bash", {"command": command}, when, result, **kw)

    def registered(self, started_ms, status="busy"):
        self.registry = {"pid": 4242, "sessionId": SID, "cwd": "<ROOT>/vault",
                         "status": status, "startedAt": started_ms, "statusUpdatedAt": started_ms}

    def coverage_text(self, sc1="none", sc2="none"):
        return "\n".join([
            "SC1: first criterion | do the work | %s | —" % sc1,
            "SC2: second criterion | do the work | %s | —" % sc2,
            "make precommit green | none | none | create",
            "Coverage: 3 boxes · driving: 2 driven · 1 none · evidence: ...",
        ]) + "\n"

    def materialise(self):
        root = self.root
        for rel, content in self.files.items():
            path = root / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content, encoding="utf-8")
        for repo, commits in self.repos.items():
            if not commits:
                continue
            rpath = root / repo
            rpath.mkdir(parents=True, exist_ok=True)
            self._git(rpath, "init", "-q", "-b", "master")
            for commit in commits:
                for rel, content in commit["files"].items():
                    path = rpath / rel
                    path.parent.mkdir(parents=True, exist_ok=True)
                    path.write_text(content, encoding="utf-8")
                    self._git(rpath, "add", "--", rel)
                self._git(rpath, "commit", "-q", "--allow-empty", "-m", commit["message"], when=commit["when"])
                if repo == "vault":
                    self.tick_sha = self._git(rpath, "rev-parse", "HEAD")
        replace = lambda text: text.replace("<ROOT>", str(root)).replace("<TICK_SHA>", self.tick_sha)
        if self.transcript:
            (root / "projects" / "proj" / (SID + ".jsonl")).write_text(
                "\n".join(replace(json.dumps(r)) for r in self.transcript) + "\n", encoding="utf-8")
        if self.registry is not None:
            (root / "sessions" / "4242.json").write_text(replace(json.dumps(self.registry)), encoding="utf-8")
        if self.coverage is not None:
            (root / "coverage.txt").write_text(self.coverage, encoding="utf-8")
        if self.stub:
            cli = root / "claude-wrapper"
            cli.write_text("#!/bin/sh\n" + self.stub, encoding="utf-8")
            cli.chmod(0o755)

    @staticmethod
    def _git(repo, *args, when=None):
        env = dict(os.environ, GIT_CONFIG_GLOBAL=os.devnull, GIT_CONFIG_NOSYSTEM="1")
        if when is not None:
            import datetime
            base = datetime.datetime.strptime(when, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
            stamp = base.strftime("%Y-%m-%d %H:%M:%S +0000")
            env.update(GIT_AUTHOR_DATE=stamp, GIT_COMMITTER_DATE=stamp)
        proc = subprocess.run(["git", "-c", "user.name=t", "-c", "user.email=t@t", "-c", "commit.gpgsign=false", *args],
                              cwd=repo, env=env, capture_output=True, text=True, check=True)
        return proc.stdout.strip()

    def env_map(self):
        env = {
            "SUPERVISOR_PROJECTS_DIR": "<ROOT>/projects",
            "SUPERVISOR_SESSIONS_DIR": "<ROOT>/sessions",
            "SUPERVISOR_STATE_DIR": "<ROOT>/state",
            "OBSIDIAN_ROOT": "<ROOT>",
        }
        if self.stub:
            env["CLAUDE_WRAPPER_BIN"] = "<ROOT>/claude-wrapper"
        return env

    def run(self):
        self.materialise()
        env = dict(os.environ)
        for key in ("SUPERVISOR_PROJECTS_DIR", "SUPERVISOR_SESSIONS_DIR", "SUPERVISOR_STATE_DIR",
                    "OBSIDIAN_ROOT", "CLAUDE_WRAPPER_BIN"):
            env.pop(key, None)
        for key, value in self.env_map().items():
            env[key] = value.replace("<ROOT>", str(self.root))
        argv = [a.replace("<ROOT>", str(self.root)).replace("<TICK_SHA>", self.tick_sha) for a in self.argv]
        proc = subprocess.run([sys.executable, str(SCRIPT)] + argv, capture_output=True, text=True,
                              check=False, cwd=str(REPO), env=env)
        return proc


def make_case(name, build, held_out=False):
    w = World()
    try:
        build(w)
        w.argv = [a.replace("<ROOT>", "<ROOT>") for a in w.argv]
        proc = w.run()
        root_texts = sorted({str(w.root), os.path.realpath(str(w.root))}, key=len, reverse=True)
        out = proc.stdout
        err = proc.stderr
        for root_text in root_texts:
            out = out.replace(root_text, "<ROOT>")
            err = err.replace(root_text, "<ROOT>")
        return {
            "name": name, "held_out": held_out, "argv": w.argv, "env": w.env_map(),
            "stub": w.stub, "repos": w.repos,
            "transcript": w.transcript or None, "registry": w.registry,
            "coverage": w.coverage,
            "stdout": out, "stderr": err, "exit": proc.returncode,
        }
    finally:
        w._tmp.cleanup()


def base_argv(w, extra=(), since=SINCE, until=UNTIL, now=UNTIL, json_flag=True):
    argv = ["--session", SID, "--anchor", "<ROOT>/vault/25 Tasks/T.md"]
    if json_flag:
        argv.append("--json")
    argv += ["--now", now]
    if since:
        argv += ["--since", since]
    if until:
        argv += ["--until", until]
    return argv + list(extra)


def start(w, started_ms=1792317600000):
    w.record({"type": "user", "timestamp": SESSION_START, "message": {"role": "user", "content": "start"}})
    w.registered(started_ms)
    w.commit("vault", "initial", "2026-10-18T10:05:00Z",
             {"25 Tasks/T.md": anchor_text(), "24 Goals/The Goal.md": "# Tasks\n\n- [ ] [[T]] — closes SC2: worker tier\n"})


def main():
    cases = []

    def one(name, build, held_out=False):
        cases.append(make_case(name, build, held_out))

    def tick_measured(w):
        start(w)
        w.commit("vault", "tick", "2026-10-18T11:50:00Z",
                 {"25 Tasks/T.md": anchor_text(sc=("[x] SC1: first criterion", "[ ] SC2: second criterion"))})
        w.coverage = w.coverage_text(sc1="measured(progress 2026-10-18)")
        w.argv = base_argv(w, ["--coverage", "<ROOT>/coverage.txt"])
    one("a measured tick is grade A and progressing", tick_measured)

    def tick_unrated(w):
        start(w)
        w.commit("vault", "tick", "2026-10-18T11:50:00Z",
                 {"25 Tasks/T.md": anchor_text(sc=("[x] SC1: first criterion", "[ ] SC2: second criterion"))})
        w.argv = base_argv(w)
    one("a tick without coverage is grade B rating unavailable", tick_unrated)

    def tick_asserted(w):
        start(w)
        w.bash("true", "2026-10-18T11:46:00Z")
        w.commit("vault", "tick", "2026-10-18T11:50:00Z",
                 {"25 Tasks/T.md": anchor_text(sc=("[x] SC1: first criterion", "[ ] SC2: second criterion"))})
        w.coverage = w.coverage_text(sc1="asserted")
        w.argv = base_argv(w, ["--coverage", "<ROOT>/coverage.txt"])
    one("an asserted tick is grade C and not moved", tick_asserted)

    def drift(w):
        start(w)
        w.files["vault/25 Tasks/T.md"] = anchor_text(out_of_scope=("- `src/legacy/` — not this task",))
        w.commit("vault", "scope", "2026-10-18T11:00:00Z", {"25 Tasks/T.md": w.files["vault/25 Tasks/T.md"]})
        w.call("Write", {"file_path": "<ROOT>/code/src/legacy/old.py", "content": "x\n"}, "2026-10-18T11:49:30Z")
        w.commit("code", "legacy work", "2026-10-18T11:50:00Z", {"src/legacy/old.py": "def old():\n    pass\n"})
        w.argv = base_argv(w)
    one("movement under a ruled out path is drift", drift)

    def busy_loop(w):
        start(w)
        for minute in (46, 47, 48):
            w.bash("gh pr checks 412", "2026-10-18T11:%02d:00Z" % minute, result="pending")
        w.argv = base_argv(w)
    one("three identical polls and no write is a loop", busy_loop)

    def read_loop(w):
        start(w)
        for i in range(10):
            w.call("Read", {"file_path": "/x/%d.md" % i}, "2026-10-18T11:%02d:00Z" % (46 + i))
        w.argv = base_argv(w)
    one("ten reads and no write is a read loop", read_loop)

    def oscillate(w):
        start(w)
        path = "<ROOT>/scratch.txt"
        w.call("Edit", {"file_path": path, "old_string": "a", "new_string": "b"}, "2026-10-18T11:46:00Z")
        w.call("Edit", {"file_path": path, "old_string": "b", "new_string": "a"}, "2026-10-18T11:47:00Z")
        w.argv = base_argv(w)
    one("an edit reverted is oscillate", oscillate)

    def blocked_prod(w):
        start(w)
        w.files["vault/25 Tasks/T.md"] = anchor_text(
            tasks=("- [ ] ⚠️ production-touching — `launchctl kickstart -k gui/$UID/x`",))
        w.commit("vault", "prod gate", "2026-10-18T11:00:00Z", {"25 Tasks/T.md": w.files["vault/25 Tasks/T.md"]})
        w.argv = base_argv(w)
    one("an open production touching task line is blocked operator", blocked_prod)

    def blocked_pick(w):
        start(w)
        w.files["vault/25 Tasks/T.md"] = anchor_text(
            progress=("- 2026-10-18: awaiting pick — 1. ship it 2. leave it",))
        w.commit("vault", "pick", "2026-10-18T11:00:00Z", {"25 Tasks/T.md": w.files["vault/25 Tasks/T.md"]})
        w.argv = base_argv(w)
    one("a pick in the last progress line is blocked operator", blocked_pick)

    def waiting_ok(w):
        start(w)
        w.stub = 'if [ "$2" = "--latest-clock" ]; then echo 1792325400; exit 0; fi\n' \
                 'if [ "$2" = "--check" ]; then echo \'{"verdict":"declared","ts":1792324500,"mechanism":"external","ends":"CI run 42 finishes (GitHub Actions)"}\'; exit 0; fi\nexit 1\n'
        w.bash("true", "2026-10-18T11:46:00Z")
        w.argv = base_argv(w)
    one("a declared wait is waiting ok", waiting_ok)

    def waiting_stale(w):
        start(w)
        w.stub = 'if [ "$2" = "--latest-clock" ]; then echo 1792325400; exit 0; fi\n' \
                 'if [ "$2" = "--check" ]; then echo \'{"verdict":"expired","ts":1792324500,"mechanism":"external","ends":"CI finishes (no date named)"}\'; exit 0; fi\nexit 1\n'
        w.bash("true", "2026-10-18T11:46:00Z")
        w.argv = base_argv(w)
    one("an expired wait is waiting stale", waiting_stale)

    def idle(w):
        start(w)
        w.argv = base_argv(w)
    one("a session with no calls in the window is idle", idle)

    def orienting(w):
        start(w, started_ms=1792324560000)
        w.argv = base_argv(w)
    one("a session started within the orientation window is orienting", orienting)

    def done_candidate(w):
        start(w)
        w.commit("vault", "done", "2026-10-18T11:50:00Z",
                 {"25 Tasks/T.md": anchor_text(sc=("[x] SC1: first criterion", "[x] SC2: second criterion"),
                                                     dod=("[x] make precommit green",))})
        w.argv = base_argv(w)
    one("all boxes checked is done candidate", done_candidate)

    def tool_running(w):
        start(w)
        w.bash("sleep 60", "2026-10-18T11:59:30Z", pending=True)
        w.argv = base_argv(w)
    one("a pending call in flight is tool running", tool_running)

    def claim_backed(w):
        start(w)
        w.commit("vault", "tick", "2026-10-18T11:50:00Z",
                 {"25 Tasks/T.md": anchor_text(sc=("[x] SC1: first criterion", "[ ] SC2: second criterion"))})
        w.coverage = w.coverage_text(sc1="measured(progress 2026-10-18)")
        w.argv = base_argv(w, ["--coverage", "<ROOT>/coverage.txt",
                               "--claim", '{"box":"SC1","kind":"tick","ref":"<TICK_SHA>"}'])
    one("a claim backed by a grade A tick is backed", claim_backed)

    def claim_asserted(w):
        start(w)
        w.commit("vault", "tick", "2026-10-18T11:50:00Z",
                 {"25 Tasks/T.md": anchor_text(sc=("[x] SC1: first criterion", "[ ] SC2: second criterion"))})
        w.argv = base_argv(w, ["--claim", '{"box":"SC1","kind":"test","ref":"abc1234"}'])
    one("an asserted claim kind is rejected asserted", claim_asserted)

    def claim_predates(w):
        start(w)
        w.bash("true", "2026-10-18T11:46:00Z")
        w.files["vault/25 Tasks/T.md"] = anchor_text(progress=("- 2026-10-18: did the thing",))
        w.commit("vault", "progress", "2026-10-18T11:50:00Z", {"25 Tasks/T.md": w.files["vault/25 Tasks/T.md"]})
        w.argv = base_argv(w, ["--claim", '{"box":"SC1","kind":"progress-entry","ref":"did the thing"}'])
    one("a progress entry claim already in the start progress predates the window", claim_predates, held_out=True)

    def unknown_session(w):
        start(w)
        w.argv = ["--session", "99999999-2222-3333-4444-555555555555", "--anchor", "<ROOT>/vault/25 Tasks/T.md",
                  "--json", "--now", UNTIL, "--since", SINCE, "--until", UNTIL]
    one("an unknown session is unknown exit 2", unknown_session)

    def unknown_anchor(w):
        start(w)
        w.argv = ["--session", SID, "--anchor", "<ROOT>/vault/25 Tasks/Missing.md",
                  "--json", "--now", UNTIL, "--since", SINCE, "--until", UNTIL]
    one("a missing anchor is unknown exit 2", unknown_anchor)

    def window_empty(w):
        start(w)
        w.argv = base_argv(w, since=UNTIL, until=UNTIL)
    one("an empty window is unknown exit 2", window_empty)

    def render_text(w):
        start(w)
        w.commit("vault", "tick", "2026-10-18T11:50:00Z",
                 {"25 Tasks/T.md": anchor_text(sc=("[x] SC1: first criterion", "[ ] SC2: second criterion"))})
        w.argv = base_argv(w, json_flag=False)
    one("the text render is printed without --json", render_text)

    def missing_session(w):
        w.argv = ["--anchor", "<ROOT>/vault/25 Tasks/T.md"]
    one("missing --session is refused", missing_session)

    def unknown_flag(w):
        start(w)
        w.argv = base_argv(w) + ["--wat"]
    one("an unknown flag is refused", unknown_flag)

    lines = ",\n".join(json.dumps(one, ensure_ascii=False) for one in cases)
    OUT.write_text("[\n" + lines + "\n]\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
