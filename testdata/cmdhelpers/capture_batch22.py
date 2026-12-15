#!/usr/bin/env python3
"""Capture the parity fixture for `cluster-heartbeat` from the PYTHON, before deletion.

Every case runs against a fake cluster wrapper (`--cmd <root>/fake-kubectl`) whose
ConfigMap is built at call time from a set of `refreshedAt` offsets, so the stamps are
live at both capture and replay. Ages therefore move with the wall clock; the replay
scrubs the numeric age and the timestamp (wall-clock values, not a contract) and
compares everything else byte-for-byte.

Run from the repo root:

    python3 testdata/cmdhelpers/capture_batch22.py

Writes testdata/cmdhelpers/cluster_heartbeat.json. The fixture is the oracle and is never
regenerated from the Go.
"""

import json
import os
import pathlib
import shutil
import subprocess
import sys
import tempfile

REPO = pathlib.Path(__file__).resolve().parent.parent.parent
SCRIPT = REPO / "scripts" / "cluster-heartbeat.py"
OUT = REPO / "testdata" / "cmdhelpers" / "cluster_heartbeat.json"

FAKE = r'''#!/usr/bin/env python3
import datetime, json, os, sys

stamps = json.loads(os.environ.get("FAKE_STAMPS", "{}"))
body = os.environ.get("FAKE_BODY")
code = int(os.environ.get("FAKE_EXIT", "0"))
if body is not None:
    sys.stdout.write(body)
else:
    now = datetime.datetime.now(datetime.timezone.utc)
    data = {}
    for sid, offset in stamps.items():
        at = (now + datetime.timedelta(seconds=offset)).isoformat().replace("+00:00", "Z")
        data[sid] = json.dumps({"refreshedAt": at})
    sys.stdout.write(json.dumps({"data": data}))
sys.exit(code)
'''


def run(root, argv, env_extra):
    env = dict(os.environ)
    env["SUPERVISOR_CLUSTER_CMD"] = str(root / "fake-kubectl")
    env.pop("SUPERVISOR_CLUSTER_NAMESPACE", None)
    env.pop("SUPERVISOR_CLUSTER_CONFIGMAP", None)
    env.update(env_extra)
    proc = subprocess.run(
        [sys.executable, str(SCRIPT)] + argv,
        capture_output=True,
        text=True,
        check=False,
        cwd=str(REPO),
        env=env,
    )
    return {
        "stdout": proc.stdout.replace(str(root), "<ROOT>"),
        "stderr": proc.stderr.replace(str(root), "<ROOT>"),
        "exit": proc.returncode,
    }


def case(name, argv, env_extra=None, cmd=True):
    root = pathlib.Path(tempfile.mkdtemp(prefix="cluster-heartbeat-"))
    try:
        fake = root / "fake-kubectl"
        fake.write_text(FAKE, encoding="utf-8")
        fake.chmod(0o755)
        extra = dict(env_extra or {})
        if not cmd:
            extra["SUPERVISOR_CLUSTER_CMD"] = str(root / "does-not-exist")
        args = argv(root) if callable(argv) else argv
        record = {
            "name": name,
            "argv": [a.replace(str(root), "<ROOT>") for a in args],
            "env": {k: v.replace(str(root), "<ROOT>") for k, v in extra.items()},
        }
        record.update(run(root, args, extra))
        return record
    finally:
        shutil.rmtree(root, True)


def main():
    cases = []

    def one(name, argv, **kwargs):
        cases.append(case(name, argv, **kwargs))

    base = ["--cmd", None]

    def argv_with(*flags):
        def build(root):
            return ["--cmd", str(root / "fake-kubectl")] + list(flags)

        return build

    stamps = {"aaaaaaaa-1111-2222-3333-444444444444": -10, "bbbbbbbb-1111-2222-3333-444444444444": -40}

    one("list two live stamps", argv_with("--list"), env_extra={"FAKE_STAMPS": json.dumps(stamps)})
    one("list as json", argv_with("--list", "--json"), env_extra={"FAKE_STAMPS": json.dumps(stamps)})
    one("list an empty configmap", argv_with("--list"), env_extra={"FAKE_STAMPS": "{}"})
    one("list an absent configmap", argv_with("--list"), env_extra={"FAKE_BODY": ""})
    one("list as json when empty", argv_with("--list", "--json"), env_extra={"FAKE_STAMPS": "{}"})
    one("check a live stamp", argv_with("--check", "aaaaaaaa-1111-2222-3333-444444444444"),
        env_extra={"FAKE_STAMPS": json.dumps(stamps)})
    one("check by prefix", argv_with("--check", "bbbbbbbb"), env_extra={"FAKE_STAMPS": json.dumps(stamps)})
    one("check an uppercase prefix", argv_with("--check", "AAAA"), env_extra={"FAKE_STAMPS": json.dumps(stamps)})
    one("check an absent stamp", argv_with("--check", "cccccccc"), env_extra={"FAKE_STAMPS": json.dumps(stamps)})
    one("check an ambiguous prefix", argv_with("--check", "a"), env_extra={"FAKE_STAMPS": json.dumps({
        "aaaaaaaa-1111-2222-3333-444444444444": -10,
        "aaaaaaaa-9999-2222-3333-444444444444": -12,
    })})
    one("a stale stamp is not listed", argv_with("--list"), env_extra={"FAKE_STAMPS": json.dumps({
        "aaaaaaaa-1111-2222-3333-444444444444": -70,
        "bbbbbbbb-1111-2222-3333-444444444444": -10,
    })})
    one("a future stamp is not listed", argv_with("--list"), env_extra={"FAKE_STAMPS": json.dumps({
        "aaaaaaaa-1111-2222-3333-444444444444": 30,
        "bbbbbbbb-1111-2222-3333-444444444444": -10,
    })})
    one("a custom ttl keeps an older stamp", argv_with("--list", "--ttl", "120"),
        env_extra={"FAKE_STAMPS": json.dumps({"aaaaaaaa-1111-2222-3333-444444444444": -70})})
    one("a bad refreshedAt is skipped", argv_with("--list"),
        env_extra={"FAKE_BODY": json.dumps({"data": {"aaaaaaaa": json.dumps({"refreshedAt": "nope"})}})})
    one("a missing refreshedAt is skipped", argv_with("--list"),
        env_extra={"FAKE_BODY": json.dumps({"data": {"aaaaaaaa": json.dumps({})}})})
    one("a non-json record is skipped", argv_with("--list"),
        env_extra={"FAKE_BODY": json.dumps({"data": {"aaaaaaaa": "not json"}})})
    one("a non-json body is unknown", argv_with("--list"), env_extra={"FAKE_BODY": "not json"})
    one("a failing wrapper is unknown", argv_with("--list"), env_extra={"FAKE_STAMPS": "{}", "FAKE_EXIT": "1"})
    one("a missing wrapper is unknown", lambda root: ["--list"], cmd=False)
    one("check on an unknown store", argv_with("--check", "aaaaaaaa"), env_extra={"FAKE_EXIT": "1"})
    one("namespace and configmap overrides on empty", argv_with("--list", "--namespace", "prod",
        "--configmap", "other"), env_extra={"FAKE_STAMPS": "{}"})
    one("env namespace and configmap on unknown", argv_with("--check", "aaaaaaaa"),
        env_extra={"FAKE_EXIT": "1", "SUPERVISOR_CLUSTER_NAMESPACE": "staging",
                   "SUPERVISOR_CLUSTER_CONFIGMAP": "cm2"})
    one("namespace override is named in the empty line", argv_with("--list", "--namespace", "prod"),
        env_extra={"FAKE_STAMPS": "{}"})

    OUT.write_text(json.dumps(cases, indent=2) + "\n", encoding="utf-8")
    print("wrote %d cases to %s" % (len(cases), OUT))


if __name__ == "__main__":
    main()
