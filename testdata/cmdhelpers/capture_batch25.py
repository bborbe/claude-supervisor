#!/usr/bin/env python3
"""Capture the parity fixture for `a2a-local-control` from the PYTHON, before deletion.

Every case starts a tiny local HTTP server that answers with a canned status/body, points
the script at it with `--endpoint` (or `SUPERVISOR_A2A_URL_LOCAL`), and records stdout,
stderr, exit and the request body the script sent (with the random UUIDs normalised).

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch25.py

Writes testdata/cmdhelpers/a2a_local_control.json. The fixture is the oracle and is never
regenerated from the Go.
"""

import http.server
import json
import os
import pathlib
import re
import shutil
import subprocess
import sys
import tempfile
import threading

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "a2a-local-control.py"
OUT = REPO / "testdata" / "cmdhelpers" / "a2a_local_control.json"

UUID = re.compile(r"[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}")


class Server(http.server.ThreadingHTTPServer):
    daemon_threads = True

    def __init__(self, status, body, content_type="application/json"):
        super().__init__(("127.0.0.1", 0), Handler)
        self.status = status
        self.body = body
        self.content_type = content_type
        self.requests = []


class Handler(http.server.BaseHTTPRequestHandler):
    def do_POST(self):
        length = int(self.headers.get("Content-Length", "0"))
        raw = self.rfile.read(length)
        try:
            self.server.requests.append(json.loads(raw))
        except ValueError:
            self.server.requests.append({"unparseable": raw.decode("utf-8", "replace")})
        self.send_response(self.server.status)
        self.send_header("Content-Type", self.server.content_type)
        self.end_headers()
        self.wfile.write(self.server.body.encode("utf-8"))

    def log_message(self, *args):
        pass


def normalise(value):
    if isinstance(value, dict):
        return {k: ("<UUID>" if isinstance(v, str) and UUID.fullmatch(v) else normalise(v))
                for k, v in value.items()}
    if isinstance(value, list):
        return [normalise(v) for v in value]
    return value


def make_result(task):
    return json.dumps({"result": {"task": task}})


def task_with_data(data, state="TASK_STATE_COMPLETED"):
    return {
        "id": "task-1",
        "status": {"state": state},
        "artifacts": [{"parts": [{"data": data}]}],
    }


def run(root, args, env_extra, status=200, body="", content_type="application/json"):
    server = Server(status, body, content_type)
    thread = threading.Thread(target=server.serve_forever, daemon=True)
    thread.start()
    port = server.server_address[1]
    endpoint = f"http://127.0.0.1:{port}/a2a"
    argv = [a.replace("<ENDPOINT>", endpoint).replace("<ROOT>", str(root)) for a in args]
    env = dict(os.environ)
    env.pop("A2A_AUTH_TOKEN", None)
    env.pop("SUPERVISOR_A2A_URL_LOCAL", None)
    env.pop("SUPERVISOR_TEAMVAULT_CLI", None)
    env.pop("SUPERVISOR_TEAMVAULT_CONFIG", None)
    env.pop("TEAMVAULT_CONFIG", None)
    env["HOME"] = str(root)
    env.update({k: v.replace("<ENDPOINT>", endpoint).replace("<ROOT>", str(root))
                for k, v in env_extra.items()})
    proc = subprocess.run(
        [sys.executable, str(SCRIPT)] + argv,
        capture_output=True,
        text=True,
        check=False,
        cwd=str(REPO),
        env=env,
    )
    server.shutdown()
    server.server_close()
    requests = [normalise(r) for r in server.requests]
    return {
        "stdout": proc.stdout.replace(str(root), "<ROOT>"),
        "stderr": proc.stderr.replace(str(root), "<ROOT>"),
        "exit": proc.returncode,
        "requests": requests,
    }


def case(name, args, env_extra=None, status=200, body="", content_type="application/json",
         stub=""):
    root = pathlib.Path(tempfile.mkdtemp(prefix="a2a-local-"))
    try:
        if stub:
            cli = root / "tv-cli"
            cli.write_text("#!/bin/sh\n" + stub, encoding="utf-8")
            cli.chmod(0o755)
        record = {"name": name, "argv": args, "env": env_extra or {},
                  "status": status, "body": body, "stub": stub}
        record.update(run(root, args, env_extra or {}, status, body, content_type))
        return record
    finally:
        shutil.rmtree(root, True)


def main():
    cases = []

    def one(name, args, **kwargs):
        cases.append(case(name, args, **kwargs))

    token = {"A2A_AUTH_TOKEN": "test-token"}
    ep = ["--endpoint", "<ENDPOINT>"]

    created = {
        "operation": "create",
        "create": {
            "worker": {"worker_id": "w-123", "session_id": "s-456", "token": "secret-value"},
            "bind": {"action": "stamped"},
        },
    }
    one("create a worker", ep + ["create", "--task", "My Task"], env_extra=token,
        body=make_result(task_with_data(created)))
    one("create with vault and first step", ep + ["create", "--task", "T", "--vault", "v",
                                                   "--first-step", "do it"], env_extra=token,
        body=make_result(task_with_data(created)))
    one("create with bind error", ep + ["create", "--task", "T"], env_extra=token,
        body=make_result(task_with_data({"operation": "create", "create": {
            "worker": {"worker_id": "w-1"}, "bind": {"error": "vault write failed"}}})))
    one("create with bind none", ep + ["create", "--task", "T"], env_extra=token,
        body=make_result(task_with_data({"operation": "create", "create": {
            "worker": {"worker_id": "w-1"}}})))
    one("create with bind unreadable", ep + ["create", "--task", "T"], env_extra=token,
        body=make_result(task_with_data({"operation": "create", "create": {
            "worker": {"worker_id": "w-1"}, "bind": {"weird": True}}})))
    one("create reply without a worker_id", ep + ["create", "--task", "T"], env_extra=token,
        body=make_result(task_with_data({"operation": "create", "create": {}})))
    one("list workers", ep + ["list"], env_extra=token,
        body=make_result(task_with_data({"operation": "list", "list": {"workers": [
            {"worker_id": "w-1", "session_id": "s-1"}, {"worker_id": "w-2"}]}})))
    one("list null workers", ep + ["list"], env_extra=token,
        body=make_result(task_with_data({"operation": "list", "list": {"workers": None}})))
    one("list workers not an array", ep + ["list"], env_extra=token,
        body=make_result(task_with_data({"operation": "list", "list": {"workers": "nope"}})))
    one("stop a worker by id", ep + ["stop", "--worker-id", "w-9"], env_extra=token,
        body=make_result(task_with_data({"operation": "stop", "stop": {"worker_id": "w-9"}})))
    one("a jsonrpc error is a refusal", ep + ["list"], env_extra=token,
        body=json.dumps({"jsonrpc": "2.0", "id": 1, "error": {"code": -32602, "message": "bad"}}))
    one("TASK_STATE_FAILED is its own exit", ep + ["create", "--task", "T"], env_extra=token,
        body=make_result({"id": "task-1", "status": {"state": "TASK_STATE_FAILED"}, "artifacts": []}))
    one("a reply naming another operation", ep + ["list"], env_extra=token,
        body=make_result(task_with_data({"operation": "create", "create": {}})))
    one("a reply with no data part", ep + ["list"], env_extra=token,
        body=make_result({"id": "task-1", "status": {"state": "TASK_STATE_COMPLETED"},
                          "artifacts": [{"parts": [{"text": "no data"}]}]}))
    sse = "data: " + json.dumps({"result": {"task": task_with_data(created)}}) + "\n\ndata: [DONE]\n"
    one("an SSE reply", ep + ["create", "--task", "T"], env_extra=token, body=sse,
        content_type="text/event-stream")
    one("an SSE frame that is not json", ep + ["create", "--task", "T"], env_extra=token,
        body="data: not json\n", content_type="text/event-stream")
    one("a body that is neither SSE nor JSON", ep + ["list"], env_extra=token, body="plain text")
    one("an HTTP 500 is transport", ep + ["list"], env_extra=token, status=500, body="boom")
    one("a refused connection is transport", ["--endpoint", "http://127.0.0.1:1/a2a", "list"],
        env_extra=token)
    one("no token", ep + ["list"],
        env_extra={"SUPERVISOR_TEAMVAULT_CLI": "<ROOT>/tv-cli"},
        stub="echo 'Error: secret not found' >&2\nexit 1\n")
    one("token from teamvault", ep + ["list"],
        env_extra={"SUPERVISOR_TEAMVAULT_CLI": "<ROOT>/tv-cli"},
        stub="echo tv-token\n",
        body=make_result(task_with_data({"operation": "list", "list": {"workers": [
            {"worker_id": "w-7", "session_id": "s-7"}]}})))
    one("teamvault cli missing", ep + ["list"],
        env_extra={"SUPERVISOR_TEAMVAULT_CLI": "<ROOT>/missing-cli"})
    one("teamvault empty value", ep + ["list"],
        env_extra={"SUPERVISOR_TEAMVAULT_CLI": "<ROOT>/tv-cli"},
        stub="true\n")
    one("missing --task", ep + ["create"], env_extra=token)
    one("empty --task", ep + ["create", "--task", ""], env_extra=token)
    one("missing --worker-id", ep + ["stop"], env_extra=token)
    one("empty --worker-id", ep + ["stop", "--worker-id", ""], env_extra=token)
    one("no subcommand", [], env_extra=token)
    one("unknown subcommand", ["nope"], env_extra=token)
    one("unknown flag", ep + ["list", "--wat"], env_extra=token)
    one("endpoint before the subcommand", ["--endpoint", "<ENDPOINT>", "list"], env_extra=token,
        body=make_result(task_with_data({"operation": "list", "list": {"workers": []}})))
    one("endpoint from the environment", ["list"],
        env_extra={**token, "SUPERVISOR_A2A_URL_LOCAL": "<ENDPOINT>"},
        body=make_result(task_with_data({"operation": "list", "list": {"workers": []}})))

    lines = ",\n".join(json.dumps(one, ensure_ascii=False) for one in cases)
    OUT.write_text("[\n" + lines + "\n]\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
