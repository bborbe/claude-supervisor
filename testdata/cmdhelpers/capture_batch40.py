#!/usr/bin/env python3
"""Capture the parity fixture for `round-detectors` from the Python before the Go port."""
import contextlib, importlib.util, io, json, os, pathlib, sys, tempfile
HERE = pathlib.Path(__file__).resolve().parent; SCRIPT = HERE.parent.parent / "scripts" / "round-detectors.py"
spec = importlib.util.spec_from_file_location("round_detectors", str(SCRIPT)); rd = importlib.util.module_from_spec(spec); spec.loader.exec_module(rd)
SID_A = "aaaaaaaa-0000-0000-0000-000000000001"; SID_B = "bbbbbbbb-0000-0000-0000-000000000002"; SID_C = "cccccccc-0000-0000-0000-000000000003"
TASK = "Some Blocked Subject"
def rec(text): return json.dumps({"type": "assistant", "timestamp": "2026-11-12T12:00:00Z", "message": {"content": [{"type": "text", "text": text}]}}) + "\n"
def doc(*sids, task=TASK): return json.dumps({sid: {"name": "name-" + sid[:4], "task_file": f"/v/25 Tasks/{task}.md"} for sid in sids})
def transcript(sid, text): return {"projects/p/" + sid + ".jsonl": rec(text)}
CASES = [
    {"name": "no transcript is unreadable", "stdin": doc(SID_A)},
    {"name": "a session with no closer is skipped", "stdin": doc(SID_A), "files": transcript(SID_A, "no panel here")},
    {"name": "a card-less waiting closer is NO-CARD", "stdin": doc(SID_A), "files": transcript(SID_A, "👤 You: pick — 1. wait · 2. re-run"), "ask": {SID_A: "NO-CARD\tno live card"}},
    {"name": "a carded waiting closer counts carded", "stdin": doc(SID_A), "files": transcript(SID_A, "👤 You: pick — 1. wait · 2. re-run"), "ask": {SID_A: "CARD\tcard 1"}},
    {"name": "an unknown ask verdict is UNKNOWN", "stdin": doc(SID_A), "files": transcript(SID_A, "👤 You: pick — 1. wait"), "ask": {SID_A: "UNKNOWN\tstore unreadable"}},
    {"name": "a routine closer is not an ask", "stdin": doc(SID_A), "files": transcript(SID_A, "👤 You: nothing — I continue")},
    {"name": "an ownerless blocked row names the manager", "stdin": doc(SID_A), "files": transcript(SID_A, "🔴 BLOCKED · the build is red\n👤 You: waiting on the build"), "managers": {TASK: ["Topic Manager", "chain"]}},
    {"name": "a card id in the blocked row needs no routing", "stdin": doc(SID_A), "files": transcript(SID_A, "🔴 BLOCKED · x\n👤 You: waiting on " + "7e55adaf" * 4), "managers": {TASK: ["Topic Manager", "chain"]}},
    {"name": "an Ends observable needs no routing", "held_out": True, "stdin": doc(SID_A), "files": transcript(SID_A, "🔴 BLOCKED · x\n👤 You: waiting\n⏰ Ends: CI green"), "managers": {TASK: ["Topic Manager", "chain"]}},
    {"name": "a chain error narrows to UNKNOWN", "stdin": doc(SID_A), "files": transcript(SID_A, "🔴 BLOCKED · x\n👤 You: waiting on the build"), "resolve_error": "chain down"},
    {"name": "a missing manager title is UNKNOWN", "stdin": doc(SID_A), "files": transcript(SID_A, "🔴 BLOCKED · x\n👤 You: waiting on the build"), "managers": {}},
    {"name": "a blank manager is UNKNOWN", "stdin": doc(SID_A), "files": transcript(SID_A, "🔴 BLOCKED · x\n👤 You: waiting on the build"), "managers": {TASK: ["", "chain"]}},
    {"name": "mixed rows classify independently", "stdin": doc(SID_A, SID_B, SID_C), "files": {**transcript(SID_A, "👤 You: pick — 1. wait"), **transcript(SID_B, "🔴 BLOCKED · x\n👤 You: waiting on the build"), **transcript(SID_C, "no panel here")}, "ask": {SID_A: "NO-CARD\tno live card"}, "managers": {TASK: ["Topic Manager", "chain"]}},
    {"name": "the sessions wrapper shape is accepted", "stdin": json.dumps({"sessions": json.loads(doc(SID_A))})},
    {"name": "a non-object sessions wrapper exits 2", "stdin": json.dumps({"sessions": []})},
    {"name": "a non-object document exits 2", "stdin": "[]"},
    {"name": "--help prints parser help", "argv": ["--help"]},
]
def run_case(index, case):
    root = pathlib.Path(tempfile.mkdtemp())
    for rel, content in case.get("files", {}).items():
        p = root / rel; p.parent.mkdir(parents=True, exist_ok=True); p.write_text(content, encoding="utf-8")
    ask_map = case.get("ask", {}); ask_path = root / "ask.json"; ask_path.write_text(json.dumps(ask_map))
    stub = root / "ask_stub.py"
    stub.write_text("#!/usr/bin/env python3\nimport json,os,sys\nm=json.load(open(os.environ['ASK_STUB_MAP']))\ns=sys.argv[sys.argv.index('--session')+1]\nv=m.get(s)\nif not v or v=='FAIL': sys.exit(1)\nprint(v)\n")
    stub.chmod(0o755)
    managers = case.get("managers"); resolve_error = case.get("resolve_error")
    class FakeEsc:
        @staticmethod
        def resolve_many(titles):
            if resolve_error is not None: raise RuntimeError(resolve_error)
            return {t: tuple(managers.get(t, ("", "chain"))) for t in titles} if managers is not None else None
    saved_load = rd._load
    def fake_load(filename, module_name):
        if filename == "escalation-manager.py": return FakeEsc
        return saved_load(filename, module_name)
    rd._load = fake_load
    wnm = saved_load("who-needs-me.py", "who_needs_me"); saved_projects = wnm.PROJECTS_DIR; wnm.PROJECTS_DIR = str(root / "projects")
    if hasattr(wnm, "_PATH_CACHE"): wnm._PATH_CACHE.clear()
    env_saved = {k: os.environ.get(k) for k in ("PROJECTS_DIR", "OPERATOR_ASK_CARD_BIN", "ASK_STUB_MAP")}
    os.environ["PROJECTS_DIR"] = str(root / "projects"); os.environ["OPERATOR_ASK_CARD_BIN"] = str(stub); os.environ["ASK_STUB_MAP"] = str(ask_path)
    argv = case.get("argv", []); stdin_text = case.get("stdin", "")
    saved_stdin = sys.stdin; saved_argv = list(sys.argv); sys.argv = ["round-detectors.py"]; sys.stdin = io.StringIO(stdin_text)
    stdout, stderr = io.StringIO(), io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            try: code = rd.main(argv)
            except SystemExit as exc: code = exc.code if isinstance(exc.code, int) else 2
    finally:
        sys.stdin = saved_stdin; sys.argv = saved_argv; rd._load = saved_load; wnm.PROJECTS_DIR = saved_projects
        for k, v in env_saved.items():
            if v is None: os.environ.pop(k, None)
            else: os.environ[k] = v
    return {"name": case["name"], "held_out": case.get("held_out", False), "index": index, "argv": argv,
            "stdin": stdin_text, "files": case.get("files", {}), "ask": ask_map,
            "managers": managers, "resolve_error": resolve_error, "exit": code,
            "stdout": stdout.getvalue(), "stderr": stderr.getvalue()}
def main():
    records = [run_case(i, c) for i, c in enumerate(CASES)]
    out = HERE / "round_detectors.json"
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for i, record in enumerate(records): handle.write(json.dumps(record) + (",\n" if i < len(records) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(records)} cases -> {out}")
if __name__ == "__main__": main()
