#!/usr/bin/env python3
"""Capture the keeper-census probes parity fixture from the Python.

Run from the repo root, with `scripts/keeper-census.py` still present:

    python3 pkg/keepercensus/testdata/capture_probes.py \
        > pkg/keepercensus/testdata/probes_golden.jsonl

One JSON object per line: `fn` names the Python function, `name` the case, the
inputs, and `want` the Python's answer. The subprocess probes (`read_live`,
`_fleet_session`, `notify`, `cadence`) are captured by stubbing
`subprocess.run` in-process; `notify` and `cadence` rows also record the argv
the Python built beside the answer it derived.
"""
import importlib.util
import json
import os
import subprocess
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "keeper-census.py")

spec = importlib.util.spec_from_file_location("keeper_census", SCRIPT)
k = importlib.util.module_from_spec(spec)
spec.loader.exec_module(k)


def emit(row):
    print(json.dumps(row, ensure_ascii=False, sort_keys=True))


class FakeResult:
    def __init__(self, returncode=0, stdout=""):
        self.returncode = returncode
        self.stdout = stdout
        self.stderr = ""


class FakeRun:
    """A subprocess.run stub that records argv and answers from a table."""

    def __init__(self, result=None, exc=None):
        self.result = result
        self.exc = exc
        self.calls = []

    def __call__(self, argv, **kwargs):
        self.calls.append([str(a) for a in argv])
        if self.exc is not None:
            raise self.exc
        return self.result


def with_fake_run(fake, fn):
    real = subprocess.run
    subprocess.run = fake
    try:
        return fn()
    finally:
        subprocess.run = real


# --- legs -----------------------------------------------------------------
with tempfile.TemporaryDirectory() as tmp:
    LEG_CASES = {
        "legs-topic-only": '[ "--vault", vault, "--subject", name, "--branch", "topic" ]\n',
        "legs-goal-only": '[ "--vault", vault, "--subject", name, "--branch", "goal" ]\n',
        "legs-both": '[ "--branch", "topic" ]\n[ "--branch", "goal" ]\n',
        "legs-empty-file": "",
        "legs-quoted-spelling": '["--branch","goal"]\n',
    }
    for name, text in LEG_CASES.items():
        path = os.path.join(tmp, name + ".md")
        with open(path, "w", encoding="utf-8") as fh:
            fh.write(text)
        emit({"fn": "legs", "name": name, "file": text, "want": k.legs(path)})
    saved = k.LEG_FILES
    k.LEG_FILES = []
    emit({"fn": "legs", "name": "legs-no-files", "want": k.legs(None)})
    k.LEG_FILES = saved

# --- _attention_ask_bin ---------------------------------------------------
with tempfile.TemporaryDirectory() as tmp:
    fake_bin = os.path.join(tmp, "attention-ask")
    with open(fake_bin, "w", encoding="utf-8") as fh:
        fh.write("#!/bin/sh\n")
    os.chmod(fake_bin, 0o755)
    saved_env = os.environ.get("ATTENTION_ASK_BIN")
    saved_path = os.environ.get("PATH")
    try:
        os.environ["ATTENTION_ASK_BIN"] = "  custom-ask  "
        emit({"fn": "attention_ask_bin", "name": "ask-bin-env-override",
              "env": "  custom-ask  ", "want": k._attention_ask_bin()})
        os.environ.pop("ATTENTION_ASK_BIN", None)
        os.environ["PATH"] = tmp
        found = k._attention_ask_bin()
        emit({"fn": "attention_ask_bin", "name": "ask-bin-on-path",
              "env": "", "which": "found",
              "want": "<FOUND>" if found == fake_bin else found})
        os.environ["PATH"] = os.path.join(tmp, "empty")
        os.makedirs(os.environ["PATH"], exist_ok=True)
        emit({"fn": "attention_ask_bin", "name": "ask-bin-fallback",
              "env": "", "which": None,
              "want": "<HOME>/.local/bin/attention-ask"})
    finally:
        if saved_env is None:
            os.environ.pop("ATTENTION_ASK_BIN", None)
        else:
            os.environ["ATTENTION_ASK_BIN"] = saved_env
        if saved_path is not None:
            os.environ["PATH"] = saved_path

# --- read_live ------------------------------------------------------------
READ_LIVE_CASES = [
    ("read-live-list", FakeResult(0, '[{"sessionId":"s1","name":"A"},'
                                     '{"sessionId":"s2","name":"B"},{"name":"no-id"}]')),
    ("read-live-empty-list", FakeResult(0, "[]")),
    ("read-live-empty-stdout", FakeResult(0, "")),
    ("read-live-invalid-json", FakeResult(0, "not json")),
    ("read-live-json-null", FakeResult(0, "null")),
    ("read-live-nonzero-exit", FakeResult(1, '[{"sessionId":"s1"}]')),
    ("read-live-oserror", FakeRun(exc=OSError("boom"))),
]
for name, result in READ_LIVE_CASES:
    fake = result if isinstance(result, FakeRun) else FakeRun(result)
    raised = None
    try:
        got = with_fake_run(fake, k.read_live)
    except Exception as exc:  # noqa: BLE001 — a raise is the Python's refusal answer
        got, raised = None, type(exc).__name__
    emit({"fn": "read_live", "name": name, "stdout": fake.result.stdout if fake.result else "",
          "rc": fake.result.returncode if fake.result else 0,
          "error": fake.exc is not None, "raises": raised, "want": got})

# --- _fleet_session -------------------------------------------------------
FLEET_CASES = [
    ("fleet-session-id", FakeResult(0, "abc123\n")),
    ("fleet-session-blank", FakeResult(0, "\n")),
    ("fleet-session-nonzero", FakeResult(1, "abc123\n")),
    ("fleet-session-oserror", FakeRun(exc=OSError("boom"))),
]
for name, result in FLEET_CASES:
    fake = result if isinstance(result, FakeRun) else FakeRun(result)
    got = with_fake_run(fake, k._fleet_session)
    emit({"fn": "fleet_session", "name": name,
          "stdout": fake.result.stdout if fake.result else "",
          "rc": fake.result.returncode if fake.result else 0,
          "error": fake.exc is not None, "want": got})

# --- notify ---------------------------------------------------------------
NOTIFY_CASES = [
    ("notify-item-id", FakeResult(0, "ITEM_ID: item-1\n"), "k1", "payload", ["ack"], "ctx"),
    ("notify-no-item-line", FakeResult(0, "posted\n"), "k2", "payload", [], ""),
    ("notify-oserror", FakeRun(exc=OSError("boom")), "k3", "payload", [], ""),
]
for name, result, dedup, payload, options, context in NOTIFY_CASES:
    fake = result if isinstance(result, FakeRun) else FakeRun(result)
    got = with_fake_run(
        fake, lambda: k.notify(dedup, payload, options, context))
    argv = fake.calls[0] if fake.calls else None
    if argv:
        # The attention-ask binary path is machine-specific: record it as a placeholder.
        argv = ["<ASK_BIN>"] + argv[1:]
    emit({"fn": "notify", "name": name, "dedup_key": dedup, "payload": payload,
          "options": options, "context": context,
          "stdout": fake.result.stdout if fake.result else "",
          "error": fake.exc is not None,
          "argv": argv, "want": got})

# --- cadence --------------------------------------------------------------
CADENCE_CASES = [
    ("cadence-ok", "OK\tgoal--x\tdetail\n", 0, "goal", "x"),
    ("cadence-unarmed", "UNARMED\tgoal--x\t\n", 0, "goal", "x"),
    ("cadence-unknown-word", "BOGUS\tgoal--x\t\n", 0, "goal", "x"),
    ("cadence-nonzero", "", 1, "goal", "x"),
]
for name, stdout, rc, branch, subject in CADENCE_CASES:
    fake = FakeRun(FakeResult(rc, stdout))
    got = with_fake_run(fake, lambda: k.cadence(subject, branch, "/vault"))
    emit({"fn": "cadence", "name": name, "subject": subject, "branch": branch,
          "vault": "/vault", "stdout": stdout, "rc": rc,
          "argv": fake.calls[0] if fake.calls else None, "want": got})
emit({"fn": "cadence", "name": "cadence-empty-subject",
      "subject": "", "branch": "goal", "vault": "/vault", "want": k.cadence("", "goal", "/vault")})
emit({"fn": "cadence", "name": "cadence-unknown-branch",
      "subject": "x", "branch": "bogus", "vault": "/vault", "want": k.cadence("x", "bogus", "/vault")})
