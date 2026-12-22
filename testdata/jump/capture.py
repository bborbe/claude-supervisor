#!/usr/bin/env python3
"""Capture goldens for the `jump.py` Go port from the Python reference.

Every golden here is produced by calling the Python implementation in
`scripts/jump.py` — never by hand, and never from Go output. Re-run this after any
change to the Python reference; a golden that disagrees with the Python is the
bug.

    python3 testdata/jump/capture.py

Writes one `fixtures.jsonl` beside this file — one JSON object per case
(`group`, `case`, `input`, `golden`), sorted by group and case.

Isolation: HOME is pointed at a temp tree before the reference is imported (so
`~/.claude/sessions` and `~/.claude/state/jump-visited.json` resolve inside it),
and every transport read is monkeypatched per case, so no capture touches this
host's live WezTerm, session registry or attention store.
"""

import builtins
import contextlib
import importlib.util
import io
import json
import os
import pathlib
import sys
import tempfile
from unittest import mock

# Importing the reference must not write `scripts/__pycache__/`, which the repo
# tracks: a regenerated .pyc shows the worktree dirty after every capture run and
# would land in the PR as noise.
sys.dont_write_bytecode = True

HERE = pathlib.Path(__file__).resolve().parent
REPO = HERE.parent.parent
# `scripts/jump.py` was deleted with the Go port (`pkg/jump`). To re-capture, point
# JUMP_PYTHON_REFERENCE at a checkout that still carries it (the commit before the
# deletion), e.g. `git worktree add /tmp/jump-ref 83d50d8d1` and
# `JUMP_PYTHON_REFERENCE=/tmp/jump-ref/scripts/jump.py python3 testdata/jump/capture.py`.
REFERENCE = pathlib.Path(os.environ.get("JUMP_PYTHON_REFERENCE") or (REPO / "scripts" / "jump.py"))
WNM_REFERENCE = REPO / "scripts" / "who-needs-me.py"
OUT = pathlib.Path(os.environ.get("JUMP_GOLDEN_OUT") or HERE)

_TMP = tempfile.mkdtemp(prefix="jump-capture-")
os.environ["HOME"] = _TMP
os.environ.pop("WEZTERM_PANE", None)
os.environ.pop("CLAUDE_CODE_SESSION_ID", None)


def load(name, path):
    spec = importlib.util.spec_from_file_location(name, path)
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


jmp = load("jump", REFERENCE)
wnm = load("who_needs_me", WNM_REFERENCE)

jmp.SESSIONS_DIR = os.path.join(_TMP, "sessions")
jmp.VISITED_PATH = os.path.join(_TMP, "state", "jump-visited.json")
os.makedirs(jmp.SESSIONS_DIR, exist_ok=True)

# Python's glob.glob order is filesystem-dependent; the Go port's filepath.Glob
# sorts, so the reference is sorted here too for a reproducible golden.
_orig_glob = jmp.glob.glob
jmp.glob.glob = lambda pattern: sorted(_orig_glob(pattern))


def dtach_maps(ps_stdout):
    """What `claude-wrapper dtach-sessions` prints for a `ps` snapshot.

    The Go subcommand is the one producer; the capture builds the same maps here so
    the Python reference (which consumes them) is exercised without the binary.
    """
    procs = []
    for line in (ps_stdout or "").splitlines():
        parts = line.split(None, 3)
        if len(parts) < 4:
            continue
        try:
            pid, ppid = int(parts[0]), int(parts[1])
        except ValueError:
            continue
        procs.append((pid, ppid, parts[2], parts[3]))
    by_pid = {pid: (ppid, tty, args) for pid, ppid, tty, args in procs}

    def socket_of(args):
        fields = (args or "").split()
        if len(fields) < 3 or os.path.basename(fields[0]) != "dtach":
            return None
        for i in range(1, len(fields) - 1):
            if fields[i] in ("-A", "-a", "-c", "-n", "-N"):
                return fields[i + 1]
        return None

    def socket_for_pid(pid):
        cur = pid
        for _hop in range(3):
            entry = by_pid.get(cur)
            if entry is None or entry[0] <= 1:
                return None
            parent = by_pid.get(entry[0])
            if parent is None:
                return None
            socket = socket_of(parent[2])
            if socket:
                return socket
            cur = entry[0]
        return None

    tty_by_pid = {str(pid): tty for pid, (_ppid, tty, _args) in by_pid.items()
                  if tty and tty != "??"}
    socket_by_pid = {}
    for pid in by_pid:
        socket = socket_for_pid(pid)
        if socket:
            socket_by_pid[str(pid)] = socket
    socket_for_tty = {}
    for _pid, (_ppid, tty, args) in by_pid.items():
        socket = socket_of(args)
        if tty and tty != "??" and socket and tty not in socket_for_tty:
            socket_for_tty[tty] = socket
    client_tty_for_socket = {}
    for _pid, (_ppid, tty, args) in by_pid.items():
        socket = socket_of(args)
        if tty and tty != "??" and socket and socket not in client_tty_for_socket:
            client_tty_for_socket[socket] = "/dev/" + tty
    return {
        "tty_by_pid": tty_by_pid,
        "socket_for_pid": socket_by_pid,
        "socket_for_tty": socket_for_tty,
        "client_tty_for_socket": client_tty_for_socket,
    }


RECORDS = []


def write(case, given, golden):
    group, name = case.split("/", 1)
    RECORDS.append({"group": group, "case": name, "input": given, "golden": golden})
    print(f"  {case}: {json.dumps(golden, sort_keys=True)[:100]}")


def pane(pane_id, tab_id=None, window_id=0, title="", tty="", active=False):
    p = {"pane_id": pane_id, "window_id": window_id, "title": title, "is_active": active}
    if tab_id is not None:
        p["tab_id"] = tab_id
    if tty:
        p["tty_name"] = tty
    return p


def pmap_of(panes):
    return {str(p["pane_id"]): p for p in panes}


def tabs_of(panes):
    return jmp.build_tabs(pmap_of(panes))


def clean_tabs(tabs):
    return [
        {
            "tab_id": tid,
            "window_id": tabs[tid]["window_id"],
            "title": tabs[tid]["title"],
            "pane_ids": tabs[tid]["pane_ids"],
        }
        for tid in tabs
    ]


# --- clean_title ------------------------------------------------------------

def capture_clean_title():
    cases = {
        "plain": "Fleet Manager",
        "glyph-spark": "✳ Fleet Manager",
        "glyph-half": "◐ Fleet Manager",
        "glyph-dot": "· Worker",
        "glyph-empty-after": "✳ ",
        "empty": "",
        "whitespace": "   ",
        "no-glyph-symbol": "⚙ Manager",
        "double-glyph": "✳ ◐ Name",
    }
    for name, text in cases.items():
        write(f"clean_title/{name}", {"title": text}, jmp.clean_title(text))


# --- build_tabs -------------------------------------------------------------

def capture_build_tabs():
    cases = {
        "two-tabs": [
            pane(1, tab_id=10, window_id=2, title=""),
            pane(2, tab_id=10, window_id=2, title="First"),
            pane(3, tab_id=11, window_id=2, title="Second"),
        ],
        "no-tab-id": [
            pane(1, tab_id=None, window_id=2, title="Skip"),
            pane(2, tab_id=5, window_id=2, title="Kept"),
        ],
        "title-from-later-pane": [
            pane(1, tab_id=5, window_id=2, title=""),
            pane(2, tab_id=5, window_id=2, title="Later"),
        ],
        "empty": [],
    }
    for name, panes in cases.items():
        tabs = tabs_of(panes)
        write(f"build_tabs/{name}", {"panes": panes}, {"tabs": clean_tabs(tabs)})


# --- wrapper_base -----------------------------------------------------------

def capture_wrapper_base():
    cases = {
        "unset": None,
        "loopback-ip": "http://127.0.0.1:19999",
        "loopback-localhost": "http://localhost:18090/",
        "remote": "http://evil.example:18090",
        "malformed": "not-a-url",
        "credentials": "http://user:pass@localhost:18090",
        "https": "https://127.0.0.1:8443",
        "empty": "",
    }
    for name, raw in cases.items():
        env = {} if raw is None else {"SUPERVISOR_WRAPPER_URL": raw}
        with mock.patch.dict(os.environ, env, clear=False):
            if raw is None:
                os.environ.pop("SUPERVISOR_WRAPPER_URL", None)
            golden = jmp._wrapper_base()
        write(f"wrapper_base/{name}", {"env": raw}, golden)


# --- wezterm_panes ----------------------------------------------------------

def capture_wezterm_panes():
    panes = [
        pane(5, tab_id=1, window_id=3, title="Five", tty="/dev/ttys001", active=True),
        pane(6, tab_id=1, window_id=3, title="Six"),
    ]
    cases = {
        "ok": (200, json.dumps({"panes": panes})),
        "non-200": (500, ""),
        "bad-json": (200, "not json"),
        "missing-key": (200, "{}"),
    }
    for name, (status, body) in cases.items():
        with mock.patch.object(jmp, "_wrapper_get", lambda *a, _s=status, _b=body, **k: (_s, _b)):
            got = jmp.wezterm_panes()
        golden = None if got is None else {pid: got[pid] for pid in sorted(got)}
        write(f"wezterm_panes/{name}", {"status": status, "body": body}, golden)


# --- current_window ---------------------------------------------------------

def capture_current_window():
    panes = [
        pane(5, tab_id=1, window_id=3, title="Five"),
        pane(6, tab_id=1, window_id=3, title="Six"),
    ]
    cases = {
        "env-matches": ({"WEZTERM_PANE": "5"}, 200, json.dumps({"panes": panes})),
        "env-absent": ({}, 200, json.dumps({"panes": panes})),
        "env-mismatch": ({"WEZTERM_PANE": "99"}, 200, json.dumps({"panes": panes})),
        "read-failed": ({"WEZTERM_PANE": "5"}, 500, ""),
    }
    for name, (env, status, body) in cases.items():
        with mock.patch.dict(os.environ, env, clear=False), \
                mock.patch.object(jmp, "_wrapper_get", lambda *a, _s=status, _b=body, **k: (_s, _b)):
            if "WEZTERM_PANE" not in env:
                os.environ.pop("WEZTERM_PANE", None)
            golden = jmp.current_window()
        write(
            f"current_window/{name}",
            {"env": env, "panes": panes, "status": status, "body": body},
            golden,
        )


# --- raise_pane -------------------------------------------------------------

def capture_raise_pane():
    panes = [
        pane(5, tab_id=1, window_id=3, title="Five", tty="/dev/ttys001"),
        pane(6, tab_id=1, window_id=3, title="Six"),
    ]
    cases = {
        "written": ("5", True),
        "write-fails": ("5", False),
        "no-tty": ("6", True),
        "pane-missing": ("99", True),
    }
    for name, (pane_id, write_ok) in cases.items():
        writes = []
        app_calls = []

        class FakeFile:
            def __init__(self, path):
                self.path = path
                self.buf = []

            def write(self, data):
                self.buf.append(data)

            def close(self):
                writes.append({"path": self.path, "data": "".join(self.buf)})

            def __enter__(self):
                return self

            def __exit__(self, *args):
                self.close()
                return False

        real_open = builtins.open

        def fake_open(path, mode="r", *a, **k):
            if str(path).startswith("/dev/"):
                if not write_ok:
                    raise OSError("write failed")
                return FakeFile(str(path))
            return real_open(path, mode, *a, **k)

        def fake_run(argv, *a, **k):
            app_calls.append(argv)
            return mock.Mock(returncode=0)

        with mock.patch.object(builtins, "open", fake_open), \
                mock.patch.object(jmp.subprocess, "run", fake_run), \
                mock.patch.object(jmp.sys, "platform", "darwin"):
            raised = jmp.raise_pane(pane_id, pmap_of(panes))
        write(
            f"raise_pane/{name}",
            {"panes": panes, "pane_id": pane_id, "write_ok": write_ok},
            {"raised": raised, "writes": writes, "app_calls": app_calls},
        )


# --- tab_focus_pane ---------------------------------------------------------

def capture_tab_focus_pane():
    panes = [
        pane(1, tab_id=10, title="A"),
        pane(2, tab_id=10, title="B", active=True),
        pane(3, tab_id=11, title="C"),
    ]
    cases = {"active-pane": (10, panes), "first-pane": (11, panes)}
    for name, (tab_id, p) in cases.items():
        golden = jmp.tab_focus_pane(tab_id, tabs_of(p), pmap_of(p))
        write(f"tab_focus_pane/{name}", {"panes": p, "tab_id": tab_id}, golden)


# --- activate_tab -----------------------------------------------------------

def capture_activate_tab():
    panes = [
        pane(1, tab_id=10, title="A", tty="/dev/ttys001"),
        pane(2, tab_id=11, title="B", tty="/dev/ttys002"),
    ]
    cases = {
        "dry-run": (10, True, True, 200, False),
        "raised": (10, False, True, 200, False),
        "fallback-200": (10, False, False, 200, False),
        "fallback-404": (10, False, False, 404, False),
        "fallback-exception": (10, False, False, 0, True),
    }
    for name, (tab_id, dry_run, raise_ok, status, raises) in cases.items():
        calls = []

        def fake_post(path, body=None, timeout=None, _s=status, _r=raises):
            calls.append(path)
            if _r:
                raise OSError("transport failed")
            return _s, ""

        with mock.patch.object(jmp, "raise_pane", lambda p, m: raise_ok), \
                mock.patch.object(jmp, "_wrapper_post", fake_post):
            rc = jmp.activate_tab(tab_id, tabs_of(panes), dry_run, pmap_of(panes))
        write(
            f"activate_tab/{name}",
            {"panes": panes, "tab_id": tab_id, "dry_run": dry_run, "raise_ok": raise_ok,
             "status": status, "raises": raises},
            {"rc": rc, "calls": calls},
        )


# --- pane_sessions ----------------------------------------------------------

def capture_pane_sessions():
    panes = [
        pane(238, tab_id=1, title="A", tty="/dev/ttys042"),
        pane(239, tab_id=1, title="B", tty="/dev/ttys043"),
        pane(301, tab_id=1, title="D", tty="/dev/ttys036"),
    ]
    sessions_dir = os.path.join(_TMP, "sessions")
    dtach_ps = "\n".join([
        "8889 2373 ttys036 -zsh",
        "190 8889 ttys036 dtach -A /tmp/cc-detach-501/cc-190.sock -r winch -z env CC_DETACHED=1 cc-private",
        "100 190 ?? dtach -A /tmp/cc-detach-501/cc-190.sock -r winch -z env CC_DETACHED=1 cc-private",
        "101 100 ttys037 claude --resume b7ac26f3",
    ]) + "\n"
    detached_ps = "\n".join(line for line in dtach_ps.splitlines() if "ttys036" not in line) + "\n"
    cases = {
        "joined": (
            {
                "100.json": {"pid": 100, "sessionId": "sid-100"},
                "101.json": {"pid": 101, "sessionId": "sid-101"},
            },
            "  100 1 ttys042 -zsh\n  101 1 ttys043 claude\n",
        ),
        "dtach-wrapped": (
            {"101.json": {"pid": 101, "sessionId": "sid-101"}},
            dtach_ps,
        ),
        "dtach-detached": (
            {"101.json": {"pid": 101, "sessionId": "sid-101"}},
            detached_ps,
        ),
        "empty-registry": ({}, "  100 1 ttys042 -zsh\n"),
        "ps-fails": (
            {"100.json": {"pid": 100, "sessionId": "sid-100"}},
            None,
        ),
        "unreadable-record": (
            {"100.json": {"pid": 100, "sessionId": "sid-100"}, "bad.json": {"no": "fields"}},
            "  100 1 ttys042 -zsh\n",
        ),
    }
    for name, (files, ps_stdout) in cases.items():
        for entry in os.listdir(sessions_dir):
            os.remove(os.path.join(sessions_dir, entry))
        for filename, content in files.items():
            with open(os.path.join(sessions_dir, filename), "w", encoding="utf-8") as fh:
                json.dump(content, fh)

        maps_calls = []

        def fake_maps(_out=ps_stdout):
            maps_calls.append(1)
            return dtach_maps(_out) if _out is not None else None

        with mock.patch.object(jmp, "_dtach_maps", fake_maps):
            golden = jmp.pane_sessions(pmap_of(panes))
        write(
            f"pane_sessions/{name}",
            {"panes": panes, "registry": files, "ps_stdout": ps_stdout},
            {"map": golden, "ps_calls": len(maps_calls)},
        )


# --- attention_queue --------------------------------------------------------

PICK = "pick — 1. do the thing (recommended) · 2. skip"
PARKED = "later (on flying it): refresh head/module stock at the refinery deck"
CLOSE = "approve: /vault-cli:session-close"


def rec(pane_id, detail, kind="question", state="open", ts=None):
    return {
        "session_id": f"sess-{pane_id}",
        "pane": str(pane_id),
        "cwd": "/tmp",
        "kind": kind,
        "detail": detail,
        "ts": (1000 + int(pane_id)) if ts is None else ts,
        "state": state,
    }


def capture_attention_queue():
    def queue_golden(records, panes, live_ids, ages, status, me, owners):
        pmap = pmap_of(panes)
        out, err = io.StringIO(), io.StringIO()
        env = {"WEZTERM_PANE": me} if me is not None else {}
        with mock.patch.dict(os.environ, env, clear=False), \
                mock.patch.object(jmp, "pane_sessions", lambda p: owners), \
                mock.patch.object(wnm, "load", lambda suffix: records), \
                mock.patch.object(wnm, "live_session_ids", lambda d=None: live_ids), \
                mock.patch.object(wnm, "session_transcript_age", lambda sid: ages.get(sid, 0)), \
                mock.patch.object(wnm, "task_status_from_closer",
                                  lambda r: status.get(str(r.get("pane")))), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            if me is None:
                os.environ.pop("WEZTERM_PANE", None)
            kept = jmp.attention_queue(wnm, pmap)
        return {
            "records": [
                {
                    "session_id": r.get("session_id"),
                    "pane": str(r.get("pane")),
                    "kind": r.get("kind"),
                    "detail": r.get("detail"),
                    "ts": r.get("ts"),
                }
                for r in kept
            ],
            "stderr": err.getvalue(),
        }

    def panes_for(records):
        return [pane(int(r["pane"]), tab_id=1, title="t") for r in records]

    mixed = [
        rec(208, PICK),
        rec(223, PARKED),
        rec(244, PICK, state="answered"),
        rec(230, CLOSE),
        rec(253, "Bash: git status", kind="permission"),
    ]
    cases = {
        "parked-wait": ([rec(223, PARKED)], None, {}, {}, None, {}),
        "open-pick": ([rec(208, PICK)], None, {}, {}, None, {}),
        "answered-record": ([rec(244, PICK, state="answered")], None, {}, {}, None, {}),
        "close-gate-completed": ([rec(230, CLOSE)], None, {}, {"230": "completed"}, None, {}),
        "close-gate-open": ([rec(230, CLOSE)], None, {}, {"230": "in_progress"}, None, {}),
        "peer-restatement": (
            [rec(285, PICK), rec(900, "the approval in pane 285 — yours alone")],
            None, {}, {}, None, {},
        ),
        "orphaned-item": (
            [rec(208, PICK), rec(300, PICK)],
            ["sess-208"],
            {"sess-300": 1000},
            {}, None, {},
        ),
        "live-headless-worker": (
            [rec(846, PICK)],
            [],
            {"sess-846": 30},
            {}, None, {},
        ),
        "own-pane-excluded": (
            [rec(208, PICK), rec(209, PICK)],
            None, {}, {}, "208", {},
        ),
        "mixed-set": (
            mixed,
            None,
            {},
            {"230": "completed"},
            None,
            {},
        ),
        "ps-unreadable": (
            [rec(208, PICK), rec(300, PICK)],
            None,
            {},
            {},
            None,
            None,
        ),
        "stale-owner-dropped": (
            [rec(208, PICK), rec(300, PICK)],
            None,
            {},
            {},
            None,
            {"208": "sess-208", "300": "other-session"},
        ),
        "newest-first": (
            [rec(208, PICK, ts=1000), rec(209, PICK, ts=3000), rec(210, PICK, ts=2000)],
            None,
            {},
            {},
            None,
            {},
        ),
    }
    for name, (records, live_ids, ages, status, me, owners) in cases.items():
        panes = panes_for(records)
        golden = queue_golden(records, panes, live_ids, ages, status, me, owners)
        write(
            f"attention_queue/{name}",
            {
                "records": records,
                "panes": panes,
                "live_ids": live_ids,
                "ages": ages,
                "task_status": status,
                "me": me,
                "owners": owners,
            },
            golden,
        )


# --- load_visited -----------------------------------------------------------

def capture_load_visited():
    path = os.path.join(_TMP, "visited-load.json")
    cases = {
        "valid": {"sid-a": 100.5, "sid-b": 200.0},
        "missing": None,
        "corrupt": "not json",
        "list": "[1, 2, 3]",
        "null": "null",
    }
    for name, content in cases.items():
        if content is None:
            if os.path.exists(path):
                os.remove(path)
        elif isinstance(content, str):
            with open(path, "w", encoding="utf-8") as fh:
                fh.write(content)
        else:
            with open(path, "w", encoding="utf-8") as fh:
                json.dump(content, fh)
        with mock.patch.object(jmp, "VISITED_PATH", path):
            golden = jmp.load_visited()
        write(f"load_visited/{name}", {"file": content}, golden)


# --- record_visit -----------------------------------------------------------

def capture_record_visit():
    path = os.path.join(_TMP, "state", "visited-record.json")
    cases = {
        "records": ({"sid-a": 100.0}, "sid-b", 2000.5),
        "empty-sid": ({"sid-a": 100.0}, "", 2000.5),
        "none-sid": ({"sid-a": 100.0}, None, 2000.5),
    }
    for name, (visited, sid, now) in cases.items():
        if os.path.exists(path):
            os.remove(path)
        with mock.patch.object(jmp, "VISITED_PATH", path), \
                mock.patch.object(jmp.time, "time", lambda: now):
            jmp.record_visit(sid, visited)
        stored = None
        if os.path.exists(path):
            with open(path, encoding="utf-8") as fh:
                stored = json.load(fh)
        write(
            f"record_visit/{name}",
            {"visited": visited, "sid": sid, "now": now},
            {"visited": visited, "file": stored},
        )


# --- is_fresh ---------------------------------------------------------------

def capture_is_fresh():
    cases = {
        "never-visited": (rec(208, PICK, ts=1000), {}, 900.0, 2000.0),
        "new-gate-after-visit": (rec(208, PICK, ts=1500), {"sess-208": 1000.0}, 900.0, 1600.0),
        "cooldown-elapsed": (rec(208, PICK, ts=1000), {"sess-208": 1000.0}, 900.0, 1901.0),
        "cooldown-active": (rec(208, PICK, ts=1000), {"sess-208": 1000.0}, 900.0, 1800.0),
    }
    for name, (record, visited, cooldown, now) in cases.items():
        golden = jmp.is_fresh(record, visited, cooldown, now)
        write(
            f"is_fresh/{name}",
            {"rec": record, "visited": visited, "cooldown_s": cooldown, "now": now},
            golden,
        )


# --- pick_next --------------------------------------------------------------

def capture_pick_next():
    q = [rec(208, PICK, ts=1000), rec(209, PICK, ts=2000), rec(210, PICK, ts=3000)]
    cases = {
        "fresh-first": (q, {}, 900.0, 2000.0),
        "skips-visited": (q, {"sess-208": 1990.0}, 900.0, 2000.0),
        "all-in-cooldown": (q, {"sess-208": 1500.0, "sess-209": 1000.0, "sess-210": 1200.0}, 900.0, 2000.0),
        "empty": ([], {}, 900.0, 2000.0),
    }
    for name, (queue, visited, cooldown, now) in cases.items():
        with mock.patch.object(jmp.time, "time", lambda: now):
            if queue:
                picked, skipped = jmp.pick_next(queue, visited, cooldown)
                golden = {"picked": picked["session_id"], "skipped": skipped}
            else:
                golden = {"picked": None, "skipped": 0}
        write(
            f"pick_next/{name}",
            {"queue": queue, "visited": visited, "cooldown_s": cooldown, "now": now},
            golden,
        )


# --- resolve_number ---------------------------------------------------------

def capture_resolve_number():
    panes = [
        pane(5, tab_id=5, title="Five-Tab"),
        pane(6, tab_id=7, title="Six-Pane"),
        pane(8, tab_id=9, title="Eight-Pane"),
    ]
    cases = {
        "sole-tab": (5, panes),
        "sole-pane": (6, panes),
        "ambiguous": (8, [pane(8, tab_id=9, title="Eight-Pane"), pane(1, tab_id=8, title="Tab Eight")]),
        "absent": (99, panes),
    }
    for name, (n, p) in cases.items():
        kind, val = jmp.resolve_number(n, tabs_of(p), pmap_of(p))
        golden = {
            "kind": kind,
            "id": val if kind is not None else None,
            "error": None if kind is not None else val,
        }
        write(f"resolve_number/{name}", {"n": n, "panes": p}, golden)


# --- activate_pane_by_id ----------------------------------------------------

def capture_activate_pane_by_id():
    panes = [
        pane(5, tab_id=5, window_id=3, title="Five", tty="/dev/ttys001"),
        pane(6, tab_id=7, window_id=3, title="Six"),
    ]
    cases = {
        "dry-run": ("5", True, True),
        "raised": ("5", False, True),
        "fallback": ("6", False, False),
        "fallback-exception": ("6", False, False),
    }
    for name, (pane_id, dry_run, raise_ok) in cases.items():
        out = io.StringIO()
        calls = []

        def fake_post(path, body=None, timeout=None, _r=(name == "fallback-exception")):
            calls.append(path)
            if _r:
                raise OSError("transport failed")
            return 200, ""

        with mock.patch.object(jmp, "raise_pane", lambda p, m: raise_ok), \
                mock.patch.object(jmp, "current_window", lambda: 3), \
                mock.patch.object(jmp, "_wrapper_post", fake_post), \
                contextlib.redirect_stdout(out):
            rc = jmp.activate_pane_by_id(pane_id, tabs_of(panes), pmap_of(panes), dry_run)
        write(
            f"activate_pane_by_id/{name}",
            {"panes": panes, "pane": pane_id, "dry_run": dry_run, "raise_ok": raise_ok,
             "post_raises": name == "fallback-exception"},
            {"rc": rc, "stdout": out.getvalue(), "calls": calls},
        )


# --- resolve_name -----------------------------------------------------------

def capture_resolve_name():
    panes = [
        pane(1, tab_id=10, title="✳ Fleet Manager"),
        pane(2, tab_id=11, title="Worker One"),
        pane(3, tab_id=12, title="Worker Two"),
    ]
    cases = {
        "single": ("fleet", panes),
        "none": ("nope", panes),
        "multiple": ("worker", panes),
        "glyph-stripped": ("manager", panes),
    }
    for name, (needle, p) in cases.items():
        tid, err = jmp.resolve_name(needle, tabs_of(p))
        write(
            f"resolve_name/{name}",
            {"panes": p, "name": needle},
            {"tid": tid, "error": err},
        )


# --- looks_like_session_ref -------------------------------------------------

def capture_looks_like_session_ref():
    cases = {
        "full-uuid": "12345678-1234-1234-1234-123456789abc",
        "six-hex": "abcdef",
        "five-hex": "abcde",
        "hex-dashes": "ab-cd-ef",
        "non-hex": "abcdefg",
        "name": "Fleet Manager",
        "empty": "",
    }
    for name, target in cases.items():
        write(f"looks_like_session_ref/{name}", {"target": target}, jmp.looks_like_session_ref(target))


# --- resolve_session_ref ----------------------------------------------------

def capture_resolve_session_ref():
    sessions_dir = os.path.join(_TMP, "sessions")
    panes = [
        pane(1, tab_id=10, title="✳ Fleet Manager"),
        pane(2, tab_id=11, title="Worker One"),
    ]
    cases = {
        "unique": (
            {
                "100.json": {"pid": 100, "sessionId": "aaaa1111-2222-3333-4444-555555555555", "name": "Fleet Manager"},
                "101.json": {"pid": 101, "sessionId": "bbbb1111-2222-3333-4444-555555555555", "name": "Worker One"},
            },
            "aaaa1111",
        ),
        "none": (
            {"100.json": {"pid": 100, "sessionId": "aaaa1111-2222-3333-4444-555555555555", "name": "Fleet Manager"}},
            "ffff",
        ),
        "multiple": (
            {
                "100.json": {"pid": 100, "sessionId": "aaaa1111-1111-1111-1111-111111111111", "name": "Fleet Manager"},
                "101.json": {"pid": 101, "sessionId": "aaaa2222-2222-2222-2222-222222222222", "name": "Worker One"},
            },
            "aaaa",
        ),
        "unnamed": (
            {"100.json": {"pid": 100, "sessionId": "aaaa1111-2222-3333-4444-555555555555"}},
            "aaaa1111",
        ),
        "name-no-tab": (
            {"100.json": {"pid": 100, "sessionId": "aaaa1111-2222-3333-4444-555555555555", "name": "Missing Tab"}},
            "aaaa1111",
        ),
    }
    for name, (files, ref) in cases.items():
        for entry in os.listdir(sessions_dir):
            os.remove(os.path.join(sessions_dir, entry))
        for filename, content in files.items():
            with open(os.path.join(sessions_dir, filename), "w", encoding="utf-8") as fh:
                json.dump(content, fh)
        tid, err = jmp.resolve_session_ref(ref, tabs_of(panes))
        write(
            f"resolve_session_ref/{name}",
            {"sessions": files, "panes": panes, "ref": ref},
            {"tid": tid, "error": err},
        )


# --- report -----------------------------------------------------------------

def capture_report():
    panes = [
        pane(1, tab_id=10, window_id=3, title="✳ Fleet Manager"),
        pane(2, tab_id=11, window_id=4, title="Worker"),
    ]
    cases = {
        "dry-run": (10, True, True, 3),
        "jumped": (10, False, True, 3),
        "cross-window-warning": (10, False, False, 4),
        "fallback-same-window": (10, False, False, 3),
        "no-current-window": (10, False, False, None),
    }
    for name, (tab_id, dry_run, raised, current) in cases.items():
        out = io.StringIO()
        with mock.patch.object(jmp, "current_window", lambda c=current: c), \
                contextlib.redirect_stdout(out):
            jmp.report(tab_id, tabs_of(panes), dry_run, raised)
        write(
            f"report/{name}",
            {
                "panes": panes,
                "tab_id": tab_id,
                "dry_run": dry_run,
                "raised": raised,
                "current_window": current,
            },
            out.getvalue(),
        )


# --- main -------------------------------------------------------------------

class _WnmStub:
    def name_of(self, rec, pmap):
        return wnm.name_of(rec, pmap)

    def age(self, ts):
        return wnm.age(ts)


# The fixed clock both the --list age and the record_visit timestamp read, so a
# captured `--list` row renders a deterministic `1m`.
FIXED_NOW = 1700000000.0


def capture_main():
    panes = [
        pane(5, tab_id=5, window_id=3, title="Five", tty="/dev/ttys001"),
        pane(6, tab_id=7, window_id=3, title="Six"),
        pane(8, tab_id=9, window_id=3, title="Eight"),
    ]

    def run_main(argv, pmap, queue=None, visited=None, status=None, load_wnm=None):
        out, err = io.StringIO(), io.StringIO()
        queue = queue or []
        visited = visited or {}
        posts = []
        env = {"CLAUDE_CODE_SESSION_ID": ""}
        with mock.patch.dict(os.environ, env, clear=False), \
                mock.patch.object(jmp.sys, "argv", ["jump.py", *argv]), \
                mock.patch.object(jmp, "wezterm_panes", lambda: pmap), \
                mock.patch.object(jmp, "load_wnm", load_wnm or _WnmStub), \
                mock.patch.object(jmp, "attention_queue", lambda w, p: list(queue)), \
                mock.patch.object(jmp, "load_visited", lambda: dict(visited)), \
                mock.patch.object(jmp, "record_visit", lambda s, v: v.__setitem__(s, 999.0)), \
                mock.patch.object(jmp, "current_window", lambda: 3), \
                mock.patch.object(jmp, "raise_pane", lambda p, m: True), \
                mock.patch.object(jmp.time, "time", lambda: FIXED_NOW), \
                mock.patch.object(jmp, "_wrapper_post",
                                  lambda path, body=None, timeout=None: posts.append(path) or (200, "")), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            try:
                rc = jmp.main()
            except SystemExit as exc:
                rc = exc.code
        return rc, out.getvalue(), err.getvalue(), posts

    cases = {
        "wezterm-unreadable": ([], None, []),
        "empty-list": (["--list"], {}, []),
        "list-one-row": (["--list"], pmap_of(panes), [rec(5, PICK, ts=FIXED_NOW - 60)]),
        "bare-nothing": ([], pmap_of(panes), []),
        "bare-dry-run": (["--dry-run"], pmap_of(panes), [rec(5, PICK, ts=1000)]),
        "bare-jump": ([], pmap_of(panes), [rec(5, PICK, ts=1000)]),
        "target-number-tab-dry-run": (["5", "--dry-run"], pmap_of(panes), []),
        "target-number-pane-dry-run": (["6", "--dry-run"], pmap_of(panes), []),
        "target-tab-missing": (["tab:99"], pmap_of(panes), []),
        "target-pane-missing": (["pane:99"], pmap_of(panes), []),
        "target-ambiguous": (
            ["8"],
            pmap_of([pane(8, tab_id=9, title="Eight-Pane"), pane(1, tab_id=8, title="Tab Eight")]),
            [],
        ),
        "target-name-none": (["nope"], pmap_of(panes), []),
        "target-session-ref-none": (["abcdef12"], pmap_of(panes), []),
        "target-name-match-dry-run": (["five", "--dry-run"], pmap_of(panes), []),
    }
    for name, (argv, pmap, queue) in cases.items():
        rc, out, err, posts = run_main(argv, pmap, queue)
        case_panes = list(pmap.values()) if pmap else []
        write(
            f"main/{name}",
            {"argv": argv, "panes": case_panes, "pmap": pmap, "queue": queue},
            {"rc": rc, "stdout": out, "stderr": err, "posts": posts},
        )

    # --reset needs the real VISITED_PATH handling.
    reset_path = os.path.join(_TMP, "state", "visited-reset.json")
    for name, exists in (("reset-missing", False), ("reset-present", True)):
        if exists:
            with open(reset_path, "w", encoding="utf-8") as fh:
                json.dump({"sid": 1.0}, fh)
        elif os.path.exists(reset_path):
            os.remove(reset_path)
        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(jmp, "VISITED_PATH", reset_path), \
                mock.patch.object(jmp.sys, "argv", ["jump.py", "--reset"]), \
                contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = jmp.main()
        write(
            f"main/{name}",
            {"argv": ["--reset"], "visited_exists": exists},
            {"rc": rc, "stdout": out.getvalue(), "stderr": err.getvalue(), "removed": not os.path.exists(reset_path)},
        )


def main():
    for capture in (
        capture_clean_title,
        capture_build_tabs,
        capture_wrapper_base,
        capture_wezterm_panes,
        capture_current_window,
        capture_raise_pane,
        capture_tab_focus_pane,
        capture_activate_tab,
        capture_pane_sessions,
        capture_attention_queue,
        capture_load_visited,
        capture_record_visit,
        capture_is_fresh,
        capture_pick_next,
        capture_resolve_number,
        capture_activate_pane_by_id,
        capture_resolve_name,
        capture_looks_like_session_ref,
        capture_resolve_session_ref,
        capture_report,
        capture_main,
    ):
        print(capture.__name__)
        capture()
    records = sorted(RECORDS, key=lambda r: (r["group"], r["case"]))
    (OUT / "fixtures.jsonl").write_text("".join(
        json.dumps(r, separators=(",", ":"), sort_keys=True) + "\n" for r in records))


if __name__ == "__main__":
    main()
