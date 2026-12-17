#!/usr/bin/env python3
"""Capture the parity fixture for `who-needs-my-help` from the PYTHON.

Every case runs the retired Python `who-needs-my-help` helper in a self-contained temp HOME
whose ambient inputs are fixture files and PATH shims:

  * `wezterm`         — answers `cli list --format json` from wezterm-list.json
                        and `cli get-text --pane-id N` from gettext/<N>.txt
  * `claude-wrapper`  — answers `jump-link <pane>` with `jump:<pane>` when
                        FIXTURE_JUMP_OK=1, otherwise exits 1

Run from the repo root:

    python3 testdata/cmdhelpers/capture_who_needs_my_help.py

Writes testdata/cmdhelpers/who_needs_my_help.json. The fixture is the oracle and
is never regenerated from the Go.
"""
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import threading
from http.server import BaseHTTPRequestHandler, HTTPServer

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / ("who-needs-my-help" + ".py")
OUT = REPO / "testdata" / "cmdhelpers" / "who_needs_my_help.json"

WEZTERM_SHIM = """#!/bin/sh
if [ "$1" = "cli" ] && [ "$2" = "list" ]; then
  if [ -n "$FIXTURE_WEZTERM_FAIL" ]; then
    echo "mux not running" >&2
    exit 1
  fi
  if [ -f "$FIXTURE_ROOT/wezterm-list.json" ]; then
    cat "$FIXTURE_ROOT/wezterm-list.json"
  else
    printf '[]\\n'
  fi
  exit 0
fi
if [ "$1" = "cli" ] && [ "$2" = "get-text" ]; then
  shift 2
  pane=""
  while [ $# -gt 0 ]; do
    if [ "$1" = "--pane-id" ]; then
      shift
      pane="$1"
    fi
    shift
  done
  if [ -f "$FIXTURE_ROOT/gettext/$pane.txt" ]; then
    cat "$FIXTURE_ROOT/gettext/$pane.txt"
    exit 0
  fi
  exit 1
fi
exit 1
"""

JUMP_SHIM = """#!/bin/sh
if [ "$1" = "jump-link" ]; then
  if [ "$FIXTURE_JUMP_OK" = "1" ]; then
    printf 'jump:%s\\nsecond-line\\n' "$2"
    exit 0
  fi
  exit 1
fi
exit 1
"""

SETUP_FILES = {
    "bin/wezterm": WEZTERM_SHIM,
    "bin/claude-wrapper": JUMP_SHIM,
}


def transcript(*blocks):
    lines = [
        json.dumps({"type": "assistant", "message": {"content": [{"type": "text", "text": b}]}})
        for b in blocks
    ]
    return "\n".join(lines) + "\n"


def block(closer, task=None):
    out = []
    if task:
        out.append(f"📌 Task: [T](obsidian://open?vault=private-personal&file={task})")
    if closer:
        out.append(f"👤 You: {closer}")
    return "\n".join(out) + ("\n" if out else "")


def session_line(sid, pane, kind="question", detail="", ts=1000, state="open",
                 event=None, role=None, extra=None):
    line = {
        "type": "open",
        "item_id": f"item-{sid}-{ts}",
        "session_id": sid,
        "pane": str(pane),
        "kind": kind,
        "detail": detail,
        "ts": ts,
    }
    if state != "open":
        line["state"] = state
    if event is not None:
        line["event"] = event
    if role is not None:
        line["role"] = role
    if extra:
        line.update(extra)
    return line


def registry_record(sid, status, name="", pid=999001, cwd="/tmp"):
    return json.dumps({"sessionId": sid, "pid": pid, "status": status, "name": name, "cwd": cwd})


def store_item(item_id, producer_id, mechanism="permission", payload="approve: x",
               state="open", dedup_key=None, created_at="2026-12-01T10:00:00Z", target="operator"):
    item = {
        "item_id": item_id,
        "dedup_key": dedup_key if dedup_key is not None else item_id,
        "producer_id": producer_id,
        "answer_mechanism": mechanism,
        "payload": payload,
        "state": state,
        "created_at": created_at,
    }
    if target is not None:
        item["target"] = target
    return item


class StoreServer:
    def __init__(self, status, body):
        self.status = status
        self.body = body.encode("utf-8")
        outer = self

        class Handler(BaseHTTPRequestHandler):
            def do_GET(self):
                self.send_response(outer.status)
                self.send_header("Content-Type", "application/json")
                self.send_header("Content-Length", str(len(outer.body)))
                self.end_headers()
                self.wfile.write(outer.body)

            def log_message(self, *args):
                pass

        self.server = HTTPServer(("127.0.0.1", 0), Handler)
        self.thread = threading.Thread(target=self.server.serve_forever, daemon=True)
        self.thread.start()

    @property
    def url(self):
        return f"http://127.0.0.1:{self.server.server_port}"

    def close(self):
        self.server.shutdown()
        self.server.server_close()


class World:
    def __init__(self):
        self._tmp = tempfile.TemporaryDirectory(prefix="wnmh-capture-")
        self.root = pathlib.Path(self._tmp.name).resolve()
        self.files = {}
        self.dirs = []
        self.mtimes = {}
        self.env = {}
        self.argv = []
        self.store = None

    def file(self, rel, content):
        self.files[rel] = content

    def home_file(self, rel, content):
        self.files["home/" + rel] = content

    def event(self, *lines):
        existing = self.files.get("home/.claude/state/attention/events.events.jsonl", "")
        joined = "".join(json.dumps(line) + "\n" for line in lines)
        self.files["home/.claude/state/attention/events.events.jsonl"] = existing + joined

    def task(self, rel, body):
        self.home_file("Documents/Obsidian/private-personal/" + rel + ".md", body)

    def panes(self, *entries):
        self.file("wezterm-list.json", json.dumps(
            [{"pane_id": pane_id, "title": title} for pane_id, title in entries]) + "\n")

    def gettext(self, pane, text):
        self.file(f"gettext/{pane}.txt", text)

    def run(self):
        for rel in self.dirs:
            (self.root / rel).mkdir(parents=True, exist_ok=True)
        for rel, content in {**SETUP_FILES, **self.files}.items():
            path = self.root / rel
            path.parent.mkdir(parents=True, exist_ok=True)
            path.write_text(content.replace("<ROOT>", str(self.root)), encoding="utf-8")
            if rel.startswith("bin/"):
                os.chmod(path, 0o755)
        now = __import__("time").time()
        for rel, offset in self.mtimes.items():
            path = self.root / rel
            os.utime(path, (now + offset, now + offset))
        env = {
            "HOME": str(self.root / "home"),
            "FIXTURE_ROOT": str(self.root),
            "PATH": str(self.root / "bin") + ":/usr/bin:/bin",
            "TZ": "UTC",
            "LC_ALL": "C.UTF-8",
            "PYTHONIOENCODING": "utf-8",
            "ATTENTION_POSTED_CLOSER_TTL": "1000000000000",
        }
        server = None
        if self.store is not None:
            server = StoreServer(self.store["status"], self.store["body"])
            env["ATTENTION_STORE_URL"] = server.url
            env["ATTENTION_STORE_TIMEOUT"] = "2"
        else:
            env["ATTENTION_STORE_URL"] = "http://127.0.0.1:1"
            env["ATTENTION_STORE_TIMEOUT"] = "0.2"
        for key, value in self.env.items():
            env[key] = value.replace("<ROOT>", str(self.root))
        argv = [a.replace("<ROOT>", str(self.root)) for a in self.argv]
        try:
            proc = subprocess.run(
                [sys.executable, str(SCRIPT)] + argv,
                capture_output=True,
                text=True,
                check=False,
                cwd=str(self.root),
                env=env,
                timeout=60,
            )
        finally:
            if server is not None:
                server.close()
        roots = sorted({str(self.root), os.path.realpath(str(self.root))}, key=len, reverse=True)

        def scrub(text):
            for value in roots:
                text = text.replace(value, "<ROOT>")
            return text.replace("who-needs-my-help" + ".py", "who-needs-my-help")

        fixture_env = {
            "HOME": "<ROOT>/home",
            "FIXTURE_ROOT": "<ROOT>",
            "PATH": "<ROOT>/bin:/usr/bin:/bin",
            "TZ": "UTC",
            "LC_ALL": "C.UTF-8",
            "PYTHONIOENCODING": "utf-8",
            "ATTENTION_POSTED_CLOSER_TTL": "1000000000000",
        }
        if self.store is not None:
            fixture_env["ATTENTION_STORE_URL"] = "<STORE>"
            fixture_env["ATTENTION_STORE_TIMEOUT"] = "2"
        else:
            fixture_env["ATTENTION_STORE_URL"] = "http://127.0.0.1:1"
            fixture_env["ATTENTION_STORE_TIMEOUT"] = "0.2"
        for key, value in self.env.items():
            fixture_env[key] = value
        result = {
            "argv": self.argv,
            "env": fixture_env,
            "files": self.files,
            "dirs": self.dirs,
            "mtimes": self.mtimes,
            "stdout": scrub(proc.stdout),
            "stderr": scrub(proc.stderr),
            "exit": proc.returncode,
        }
        if self.store is not None:
            result["store"] = self.store
        self._tmp.cleanup()
        return result


def make_case(name, build):
    world = World()
    build(world)
    case = world.run()
    case["name"] = name
    return case


CASES = []


def add(name, build):
    CASES.append(make_case(name, build))


# --- CLI surface -------------------------------------------------------------

def cli_empty(w):
    w.panes()


add("help-long", lambda w: (w.argv.append("--help"),))
add("help-short", lambda w: (w.argv.append("-h"),))
add("help-abbrev", lambda w: (w.argv.append("--h"),))
add("usage-missing-value", lambda w: (w.argv.append("--stuck-min"),))
add("usage-invalid-int", lambda w: (w.argv.extend(["--stuck-min", "abc"]),))
add("usage-unknown", lambda w: (w.argv.append("--unknown"),))
add("usage-extra", lambda w: (w.argv.extend(["--stuck-min", "5", "extra"]),))
add("usage-double-dash", lambda w: (w.argv.extend(["--", "--help"]),))


def build_abbrev(w):
    w.argv = ["--stu", "5"]
    w.panes((101, "Alpha Worker"))
    w.home_file(".claude/sessions/1.json", registry_record("s-a", "waiting", "Alpha Worker"))
    w.home_file(".claude/projects/proj/s-a.jsonl", transcript("👤 You: approve: run it"))
    w.event(session_line("s-a", 101, "question", "approve: run it"))


add("stuck-min-abbrev", build_abbrev)


def build_wezterm_fail(w):
    w.env["FIXTURE_WEZTERM_FAIL"] = "1"


add("wezterm-unreadable", build_wezterm_fail)


# --- store fallback, two-channel parked, gate classes ------------------------

CLOSER_A = "pick — 1. spawn a ready-to-start worker for the remaining SC · 2. hold"
CLOSER_B = "pick — 1. re-apply the idempotent guard and measure its firing rate · 2. abandon"
CLOSER_C = "pick — 1. take the alpha approach to the schema split · 2. take beta"
CLOSER_D = "you run: `cd /tmp/w && make apply` — reply `applied`"
CLOSER_E = "approve: trade-close the funded account position — TDR field is open"
CLOSER_CLOCK = "later (on 2026-10-20): re-arm the watch and re-sweep\n⏰ Ends: the guard landing (watch, ~12:00)"


def build_gate_classes(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((101, "Alpha Worker"), (102, "Bravo Worker"), (103, "Charlie Worker"),
            (104, "Delta Worker"), (105, "Echo Worker"), (106, "Kilo Worker"))
    w.task("25 Tasks/A item", "# Tasks\n- [ ] hold\n")
    w.task("25 Tasks/B item", "# Tasks\n- [ ] re-apply the idempotent guard and measure its firing rate\n")
    w.task("25 Tasks/C item", "# Tasks\n- [ ] something else entirely\n")
    w.task("25 Tasks/D item", "# Tasks\n- [ ] run the deploy\n")
    w.task("25 Tasks/E item", "# Tasks\n- [ ] ack the TDR\n")
    items = [
        ("s-a", 101, "Alpha Worker", CLOSER_A, "25 Tasks/A item", 1001),
        ("s-b", 102, "Bravo Worker", CLOSER_B, "25 Tasks/B item", 1002),
        ("s-c", 103, "Charlie Worker", CLOSER_C, "25 Tasks/C item", 1003),
        ("s-d", 104, "Delta Worker", CLOSER_D, "25 Tasks/D item", 1004),
        ("s-e", 105, "Echo Worker", CLOSER_E, "25 Tasks/E item", 1005),
        ("s-k", 106, "Kilo Worker", CLOSER_CLOCK, "25 Tasks/C item", 1006),
    ]
    for sid, pane, name, closer, task, ts in items:
        w.home_file(f".claude/sessions/{pane}.json", registry_record(sid, "waiting", name, pid=999000 + pane))
        w.home_file(f".claude/projects/proj/{sid}.jsonl", transcript(block(closer, task)))
        w.event(session_line(sid, pane, "question", closer, ts=ts))
    w.home_file(".claude/state/who-needs-me/causes.json", json.dumps({
        "version": 1, "days": {}, "counts": {"awaiting-operator": 3, "unknown": 1},
        "owners": {}}))


add("gate-classes", build_gate_classes)


def build_two_channel(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((200, "Busy Worker"), (201, "Idle Ask"), (202, "Idle Nothing"),
            (203, "Shell Ask"), (204, "Shell Clock"), (205, "Shell Moved"),
            (206, "Shell Prose"), (207, "Shell Nothing"), (208, "Busy Moved"),
            (209, "Busy No Transcript"))
    w.home_file(".claude/sessions/200.json", registry_record("s-busy", "busy", "Busy Worker", pid=999200))
    w.home_file(".claude/sessions/201.json", registry_record("s-ask", "idle", "Idle Ask", pid=999201))
    w.home_file(".claude/sessions/202.json", registry_record("s-nothing", "idle", "Idle Nothing", pid=999202))
    w.home_file(".claude/sessions/203.json", registry_record("s-sa", "shell", "Shell Ask", pid=999203))
    w.home_file(".claude/sessions/204.json", registry_record("s-sc", "shell", "Shell Clock", pid=999204))
    w.home_file(".claude/sessions/205.json", registry_record("s-sm", "shell", "Shell Moved", pid=999205))
    w.home_file(".claude/sessions/206.json", registry_record("s-sp", "shell", "Shell Prose", pid=999206))
    w.home_file(".claude/sessions/207.json", registry_record("s-sn", "shell", "Shell Nothing", pid=999207))
    w.home_file(".claude/sessions/208.json", registry_record("s-bm", "busy", "Busy Moved", pid=999208))
    w.home_file(".claude/sessions/209.json", registry_record("s-bn", "busy", "Busy No Transcript", pid=999209))
    w.home_file(".claude/projects/proj/s-busy.jsonl", transcript("👤 You: approve: do the thing now"))
    w.home_file(".claude/projects/proj/s-ask.jsonl", transcript("👤 You: approve: do the thing now"))
    w.home_file(".claude/projects/proj/s-nothing.jsonl", transcript("👤 You: nothing"))
    w.home_file(".claude/projects/proj/s-sa.jsonl", transcript("👤 You: approve: restart vault-ui in the background"))
    w.home_file(".claude/projects/proj/s-sc.jsonl", transcript("👤 You: later (on 2026-10-20): re-arm"))
    w.home_file(".claude/projects/proj/s-sm.jsonl",
                transcript("👤 You: approve: restart vault-ui in the background") +
                json.dumps({"type": "user", "message": {"content": []}}) + "\n")
    w.home_file(".claude/projects/proj/s-sp.jsonl", transcript("👤 You: Session left open, no files touched."))
    w.home_file(".claude/projects/proj/s-sn.jsonl", transcript("👤 You: nothing"))
    w.home_file(".claude/projects/proj/s-bm.jsonl",
                transcript("👤 You: approve: restart vault-ui in the background") +
                json.dumps({"type": "user", "message": {"content": []}}) + "\n")
    for sid, pane, closer, ts in [
        ("s-busy", 200, "approve: do the thing now", 2001),
        ("s-ask", 201, "approve: do the thing now", 2002),
        ("s-nothing", 202, "nothing", 2003),
        ("s-sa", 203, "approve: restart vault-ui in the background", 2004),
        ("s-sc", 204, "later (on 2026-10-20): re-arm", 2005),
        ("s-sm", 205, "approve: restart vault-ui in the background", 2006),
        ("s-sp", 206, "Session left open, no files touched.", 2007),
        ("s-sn", 207, "nothing", 2008),
        ("s-bm", 208, "approve: restart vault-ui in the background", 2009),
        ("s-bn", 209, "approve: restart vault-ui in the background", 2010),
    ]:
        w.event(session_line(sid, pane, "question", closer, ts=ts))


add("two-channel-parked", build_two_channel)


def build_state_labels(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((301, "Busy Worker"), (302, "Done Worker"), (303, "Declared Done"),
            (304, "Bare Shell"), (305, "Declared Working"), (306, "Idle Quiet"),
            (307, "Peer Restate"), (308, "Cap Manager"), (309, "Ask Rule"),
            (310, "Modal Question"), (311, "Watcher Reply"), (312, "No Verb"),
            (313, "Unreadable"), (314, "No Signal"), (315, "Closed Task"),
            (316, "Declared Closed"), (317, "Cap Unclassified"), (318, "Declared Waiting"))
    w.task("25 Tasks/Done", "---\nstatus: completed\n---\n# Tasks\n- [ ] x\n")
    w.task("25 Tasks/Open", "---\nstatus: in_progress\n---\n# Tasks\n- [ ] x\n")
    records = [
        ("s-busy", 301, "busy", "Busy Worker", "question", "working now", None, None),
        ("s-done", 302, "idle", "Done Worker", "question", "done", "25 Tasks/Done", None),
        ("s-dd", 303, "idle", "Declared Done", "question", "finished", "25 Tasks/Open", "⚪ DONE"),
        ("s-bs", 304, "shell", "Bare Shell", "idle", "", None, None),
        ("s-dw", 305, "idle", "Declared Working", "idle", "", None, "🟢 ACTIVE"),
        ("s-iq", 306, "idle", "Idle Quiet", "idle", "", None, None),
        ("s-peer", 307, "waiting", "Peer Restate", "question", "approval in pane 301 is yours", None, None),
        ("s-cap", 308, "waiting", "Cap Manager", "question", "pick — 1. wait · 2. skip", None, None),
        ("s-askrule", 309, "waiting", "Ask Rule", "permission", "run this command", None, None),
        ("s-modal", 310, "waiting", "Modal Question", "question", "which one", None, None),
        ("s-wrep", 311, "waiting", "Watcher Reply", "question", "waiting for answer", None, None),
        ("s-noverb", 312, "waiting", "No Verb", "permission", "some prose without a verb", None, None),
        ("s-unread", 313, "waiting", "Unreadable", "idle", "", None, None),
        ("s-nosig", 314, "waiting", "No Signal", "idle", "", None, None),
        ("s-closed", 315, "idle", "Closed Task", "idle", "nothing", "25 Tasks/Done", None),
        ("s-dclosed", 316, "idle", "Declared Closed", "idle", "nothing", None, "⚪ DONE"),
        ("s-capu", 317, "waiting", "Cap Unclassified", "idle", "", None, None),
        ("s-dwait", 318, "waiting", "Declared Waiting", "question", "nothing", None, "🟡 WAITING"),
    ]
    for sid, pane, status, name, kind, detail, task, declared in records:
        w.home_file(f".claude/sessions/{pane}.json", registry_record(sid, status, name, pid=999300 + pane))
    w.home_file(".claude/projects/proj/s-busy.jsonl", transcript("👤 You: working now"))
    w.home_file(".claude/projects/proj/s-done.jsonl", transcript(block("done", "25 Tasks/Done")))
    w.home_file(".claude/projects/proj/s-dd.jsonl", transcript(block("finished", "25 Tasks/Open")))
    w.home_file(".claude/projects/proj/s-dw.jsonl", transcript("🟢 ACTIVE\n👤 You: nothing"))
    w.home_file(".claude/projects/proj/s-peer.jsonl", transcript("👤 You: approval in pane 301 is yours"))
    w.home_file(".claude/projects/proj/s-cap.jsonl", transcript(
        "maxConcurrentHard reached\n" + block("pick — 1. wait · 2. skip")))
    w.home_file(".claude/projects/proj/s-askrule.jsonl", transcript("👤 You: run this command"))
    w.home_file(".claude/projects/proj/s-modal.jsonl", transcript("👤 You: which one"))
    w.home_file(".claude/projects/proj/s-wrep.jsonl", transcript(
        "👤 You: waiting for answer\n⏰ Ends: `your reply` — I run the commands"))
    w.home_file(".claude/projects/proj/s-noverb.jsonl", transcript("👤 You: some prose without a verb"))
    w.home_file(".claude/projects/proj/s-nosig.jsonl", transcript("just some text"))
    w.home_file(".claude/projects/proj/s-closed.jsonl", transcript(block("nothing", "25 Tasks/Done")))
    w.home_file(".claude/projects/proj/s-dclosed.jsonl", transcript("⚪ DONE\n👤 You: nothing"))
    w.home_file(".claude/projects/proj/s-capu.jsonl", transcript("maxConcurrentHard reached\njust prose"))
    w.home_file(".claude/projects/proj/s-dwait.jsonl", transcript(
        "🟡 WAITING\n👤 You: nothing\n⏰ Ends: the guard landing"))
    for sid, pane, status, name, kind, detail, task, declared in records:
        role = "manager" if sid in ("s-cap", "s-capu") else None
        ts = 3000 + pane
        line = session_line(sid, pane, kind, detail, ts=ts, role=role)
        w.event(line)
    w.gettext(309, "Esc to cancel · Tab to amend\n")
    w.gettext(310, "Enter to select · ↑/↓ to navigate\n")
    w.home_file(".claude/state/who-needs-me/causes.json", json.dumps(
        {"version": 1, "days": {}, "counts": {"waiting-on-task": 2, "unknown": 5}, "owners": {}}))


add("state-labels", build_state_labels)


def build_managers(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((401, "Fleet Manager"), (402, "Alpha Manager"), (403, "Beta Manager"),
            (404, "Delta Manager"), (405, "Some Worker"), (406, "Zeta Manager"),
            (407, "Gamma Manager"), (408, "Epsilon Manager"))
    w.task("25 Tasks/M1", "# Tasks\n- [ ] finish the census of parked panes\n- [ ] write it up\n")
    w.task("25 Tasks/M2", "# Tasks\n- [ ] land the ordering fix\n")
    w.task("24 Goals/Alpha Goal",
           "# Success Criteria\n- [x] SC1: already met\n"
           "- [ ] SC2: the census of parked panes is complete\n"
           "# Tasks\n- [ ] a later row that must not win\n")
    w.task("23 Topics/Beta Topic", "# Tasks\n- [ ] the topic's next open row\n")
    w.task("24 Goals/Long Goal", "# Tasks\n- [ ] " + "x" * 400 + "\n")
    w.home_file(".claude/state/worker-manager/m9.json", json.dumps(
        {"subject": "Alpha Goal", "vault": "private-personal", "branch": "goal"}))
    w.home_file(".claude/state/worker-manager/m10.json", json.dumps(
        {"subject": "Alpha Goal", "vault": "Private-Personal", "branch": "goal"}))
    w.home_file(".claude/state/worker-manager/m11.json", json.dumps(
        {"subject": "A Goal That Was Renamed Away", "vault": "private-personal", "branch": "goal"}))
    w.home_file(".claude/state/worker-manager/m12.json", json.dumps(
        {"subject": "Beta Topic", "vault": "private-personal", "branch": "topic"}))
    w.home_file(".claude/state/worker-manager/m13.json", json.dumps(
        {"subject": "Long Goal", "vault": "private-personal", "branch": "goal"}))
    w.home_file(".claude/state/worker-manager/w9.json", json.dumps(
        {"subject": "Alpha Goal", "vault": "private-personal", "branch": "goal"}))
    w.home_file(".claude/sessions/401.json", registry_record("m1", "waiting", "Fleet Manager", pid=999401))
    w.home_file(".claude/sessions/402.json", registry_record("m2", "waiting", "Alpha Manager", pid=999402))
    w.home_file(".claude/sessions/403.json", registry_record("m9", "waiting", "Beta Manager", pid=999403))
    w.home_file(".claude/sessions/404.json", registry_record("m12", "waiting", "Delta Manager", pid=999404))
    w.home_file(".claude/sessions/405.json", registry_record("w1", "waiting", "Some Worker", pid=999405))
    w.home_file(".claude/sessions/406.json", registry_record("m10", "waiting", "Zeta Manager", pid=999406))
    w.home_file(".claude/sessions/407.json", registry_record("m11", "waiting", "Gamma Manager", pid=999407))
    w.home_file(".claude/sessions/408.json", registry_record("m13", "waiting", "Epsilon Manager", pid=999408))
    w.home_file(".claude/projects/proj/m1.jsonl", transcript(
        block("pick — 1. wait for the guard to land · 2. skip it", "25 Tasks/M1")))
    w.home_file(".claude/projects/proj/m2.jsonl", transcript(
        block("you run: `make apply` — reply `applied`", "25 Tasks/M2")))
    w.home_file(".claude/projects/proj/m9.jsonl", transcript("👤 You: pick — 1. keep going · 2. stop"))
    w.home_file(".claude/projects/proj/m12.jsonl", transcript("👤 You: pick — 1. keep going · 2. stop"))
    w.home_file(".claude/projects/proj/w1.jsonl", transcript(
        block("pick — 1. take the alpha approach to the schema split · 2. beta", "25 Tasks/M2")))
    w.home_file(".claude/projects/proj/m10.jsonl", transcript("👤 You: pick — 1. keep going · 2. stop"))
    w.home_file(".claude/projects/proj/m11.jsonl", transcript(
        block("pick — 1. keep going · 2. stop", "25 Tasks/Gone")))
    w.task("25 Tasks/Gone", "# Tasks\n- [ ] the task's own next row\n")
    w.home_file(".claude/projects/proj/m13.jsonl", transcript("👤 You: pick — 1. keep going · 2. stop"))
    w.event(
        session_line("m1", 401, "question", "pick — 1. wait for the guard to land · 2. skip it", ts=4001, role="manager"),
        session_line("m2", 402, "question", "you run: `make apply` — reply `applied`", ts=4002),
        session_line("m9", 403, "question", "pick — 1. keep going · 2. stop", ts=4003),
        session_line("m12", 404, "question", "pick — 1. keep going · 2. stop", ts=4004),
        session_line("w1", 405, "question", "pick — 1. take the alpha approach to the schema split · 2. beta", ts=4005),
        session_line("m10", 406, "question", "pick — 1. keep going · 2. stop", ts=4006),
        session_line("m11", 407, "question", "pick — 1. keep going · 2. stop", ts=4007),
        session_line("m13", 408, "question", "pick — 1. keep going · 2. stop", ts=4008),
    )


add("managers-subject", build_managers)


def build_ordering(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((501, "Prod Item"), (502, "Plain Item"), (503, "Short Option"))
    w.task("25 Tasks/Prod",
           "# Tasks\n- [ ] ⚠️ production-touching — `make apply`\n- [ ] verify\n")
    w.task("25 Tasks/Plain", "# Tasks\n- [ ] verify the thing\n")
    w.task("25 Tasks/Short", "# Tasks\n- [ ] do it\n")
    w.home_file(".claude/sessions/501.json", registry_record("p1", "waiting", "Prod Item", pid=999501))
    w.home_file(".claude/sessions/502.json", registry_record("p2", "waiting", "Plain Item", pid=999502))
    w.home_file(".claude/sessions/503.json", registry_record("p3", "waiting", "Short Option", pid=999503))
    w.home_file(".claude/projects/proj/p1.jsonl", transcript(
        block("you run: `make apply` — reply `applied`", "25 Tasks/Prod")))
    w.home_file(".claude/projects/proj/p2.jsonl", transcript(
        block("pick — 1. take the alpha approach to the schema split · 2. take beta", "25 Tasks/Plain")))
    w.home_file(".claude/projects/proj/p3.jsonl", transcript(
        block("pick — 1. do it · 2. skip", "25 Tasks/Short")))
    w.event(
        session_line("p1", 501, "question", "you run: `make apply` — reply `applied`", ts=5001),
        session_line("p2", 502, "question", "pick — 1. take the alpha approach to the schema split · 2. take beta", ts=5002),
        session_line("p3", 503, "question", "pick — 1. do it · 2. skip", ts=5003),
    )


add("ordering-flags", build_ordering)


def build_store_success(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((601, "Store Worker"), (602, "Goal Carded"), (603, "Idle Store"),
            (604, "Stale Vouched"), (605, "Uncarded Worker"), (606, "Expired Worker"))
    w.store = {"status": 200, "body": json.dumps([
        store_item("store-1", "s-store", payload="approve: store thing", dedup_key="ev-1"),
        store_item("store-2", "s-goal", payload="approve: goal thing", dedup_key="ev-2", target="goal:Alpha"),
        store_item("store-3", "s-ack", mechanism="ack", payload="ack", dedup_key="ev-3"),
        store_item("store-4", "s-msg", mechanism="message", payload="which option?", dedup_key="ev-4", target=""),
        store_item("store-5", "s-idle", mechanism="message", payload="idle?",
                   state="open", dedup_key="ev-5", target=None),
        store_item("store-6", "s-stale", payload="approve: stale vouched", dedup_key="ev-6"),
    ])}
    w.home_file(".claude/sessions/601.json", registry_record("s-store", "waiting", "Store Worker", pid=999601))
    w.home_file(".claude/sessions/602.json", registry_record("s-goal", "waiting", "Goal Carded", pid=999602))
    w.home_file(".claude/sessions/603.json", registry_record("s-idle", "waiting", "Idle Store", pid=999603))
    w.home_file(".claude/sessions/605.json", registry_record("s-uncarded", "waiting", "Uncarded Worker", pid=999605))
    w.home_file(".claude/sessions/606.json", registry_record("s-expired", "waiting", "Expired Worker", pid=999606))
    w.home_file(".claude/state/attention-watcher/enriched/s-store.json",
                json.dumps({"session_name": "Enriched Worker"}))
    w.home_file(".claude/projects/proj/s-store.jsonl", transcript("👤 You: approve: store thing"))
    w.home_file(".claude/projects/proj/s-stale.jsonl", transcript("👤 You: approve: stale vouched"))
    w.home_file(".claude/projects/proj/s-uncarded.jsonl", transcript("👤 You: approve: uncarded thing"))
    w.home_file(".claude/projects/proj/s-expired.jsonl", transcript("👤 You: approve: expired thing"))
    w.home_file(".claude/state/attention/s-expired.posted.json",
                json.dumps({"ts": 1700000000, "closer": "approve: expired thing"}))
    w.mtimes["home/.claude/projects/proj/s-stale.jsonl"] = -600
    w.event(
        session_line("s-store", 601, "permission", "approve: store thing", ts=6001, extra={"item_id": "ev-1"}),
        session_line("s-goal", 602, "question", "approve: goal thing", ts=6002, extra={"item_id": "ev-2"}),
        session_line("s-idle", 603, "idle", "", ts=6003, extra={"item_id": "ev-5"}),
        session_line("s-stale", 604, "question", "approve: stale vouched", ts=6004, extra={"item_id": "ev-6"}),
    )


add("store-success", build_store_success)


def build_store_unreachable_empty(w):
    w.panes()


add("store-unreachable-empty", build_store_unreachable_empty)


def build_store_empty_success(w):
    w.store = {"status": 200, "body": "[]"}
    w.panes()


add("store-empty-success", build_store_empty_success)


def build_causes(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((701, "Recurring One"))
    w.home_file(".claude/sessions/701.json", registry_record("s-r", "waiting", "Recurring One", pid=999701))
    w.home_file(".claude/projects/proj/s-r.jsonl", transcript("👤 You: approve: run it"))
    w.event(session_line("s-r", 701, "question", "approve: run it", ts=7001))
    w.home_file(".claude/state/who-needs-me/causes.json", json.dumps({
        "version": 1, "days": {}, "counts": {
            "awaiting-operator": 2, "waiting-on-clock": 5, "unknown": 4, "cap-blocked": 1},
        "owners": {"waiting-on-clock": "Some Task"}}))


add("causes-owners", build_causes)


def build_causes_corrupt(w):
    w.panes()
    w.home_file(".claude/state/who-needs-me/causes.json", "{not json")


add("causes-corrupt", build_causes_corrupt)


def build_posted(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((801, "Expired Card"), (802, "Posted Idle"))
    w.home_file(".claude/sessions/801.json", registry_record("s-exp", "waiting", "Expired Card", pid=999801))
    w.home_file(".claude/sessions/802.json", registry_record("s-pi", "idle", "Posted Idle", pid=999802))
    w.home_file(".claude/projects/proj/s-exp.jsonl", transcript("👤 You: pick — 1. take the alpha approach · 2. beta"))
    w.home_file(".claude/projects/proj/s-pi.jsonl", transcript("👤 You: approve: already posted"))
    w.home_file(".claude/state/attention/s-exp.posted.json",
                json.dumps({"ts": 1700000000, "closer": "pick — 1. take the alpha approach · 2. beta"}))
    w.home_file(".claude/state/attention/s-pi.posted.json",
                json.dumps({"ts": 1700000000, "closer": "approve: already posted"}))
    w.event(
        session_line("s-exp", 801, "question", "pick — 1. take the alpha approach · 2. beta", ts=8001),
        session_line("s-pi", 802, "idle", "", ts=8002),
    )


add("posted-closer", build_posted)


def build_snapshot_synthetic(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.env["CLAUDE_CODE_SESSION_ID"] = "me"
    w.panes((901, "Synthetic Session"), (902, "Snapshot Session"), (903, "Own Session"))
    w.home_file(".claude/sessions/901.json", registry_record("s-syn", "idle", "Synthetic Session", pid=999901))
    w.home_file(".claude/sessions/902.json", registry_record("s-snap", "idle", "Snapshot Session", pid=999902))
    w.home_file(".claude/sessions/903.json", registry_record("me", "waiting", "Own Session", pid=999903))
    w.home_file(".claude/projects/proj/s-syn.jsonl", transcript("👤 You: approve: promoted from transcript"))
    w.home_file(".claude/state/attention/s-snap.needs.json", json.dumps(
        {"session_id": "s-snap", "pane": "902", "kind": "question",
         "detail": "approve: from snapshot", "state": "open", "ts": 9002}))
    w.home_file(".claude/state/attention/me.needs.json", json.dumps(
        {"session_id": "me", "pane": "903", "kind": "question", "detail": "mine", "state": "open", "ts": 9003}))
    w.event(session_line("me", 903, "question", "mine", ts=9003))


add("snapshot-synthetic", build_snapshot_synthetic)


def build_missing_pane(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((1001, "No Pane Worker"), (1002, "Recorded Pane"))
    w.home_file(".claude/sessions/1001.json", registry_record("s-np", "waiting", "No Pane Worker", pid=9991001))
    w.home_file(".claude/sessions/1002.json", registry_record("s-rp", "waiting", "Recorded Pane", pid=9991002))
    w.home_file(".claude/projects/proj/s-np.jsonl", transcript("👤 You: approve: resolved pane"))
    w.home_file(".claude/projects/proj/s-rp.jsonl", transcript("👤 You: approve: recorded pane"))
    w.home_file(".claude/state/attention/events.events.jsonl",
                json.dumps({"type": "open", "item_id": "ev-np", "session_id": "s-np",
                            "kind": "question", "detail": "approve: resolved pane", "ts": 10001}) + "\n" +
                json.dumps({"type": "open", "item_id": "ev-rp", "session_id": "s-rp", "pane": "1002",
                            "kind": "question", "detail": "approve: recorded pane", "ts": 10002}) + "\n")


add("resolve-missing-panes", build_missing_pane)


def build_quiet(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((1101, "Stale Quiet"), (1102, "Fresh Live"), (1103, "Vouched Stale"))
    w.home_file(".claude/sessions/1102.json", registry_record("s-fresh", "waiting", "Fresh Live", pid=9991102))
    w.home_file(".claude/projects/proj/s-stale.jsonl", transcript("👤 You: approve: stale"))
    w.home_file(".claude/projects/proj/s-fresh.jsonl", transcript("👤 You: approve: fresh"))
    w.home_file(".claude/projects/proj/s-vouch.jsonl", transcript("👤 You: approve: vouched"))
    w.mtimes["home/.claude/projects/proj/s-stale.jsonl"] = -600
    w.mtimes["home/.claude/projects/proj/s-vouch.jsonl"] = -600
    w.mtimes["home/.claude/projects/proj/s-fresh.jsonl"] = -10
    w.event(
        session_line("s-stale", 1101, "question", "approve: stale", ts=11001),
        session_line("s-fresh", 1102, "question", "approve: fresh", ts=11002),
        session_line("s-vouch", 1103, "question", "approve: vouched", ts=11003),
    )


add("quiet-sessions", build_quiet)


def build_registry_missing(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((1201, "No Registry"))
    w.home_file(".claude/projects/proj/s-nr.jsonl", transcript("👤 You: approve: no registry"))
    w.event(session_line("s-nr", 1201, "question", "approve: no registry", ts=12001))


add("registry-missing", build_registry_missing)


def build_representative(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((1301, "Multi Record"), (1302, "Closed Item"), (1303, "Prose Record"))
    w.home_file(".claude/sessions/1301.json", registry_record("s-multi", "waiting", "Multi Record", pid=9991301))
    w.home_file(".claude/sessions/1302.json", registry_record("s-closed", "waiting", "Closed Item", pid=9991302))
    w.home_file(".claude/sessions/1303.json", registry_record("s-prose", "waiting", "Prose Record", pid=9991303))
    w.home_file(".claude/projects/proj/s-multi.jsonl", transcript("👤 You: approve: newest ask"))
    w.home_file(".claude/projects/proj/s-closed.jsonl", transcript("👤 You: approve: closed item"))
    w.home_file(".claude/projects/proj/s-prose.jsonl", transcript("👤 You: approve: prose record"))
    w.event(
        session_line("s-multi", 1301, "question", "old ask", ts=13001),
        session_line("s-multi", 1301, "permission", "approve: newest ask", ts=13002),
        session_line("s-closed", 1302, "question", "approve: closed item", ts=13003, state="answered"),
        session_line("s-closed", 1302, "question", "approve: closed item", ts=13004, state="open"),
        session_line("s-prose", 1303, "question", "approve: prose record", ts=13005),
    )


add("representative", build_representative)


def build_watcher_reply(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((1401, "Watcher Reply"), (1402, "Nothing Machine"), (1403, "Nothing Declared"))
    for sid, pane, name, status in [
        ("s-wr", 1401, "Watcher Reply", "waiting"),
        ("s-nm", 1402, "Nothing Machine", "waiting"),
        ("s-nd", 1403, "Nothing Declared", "waiting"),
    ]:
        w.home_file(f".claude/sessions/{pane}.json", registry_record(sid, status, name, pid=9991400 + pane))
    w.home_file(".claude/projects/proj/s-wr.jsonl", transcript(
        "👤 You: review: check it\n⏰ Ends: `your reply` — I run the commands"))
    w.home_file(".claude/projects/proj/s-nm.jsonl", transcript(
        "👤 You: nothing\n⏰ Ends: the guard landing (watch, ~12:00)\n  ETA: ~12:00"))
    w.home_file(".claude/projects/proj/s-nd.jsonl", transcript(
        "🟢 ACTIVE\n👤 You: nothing\n⏰ Ends: the guard landing"))
    w.event(
        session_line("s-wr", 1401, "question", "review: check it", ts=14001),
        session_line("s-nm", 1402, "question", "nothing", ts=14002),
        session_line("s-nd", 1403, "question", "nothing", ts=14003),
    )


add("watcher-reply", build_watcher_reply)


def build_shape_permission(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((1501, "Permission Shape"))
    w.home_file(".claude/sessions/1501.json", registry_record("s-perm", "waiting", "Permission Shape", pid=9991501))
    w.home_file(".claude/projects/proj/s-perm.jsonl", transcript("👤 You: review: approve this"))
    w.gettext(1501, "Esc to cancel · Tab to amend\n")
    w.event(session_line("s-perm", 1501, "question", "review: approve this", ts=15001))


add("shape-permission", build_shape_permission)


def build_close_gate(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((1601, "Close Gate"), (1602, "Reapable"))
    w.task("25 Tasks/Finished", "---\nstatus: completed\n---\n# Tasks\n- [x] done\n")
    w.home_file(".claude/sessions/1601.json", registry_record("s-cg", "waiting", "Close Gate", pid=9991601))
    w.home_file(".claude/sessions/1602.json", registry_record("s-reap", "waiting", "Reapable", pid=9991602))
    w.home_file(".claude/projects/proj/s-cg.jsonl", transcript("👤 You: approve: /vault-cli:session-close"))
    w.home_file(".claude/projects/proj/s-reap.jsonl", transcript(
        block("pick — 1. /vault-cli:session-close · 2. hold", "25 Tasks/Finished")))
    w.event(
        session_line("s-cg", 1601, "question", "approve: /vault-cli:session-close", ts=16001),
        session_line("s-reap", 1602, "question", "pick — 1. /vault-cli:session-close · 2. hold", ts=16002),
    )


add("close-gate", build_close_gate)


def build_long_names(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    long_name = "A" * 60
    w.panes((1701, long_name), (1702, "Punctuated Name"))
    w.home_file(".claude/sessions/1701.json", registry_record("s-long", "waiting", long_name, pid=9991701))
    w.home_file(".claude/sessions/1702.json", registry_record("s-punc", "waiting", "◐ Punctuated Name", pid=9991702))
    w.home_file(".claude/projects/proj/s-long.jsonl", transcript("👤 You: approve: long"))
    w.home_file(".claude/projects/proj/s-punc.jsonl", transcript("👤 You: approve: punc"))
    w.event(
        session_line("s-long", 1701, "question", "approve: long", ts=17001),
        session_line("s-punc", 1702, "question", "approve: punc", ts=17002),
    )


add("long-names", build_long_names)


def build_store_error(w):
    w.panes((1801, "Fallback Worker"))
    w.store = {"status": 500, "body": "boom"}
    w.home_file(".claude/sessions/1801.json", registry_record("s-fb", "waiting", "Fallback Worker", pid=9991801))
    w.home_file(".claude/projects/proj/s-fb.jsonl", transcript("👤 You: approve: fallback"))
    w.event(session_line("s-fb", 1801, "question", "approve: fallback", ts=18001))


add("store-error-fallback", build_store_error)


def build_jump_fallback(w):
    w.panes((1901, "No Jump Shaper"))
    w.home_file(".claude/sessions/1901.json", registry_record("s-jf", "waiting", "No Jump Shaper", pid=9991901))
    w.home_file(".claude/projects/proj/s-jf.jsonl", transcript("👤 You: approve: jump fallback"))
    w.event(session_line("s-jf", 1901, "question", "approve: jump fallback", ts=19001))


add("jump-fallback", build_jump_fallback)


def build_missing_task(w):
    w.env["FIXTURE_JUMP_OK"] = "1"
    w.panes((2001, "Missing Task"))
    w.home_file(".claude/sessions/2001.json", registry_record("s-mt", "waiting", "Missing Task", pid=9992001))
    w.home_file(".claude/projects/proj/s-mt.jsonl", transcript(
        block("approve: missing task", "25 Tasks/Does Not Exist")))
    w.event(session_line("s-mt", 2001, "question", "approve: missing task", ts=20001))


add("missing-task", build_missing_task)


def main():
    if not SCRIPT.is_file():
        raise SystemExit(f"capture: {SCRIPT} does not exist")
    fixture = {"setup_files": SETUP_FILES, "cases": CASES}
    OUT.write_text(json.dumps(fixture, indent=2, sort_keys=True) + "\n", encoding="utf-8")
    print(f"wrote {OUT} with {len(CASES)} cases")


if __name__ == "__main__":
    main()
