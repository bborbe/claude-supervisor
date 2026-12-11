#!/usr/bin/env python3
"""Capture the parity fixture for `fleet-sessions.py`.

    python3 -I testdata/cmdhelpers/capture_fleet_sessions.py <scripts-dir> <out-dir>

The oracle is the Python, captured BEFORE any deletion. The Go test is asserted
against this file; it is never regenerated from the Go's own output.

`fleet-sessions.py` reads five ambient inputs, and a fixture that pins only the
transcripts would let the Go port drift on the other four:

  * the transcript root   — `SUPERVISOR_PROJECTS_DIR` (else `~/.claude/projects`)
  * the vault root        — `OBSIDIAN_DIR` (else `~/Documents/Obsidian`)
  * the spawn ledger      — `ATTENTION_STORE_URL`, HTTP, `/api/1.0/session-ledger`
  * `ps -axww -o args=`   — the live `claude` count and the `--resume` ids
  * `vault-cli config list` — which subdir of each vault holds tasks and goals

All five are pinned here rather than left to the host: the two roots point at a
tempdir, the ledger is served from a local HTTP server, and `ps` / `vault-cli`
are shell shims on a prepended PATH. `time.time()` is the sixth: the script
derives every `LAST-ACTIVE` age from it, so it is frozen by running the target
through a wrapper that patches `time.time` before `runpy` executes it. Without
that freeze the ages — and therefore the row bytes — change on every run.

The store URL carries the capture server's ephemeral port, so it is normalised
to `<STORE>` on both sides; the tempdir is normalised to `<DIR>`, the same
convention `capture.py` uses.

Recorded runs:
  * `bare`            — the argv `agents/fleet-sweep-reader.md` uses: no arguments
  * `retired_flags`   — `--all --minutes 5 --vault X`, which must be byte-identical
  * `no_projects`     — the `no ~/.claude/projects` early return
"""
import json
import os
import subprocess
import sys
import tempfile
import threading
from datetime import datetime, timezone
from http.server import BaseHTTPRequestHandler, HTTPServer

SOURCE_REVISION = "9f5e8ca74"
SCRIPT_NAME = "fleet-sessions.py"
LEDGER_PATH = "/api/1.0/session-ledger"

# 2026-12-11T13:00:00Z — the frozen clock every age is measured against.
FIXED_EPOCH = int(datetime(2026, 12, 11, 13, 0, 0, tzinfo=timezone.utc).timestamp())
TZ = "Europe/Berlin"

# Session ids: 8-4-4-4-12 hex, as UUID_RE.fullmatch requires.
SID_A = "aaaa1111-2222-3333-4444-555566667777"   # stamped, in ledger, 30s old
SID_B = "bbbb1111-2222-3333-4444-555566667777"   # in ledger, live via --resume, 10m old
SID_C = "cccc1111-2222-3333-4444-555566667777"   # in ledger, no mode, 2h old
SID_D = "dddd1111-2222-3333-4444-555566667777"   # NOT in ledger -> unknown, 1d old

PS_STDOUT = (
    "/usr/local/bin/claude --settings {} --model sonnet\n"
    "claude --model opus --resume %s\n"
    "/opt/homebrew/bin/python3 -m unittest\n" % SID_B
)

# Wire rows exactly as the endpoint serves them: a JSON array, whole row kept.
LEDGER_BODY = [
    {"session_id": SID_A, "mode": "headless", "parent_session": "ffff1111-2222-3333-4444-555566667777",
     "agent_id": "fleet-sweep-reader", "label": "sweep-reader", "spawned_at": "2026-12-11T10:00:00Z"},
    {"session_id": SID_B, "mode": "interactive", "parent_session": "ffff1111-2222-3333-4444-555566667777",
     "agent_id": "", "label": "", "spawned_at": "2026-12-10T23:30:00Z"},
    {"session_id": SID_C, "mode": "", "parent_session": "eeee1111-2222-3333-4444-555566667777",
     "agent_id": "orphan", "label": "orphan", "spawned_at": None},
]


def transcript(last_iso):
    """A two-line transcript whose last line carries the liveness timestamp."""
    first = {"type": "user", "timestamp": "2026-12-01T00:00:00.000Z", "message": {"content": "hi"}}
    last = {"type": "assistant", "timestamp": last_iso, "message": {"content": "done"}}
    return json.dumps(first) + "\n" + json.dumps(last) + "\n"


def serve_ledger():
    """Serve LEDGER_BODY at LEDGER_PATH on an ephemeral port; return (url, shutdown)."""
    body = json.dumps(LEDGER_BODY).encode()

    class Handler(BaseHTTPRequestHandler):
        def do_GET(self):
            if self.path != LEDGER_PATH:
                self.send_response(404)
                self.end_headers()
                return
            self.send_response(200)
            self.send_header("Content-Type", "application/json")
            self.send_header("Content-Length", str(len(body)))
            self.end_headers()
            self.wfile.write(body)

        def log_message(self, *_args):
            pass

    server = HTTPServer(("127.0.0.1", 0), Handler)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    return "http://127.0.0.1:%d" % server.server_port, server.shutdown


def write(path, body, mode=0o644):
    os.makedirs(os.path.dirname(path), exist_ok=True)
    with open(path, "w", encoding="utf-8") as handle:
        handle.write(body)
    os.chmod(path, mode)


def build_tree(workdir, store_url):
    """Materialise every input the script reads, and return the env it needs."""
    projects = os.path.join(workdir, "projects")
    # `OBSIDIAN_DIR` is the root that CONTAINS vaults, not a vault itself:
    # `_walk_task_stamps` iterates it and looks each child up in the vault-cli
    # config, so pointing it at one vault makes every child a vault-miss and the
    # work map empty (measured while capturing: all four rows rendered `—`).
    obsidian = os.path.join(workdir, "obsidian")
    vault = os.path.join(obsidian, "private-personal")
    bins = os.path.join(workdir, "bin")

    # Two project dirs: the vault one and a workspace one, so project_label's
    # two regex branches are both exercised.
    personal = os.path.join(projects, "-Users-bborbe-Documents-Obsidian-private-personal")
    trading = os.path.join(projects, "-Users-bborbe-Documents-workspaces-trading")
    write(os.path.join(personal, SID_A + ".jsonl"), transcript("2026-12-11T12:59:30.000Z"))
    write(os.path.join(personal, SID_C + ".jsonl"), transcript("2026-12-11T11:00:00.000Z"))
    write(os.path.join(personal, SID_D + ".jsonl"), transcript("2026-12-10T13:00:00.000Z"))
    # Not a session id -> skipped by the UUID_RE.fullmatch gate.
    write(os.path.join(personal, "notes.jsonl"), transcript("2026-12-11T12:00:00.000Z"))
    write(os.path.join(trading, SID_B + ".jsonl"), transcript("2026-12-11T12:50:00.000Z"))

    # Two stamped tasks on SID_A: the roster takes the alphabetically-first.
    write(os.path.join(vault, "25 Tasks", "Beta Task.md"),
          "---\nstatus: next\nclaude_session_id: %s\n---\n\nbody\n" % SID_A)
    write(os.path.join(vault, "25 Tasks", "Alpha Task.md"),
          "---\nstatus: in_progress\nphase: execution\nclaude_session_id: %s\n---\n\n- [ ] box\n" % SID_A)
    # Unstamped: contributes no title.
    write(os.path.join(vault, "25 Tasks", "Unstamped.md"), "---\nstatus: next\n---\n\nbody\n")

    vault_config = [{"path": vault, "tasks_dir": "25 Tasks", "goals_dir": "24 Goals"}]
    write(os.path.join(bins, "vault-cli"),
          "#!/bin/sh\ncat <<'EOF'\n%s\nEOF\n" % json.dumps(vault_config), 0o755)
    write(os.path.join(bins, "ps"),
          "#!/bin/sh\ncat <<'EOF'\n%sEOF\n" % PS_STDOUT, 0o755)

    # The clock wrapper: patch time.time, then execute the target as __main__ so
    # its `if __name__ == "__main__"` block runs exactly as a direct invocation.
    write(os.path.join(workdir, "fixed_clock.py"), (
        "import runpy, sys, time\n"
        "script, fixed = sys.argv[1], float(sys.argv[2])\n"
        "sys.argv = [script] + sys.argv[3:]\n"
        "time.time = lambda: fixed\n"
        "runpy.run_path(script, run_name='__main__')\n"
    ))

    env = dict(os.environ)
    env["SUPERVISOR_PROJECTS_DIR"] = projects
    env["OBSIDIAN_DIR"] = obsidian
    env["ATTENTION_STORE_URL"] = store_url
    env["TZ"] = TZ
    env["PATH"] = bins + os.pathsep + env.get("PATH", "")
    # A retired override must change nothing; set it to a path that would.
    env["ATTENTION_STORE_DIR"] = os.path.join(workdir, "retired-ledger-dir")
    return env, projects, obsidian


def snapshot(root):
    tree = {}
    for directory, _subdirs, names in os.walk(root):
        for name in sorted(names):
            path = os.path.join(directory, name)
            with open(path, encoding="utf-8") as handle:
                tree[os.path.relpath(path, root)] = handle.read()
    return tree


def normalise(text, workdir, store_url):
    return text.replace(workdir, "<DIR>").replace(store_url, "<STORE>")


def run(script, workdir, env, store_url, args):
    wrapper = os.path.join(workdir, "fixed_clock.py")
    argv = [sys.executable, "-I", wrapper, script, str(FIXED_EPOCH)] + args
    proc = subprocess.run(argv, capture_output=True, text=True, cwd=workdir, env=env)
    return {
        "args": args,
        "stdout": normalise(proc.stdout, workdir, store_url),
        "stderr": normalise(proc.stderr, workdir, store_url),
        "exit": proc.returncode,
    }


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    scripts, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    script = os.path.join(scripts, SCRIPT_NAME)
    if not os.path.isfile(script):
        raise SystemExit("capture: %s does not exist — pass the scripts dir as an absolute path" % script)
    os.makedirs(outdir, exist_ok=True)

    store_url, shutdown = serve_ledger()
    try:
        with tempfile.TemporaryDirectory() as workdir:
            workdir = os.path.realpath(workdir)
            env, _projects, _vault = build_tree(workdir, store_url)

            bare = run(script, workdir, env, store_url, [])
            retired = run(script, workdir, env, store_url,
                          ["--all", "--minutes", "5", "--vault", "X"])
            if bare["stdout"] != retired["stdout"] or bare["exit"] != retired["exit"]:
                raise SystemExit("capture: the retired flags changed the output — the fixture would pin a lie")
            if not bare["stdout"].strip():
                raise SystemExit("capture: empty stdout — the fixture would pin a stub")

            no_projects_env = dict(env)
            no_projects_env["SUPERVISOR_PROJECTS_DIR"] = os.path.join(workdir, "absent-projects")
            no_projects = run(script, workdir, no_projects_env, store_url, [])

            tree = {name: normalise(body, workdir, store_url)
                    for name, body in snapshot(workdir).items()}
    finally:
        shutdown()

    payload = {
        "source_revision": SOURCE_REVISION,
        "script": "scripts/" + SCRIPT_NAME,
        "note": "Oracle captured from the Python before deletion. Never regenerate from the Go.",
        "fixed_epoch": FIXED_EPOCH,
        "tz": TZ,
        "env": {
            "SUPERVISOR_PROJECTS_DIR": "<DIR>/projects",
            "OBSIDIAN_DIR": "<DIR>/obsidian",
            "ATTENTION_STORE_URL": "<STORE>",
            "ATTENTION_STORE_DIR": "<DIR>/retired-ledger-dir",
            "TZ": TZ,
            "PATH": "<DIR>/bin:<host PATH>",
        },
        "vault_path": "<DIR>/obsidian/private-personal",
        "path_prefix": "<DIR>/bin",
        "store_placeholder": "<STORE>",
        "ledger_path": LEDGER_PATH,
        "ledger_body": LEDGER_BODY,
        "ps_stdout": PS_STDOUT,
        "tree": tree,
        "runs": {
            "bare": bare,
            "retired_flags": retired,
            "no_projects": no_projects,
        },
        "retired_flags_identical": True,
    }
    with open(os.path.join(outdir, "fleet_sessions.json"), "w", encoding="utf-8") as handle:
        json.dump(payload, handle, indent=2, sort_keys=True)
        handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
