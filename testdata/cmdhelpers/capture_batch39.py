#!/usr/bin/env python3
"""Capture the parity fixture for `deliver-message` from the Python before the Go port."""
import contextlib, importlib.util, io, json, pathlib, sys
HERE = pathlib.Path(__file__).resolve().parent; SCRIPT = HERE.parent.parent / "scripts" / "deliver-message.py"
spec = importlib.util.spec_from_file_location("deliver_message", str(SCRIPT))
dm = importlib.util.module_from_spec(spec); spec.loader.exec_module(dm)
SID = "32d5e57c-aaaa-4aaa-8aaa-aaaaaaaaaaaa"; ROW = {"id": SID, "controls": ["message"]}; LIVE = ["LIVE", "LIVE — ok"]
TEXT = {"content": [{"text": '{"sent": true}', "type": "text"}]}
REFUSED = {"content": [{"text": '{"sent": false}', "type": "text"}]}
UNSURE = {"content": [{"text": '{"delivered": "unverified", "sent": true}', "type": "text"}]}
UNCERTAIN_ERR = {"content": [{"text": "never showed the message as submitted; keystrokes reached the pty", "type": "text"}], "isError": True}
def roster(handle): return {"content": [{"text": json.dumps([{"agent_id": handle, "session_id": SID}]), "type": "text"}]}
def no_handle(): return {"content": [{"text": "[]", "type": "text"}]}
def mcp_list(handle): return [[roster(handle), None, False]]
CASES = [
    {"name": "missing --session-id", "argv": []},     {"name": "missing mode", "argv": ["--session-id", SID]},
    {"name": "text and answer conflict", "argv": ["--session-id", SID, "--text", "hi", "--answer", "r1"]},     {"name": "invalid behavior choice", "argv": ["--session-id", SID, "--text", "hi", "--behavior", "maybe"]},
    {"name": "unknown flag", "argv": ["--session-id", SID, "--text", "hi", "--nope"]},     {"name": "--help prints parser help", "argv": ["--help"]},
    {"name": "empty text is refused", "argv": ["--session-id", SID, "--text", ""], "live": LIVE},     {"name": "absent session is refused", "argv": ["--session-id", SID, "--text", "hi"], "live": ["ABSENT", "ABSENT — no heartbeat"]},
    {"name": "liveness instrument failure exits 2", "argv": ["--session-id", SID, "--text", "hi"], "live": [None, "liveness check failed: boom"]},     {"name": "roster read failure exits 2", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [None, "roster read failed: boom"]},
    {"name": "row without message control is refused", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [{"id": SID, "controls": ["other"]}, None]},     {"name": "nudge REST accepted", "argv": ["--session-id", SID, "--text", "hi", "--nudge"], "live": LIVE, "roster": [ROW, None], "post": [202, {"status": "sent"}, False]},
    {"name": "nudge REST refused", "argv": ["--session-id", SID, "--text", "hi", "--nudge"], "live": LIVE, "roster": [ROW, None], "post": [409, {"error": "not parked"}, False]},     {"name": "nudge REST transport failed", "argv": ["--session-id", SID, "--text", "hi", "--nudge"], "live": LIVE, "roster": [ROW, None], "post": [0, "connection refused", True]},
    {"name": "answer allow accepted", "argv": ["--session-id", SID, "--answer", "req-1", "--behavior", "allow"], "live": LIVE, "roster": [ROW, None], "post": [200, {"ok": True}, False]},     {"name": "answer deny with message accepted", "held_out": True, "argv": ["--session-id", SID, "--answer", "req-2", "--behavior", "deny", "--message", "Manager answer: deny"], "live": LIVE, "roster": [ROW, None], "post": [200, {"ok": True}, False]},
    {"name": "answer for missing row is refused", "argv": ["--session-id", SID, "--answer", "req-1", "--behavior", "allow"], "live": LIVE, "roster": [None, None]},     {"name": "MCP send delivered", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [ROW, None], "mcp": mcp_list("handle-1") + [[TEXT, None, False]]},
    {"name": "MCP send refused then pane delivered", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [ROW, None], "mcp": mcp_list("handle-1") + [[REFUSED, None, False]], "pane": ["559", "", "delivered", ""]},     {"name": "MCP send unknown does not fall back to pane", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [ROW, None], "mcp": mcp_list("handle-1") + [[UNSURE, None, False]], "pane": ["559", "", "delivered", ""]},
    {"name": "MCP error uncertain is unknown", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [ROW, None], "mcp": mcp_list("handle-1") + [[None, UNCERTAIN_ERR, False]], "pane": ["559", "", "delivered", ""]},     {"name": "MCP error refused then pane unknown", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [ROW, None], "mcp": mcp_list("handle-1") + [[None, "agent refused", False]], "pane": ["559", "", "unknown", "never confirmed"]},
    {"name": "dry run resolves roster-less handle", "argv": ["--session-id", SID, "--text", "hi", "--dry-run"], "live": LIVE, "roster": [None, None], "mcp": mcp_list("handle-2")},     {"name": "dry run refuses roster-less session with no handle", "argv": ["--session-id", SID, "--text", "hi", "--dry-run"], "live": LIVE, "roster": [None, None], "mcp": [[no_handle(), None, False]]},
    {"name": "roster-less session pane fallback refused", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [None, None], "mcp": [[no_handle(), None, False]], "pane": ["559", "", "refused", "composer not empty"]},     {"name": "roster-less session no pane refused", "argv": ["--session-id", SID, "--text", "hi"], "live": LIVE, "roster": [None, None], "mcp": [[no_handle(), None, False]], "pane": ["", "no-registry-entry", "", ""]},
]
def run_case(index, case):
    argv = case["argv"]; live = case.get("live", LIVE); roster = case.get("roster", [None, None])
    post = case.get("post", [0, "", False]); mcp = list(case.get("mcp", [])); pane = case.get("pane", ["", "", "", ""])
    saved = (dm.liveness, dm.roster_row, dm.post, dm.mcp_call, dm.pane_for_session, dm.pane_deliver, list(sys.argv))
    dm.liveness = lambda sid: (live[0], live[1]); dm.roster_row = lambda sid: (roster[0], roster[1])
    dm.post = lambda path, payload: (post[0], post[1], post[2])
    dm.mcp_call = lambda name, arguments: tuple(mcp.pop(0)) if mcp else (None, "unexpected mcp call", False)
    dm.pane_for_session = lambda sid: (pane[0], pane[1]); dm.pane_deliver = lambda pane_id, text: (pane[2], pane[3])
    sys.argv = ["deliver-message.py"] + argv; stdout, stderr = io.StringIO(), io.StringIO()
    try:
        with contextlib.redirect_stdout(stdout), contextlib.redirect_stderr(stderr):
            try: exit_code = dm.main()
            except SystemExit as exc: exit_code = exc.code if isinstance(exc.code, int) else 2
    finally:
        (dm.liveness, dm.roster_row, dm.post, dm.mcp_call, dm.pane_for_session, dm.pane_deliver, sys.argv) = saved
    return {"name": case["name"], "held_out": case.get("held_out", False), "index": index, "argv": argv, "live": live,
            "roster": roster, "post": post, "mcp": case.get("mcp", []), "pane": pane, "exit": exit_code,
            "stdout": stdout.getvalue(), "stderr": stderr.getvalue()}
def main():
    records = [run_case(i, c) for i, c in enumerate(CASES)]; out = HERE / "deliver_message.json"
    with open(out, "w", encoding="utf-8") as handle:
        handle.write("[\n")
        for i, record in enumerate(records): handle.write(json.dumps(record) + (",\n" if i < len(records) - 1 else "\n"))
        handle.write("]\n")
    print(f"captured {len(records)} cases -> {out}")
if __name__ == "__main__": main()
