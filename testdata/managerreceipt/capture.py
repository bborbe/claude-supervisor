#!/usr/bin/env python3
"""Capture parity fixtures for the `manager-receipt` Go subcommand.

Usage (from the repo root, BEFORE the Python helper is deleted):

    python3 testdata/managerreceipt/capture.py <path-to-python-helper> \
        testdata/managerreceipt/cases.json

Each case seeds an isolated root, runs the Python helper in-process with a fixed
clock (NOW) and the patched `os.replace` that pins written-file mtimes to NOW,
and records the argv, env, seeded tree, stdout, stderr, exit code and resulting
tree. Paths under the case root are normalised to <ROOT>.

The oracle is the Python helper, captured before deletion. The Go parity test
reads this file and never regenerates it.
"""
import importlib.util
import io
import json
import os
import pathlib
import re
import sys
import time
from contextlib import redirect_stderr, redirect_stdout

NOW = 1760000000.0

ROOT_PLACEHOLDER = "<ROOT>"

BASE_ENV = {
    "TZ": "UTC",
    "PATH": "/usr/bin:/bin:/usr/sbin:/sbin",
    "HOME": ROOT_PLACEHOLDER + "/home",
    "MANAGER_RECEIPT_STATE_DIR": ROOT_PLACEHOLDER + "/state",
    "MANAGER_LIVENESS_STATE_DIR": ROOT_PLACEHOLDER + "/liveness",
    "MANAGER_HANDBACK_STATE_DIR": ROOT_PLACEHOLDER + "/handback",
    "MANAGER_PREDISPATCH_STATE_DIR": ROOT_PLACEHOLDER + "/predispatch",
    "MANAGER_RECEIPT_PROJECTS_ROOT": ROOT_PLACEHOLDER + "/projects",
    "SUPERVISOR_SESSIONS_DIR": ROOT_PLACEHOLDER + "/sessions",
    "CLAUDE_WRAPPER_BIN": ROOT_PLACEHOLDER + "/claude-wrapper",
}

STUB = """#!/bin/sh
case "$1" in
  keepalive-resumes)
    f="<ROOT>/stub/keepalive-resumes.json"
    [ -f "$f" ] && cat "$f"
    exit 0
    ;;
  manager-liveness)
    shift
    slug=""
    while [ $# -gt 0 ]; do
      if [ "$1" = "--slug" ]; then shift; slug="$1"; fi
      shift
    done
    f="<ROOT>/stub/liveness-$slug.json"
    [ -f "$f" ] || f="<ROOT>/stub/liveness.json"
    [ -f "$f" ] && cat "$f"
    exit 0
    ;;
  box-table)
    cat >/dev/null
    f="<ROOT>/stub/box-table.out"
    [ -f "$f" ] || exit 1
    cat "$f"
    exit 0
    ;;
esac
exit 1
"""


def f(content, mtime=None, mode="0600"):
    return {"content": content, "mtime": mtime, "mode": mode}


def receipt(subject, mtime=None, **extra):
    body = {"topic": subject, "round_started_at": NOW - 60.0, "fields": {}}
    body.update(extra)
    return f(json.dumps(body), mtime)


def state_file(name, content, mtime=None):
    return f(content, mtime)


def with_stub(before):
    out = dict(before)
    out["claude-wrapper"] = f(STUB, NOW - 1000, "0755")
    return out

SWEEP_OK = (
    "┌──────┬────────┐\n"
    "│ Topic │ Status │\n"
    "├──────┼────────┤\n"
    "│ Row  │ running │\n"
    "└──────┴────────┘\n"
)
READINGS_OK = json.dumps({
    "subject": "a subject",
    "recorded_at": NOW - 30,
    "feed_state": "read",
    "rows": {"A task": {"liveness": "LIVE", "in_flight": "quiet",
                        "feed": "clear", "external_wait": "none"}},
})
NEEDS_YOU_OK = "Needs you (0)\n\nNothing needs you.\n"
DRIVE_OK = "To open\n  none\nTo resume\n  none\nNot resumed\n  none\nEscalated\n  none\n"
DIGEST_OK = "DIGEST 20261030T232317 · 39 sessions · snapshot written: 2026-10-30T23:26:50Z\n"
ARMS_OK = json.dumps({
    "subject": "Fleet Manager", "branch": "fleet", "slug": "fleet--fleet-manager",
    "state": "OK", "detail": "", "period": 900, "period_ok": True, "stopped": False,
    "marker": "", "state_dir": "", "slack": 180,
    "arms": [[NOW - 30, 900, False]],
})

SUBJECT = "Recurring Operator Gates"
GOAL_SUBJECT = "My Goal"
FLEET_SUBJECT = "Fleet Manager"
SLUG = "recurring-operator-gates"
FLEET_SLUG = "fleet--fleet-manager"


def goal_full_before(tier="goal"):
    arts = {
        "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
        "art/sweep.txt": f(SWEEP_OK, NOW - 40),
        "art/readings.json": f(READINGS_OK, NOW - 40),
        "art/drive.txt": f(DRIVE_OK, NOW - 40),
    }
    if tier == "topic":
        fields = {"needs-you": "<ROOT>/art/needs-you.txt",
                  "sweep": "<ROOT>/art/sweep.txt",
                  "readings": "<ROOT>/art/readings.json",
                  "drive": "<ROOT>/art/drive.txt"}
    else:
        fields = {"needs-you": "<ROOT>/art/needs-you.txt",
                  "sweep": "<ROOT>/art/sweep.txt",
                  "readings": "<ROOT>/art/readings.json",
                  "drive": "<ROOT>/art/drive.txt"}
    arts["state/" + SLUG + ".json"] = receipt(
        SUBJECT, window_started_at=NOW - 1000.0, fields=fields)
    return arts


def fleet_full_before(extra_before=None):
    before = {
        "art/fleet--fleet-manager.arms": f("%.0f 900\n" % (NOW - 30), NOW - 30),
        "art/digest.txt": f(DIGEST_OK, NOW - 30),
        "stub/liveness-fleet--fleet-manager.json": f(ARMS_OK, NOW - 1000),
        "state/" + FLEET_SLUG + ".json": receipt(
            FLEET_SUBJECT, window_started_at=NOW - 1000.0, fields={
                "re-arm": "<ROOT>/art/fleet--fleet-manager.arms",
                "digest": "<ROOT>/art/digest.txt",
            }),
    }
    if extra_before:
        before.update(extra_before)
    return with_stub(before)


def run_case(module_path, name, argv, before, env=None, dirs=None):
    root = pathlib.Path(tempfile_dir())
    root = pathlib.Path(os.path.realpath(str(root)))
    for directory in dirs or []:
        (root / directory).mkdir(parents=True, exist_ok=True)
    for rel, spec in before.items():
        path = root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(spec["content"].replace(ROOT_PLACEHOLDER, str(root)), encoding="utf-8")
        os.chmod(path, int(spec["mode"], 8))
        stamp = spec["mtime"] if spec.get("mtime") is not None else NOW
        os.utime(path, (stamp, stamp))
    effective_env = dict(BASE_ENV)
    if env:
        effective_env.update(env)
    effective_env = {k: v.replace(ROOT_PLACEHOLDER, str(root)) for k, v in effective_env.items()}
    saved_env = dict(os.environ)
    os.environ.clear()
    os.environ.update(effective_env)
    time.tzset()
    real_time = time.time
    real_replace = os.replace
    time.time = lambda: NOW

    def replace(src, dst):
        real_replace(src, dst)
        os.utime(dst, (NOW, NOW))

    os.replace = replace
    try:
        spec = importlib.util.spec_from_file_location("receipt_under_test", module_path)
        module = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(module)
        out, err = io.StringIO(), io.StringIO()
        old_argv = sys.argv
        sys.argv = ["manager-receipt"] + list(argv)
        try:
            with redirect_stdout(out), redirect_stderr(err):
                try:
                    rc = module.main()
                except SystemExit as exc:
                    rc = exc.code if isinstance(exc.code, int) else 1
        finally:
            sys.argv = old_argv
        stdout, stderr = out.getvalue(), err.getvalue()
    finally:
        time.time = real_time
        os.replace = real_replace
        os.environ.clear()
        os.environ.update(saved_env)

    def norm(text):
        return text.replace(str(root), ROOT_PLACEHOLDER)

    after = {}
    for path in sorted(root.rglob("*")):
        if path.is_file():
            rel = str(path.relative_to(root))
            after[rel] = norm(path.read_text(encoding="utf-8"))
    result = {
        "name": name,
        "argv": argv,
        "env": {k: v for k, v in (env or {}).items()},
        "before": {
            rel: {
                "content": spec["content"].replace(ROOT_PLACEHOLDER, ROOT_PLACEHOLDER),
                "mtime": spec.get("mtime"),
                "mode": spec["mode"],
            }
            for rel, spec in before.items()
        },
        "before_dirs": dirs or [],
        "stdout": norm(stdout),
        "stderr": norm(stderr),
        "exit": rc,
        "after": after,
    }
    shutil_rmtree(root)
    return result


def tempfile_dir():
    import tempfile
    directory = tempfile.mkdtemp(prefix="mreceipt-")
    global _TMP_DIRS
    _TMP_DIRS.append(directory)
    return directory


_TMP_DIRS = []


def shutil_rmtree(path):
    import shutil
    shutil.rmtree(path, ignore_errors=True)


def cases():
    out = []

    def add(name, argv, before=None, env=None, dirs=None):
        out.append(run_case(MODULE_PATH, name, argv, before or {}, env=env, dirs=dirs))

    # ---- usage errors -------------------------------------------------------
    add("help: --help", ["--help"])
    add("help: -h", ["-h"])
    add("usage: no mode", [])
    add("usage: two modes", ["--check", "--start", "--subject", "X"])
    add("usage: unknown flag", ["--check", "--bogus", "--subject", "X"])
    add("usage: invalid branch", ["--check", "--subject", "X", "--branch", "bad"])
    add("usage: tier with fleet", ["--check", "--subject", "X", "--branch", "fleet",
                                   "--tier", "topic"])
    add("usage: step wrong tier", ["--record", "--subject", "X", "--step", "digest",
                                   "--path", "/tmp/x"])
    add("usage: missing subject", ["--check"])
    add("usage: only outside debt", ["--check", "--subject", "X", "--only", "digest"])
    add("usage: force outside finish", ["--check", "--subject", "X", "--force"])
    add("usage: reason without force", ["--finish", "--subject", "X", "--branch", "fleet",
                                        "--reason", "why"])
    add("usage: record missing path", ["--record", "--subject", "X", "--step", "drive"])
    add("usage: debt non-fleet", ["--debt", "--subject", "X"])
    add("usage: abandon non-fleet", ["--abandon", "--subject", "X", "--step", "digest"])
    add("usage: abandon no step", ["--abandon", "--subject", "X", "--branch", "fleet"])
    add("usage: gate no step", ["--gate", "--subject", "X"])
    add("usage: sweep-seconds non-fleet", ["--sweep-seconds", "10", "--subject", "X"])
    add("usage: handback non-fleet", ["--handback", "--subject", "X", "--round", "1"])
    add("usage: record-verdict branch", ["--record-verdict", "--subject", "X", "--branch",
                                         "fleet", "--goal", "G", "--vault", "V",
                                         "--verdict", "resume", "--session", "s"])
    add("usage: record-verdict no goal", ["--record-verdict", "--subject", "X",
                                          "--vault", "V", "--verdict", "resume",
                                          "--session", "s"])
    add("usage: record-verdict no vault", ["--record-verdict", "--subject", "X",
                                           "--goal", "G", "--verdict", "resume",
                                           "--session", "s"])
    add("usage: record-outcome no outcome", ["--record-outcome", "--subject", "X",
                                             "--goal", "G"])
    add("usage: finish force non-fleet", ["--finish", "--subject", "X", "--force",
                                          "--reason", "why"])
    add("usage: invalid verdict choice", ["--record-verdict", "--subject", "X",
                                          "--goal", "G", "--vault", "V",
                                          "--verdict", "nope", "--session", "s"])
    add("usage: invalid tier choice", ["--check", "--subject", "X", "--tier", "nope"])
    add("usage: invalid step choice", ["--record", "--subject", "X", "--step", "nope",
                                       "--path", "/tmp/x"])
    add("usage: invalid only choice", ["--debt", "--subject", "X", "--branch", "fleet",
                                       "--only", "sweep"])
    add("usage: missing value", ["--check", "--subject"])
    add("usage: start with value", ["--start=yes", "--subject", "X"])

    # ---- check: receipt missing / empty round -------------------------------
    add("check: no receipt", ["--check", "--topic", SUBJECT])
    add("check: open round no steps", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT)})
    add("check: full goal round green", ["--check", "--topic", SUBJECT],
        goal_full_before("goal"))
    add("check: full topic round green", ["--check", "--topic", SUBJECT, "--tier", "topic"],
        goal_full_before("topic"))
    add("check: topic skips drive is red", ["--check", "--topic", SUBJECT, "--tier", "topic"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
        }), "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
            "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40)})
    add("check: topic still owes sweep", ["--check", "--topic", SUBJECT, "--tier", "topic"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }), "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40),
            "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("check: missing artifact file", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/missing.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }), "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40),
            "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("check: artifact outside window", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }), "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 4000),
            "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40),
            "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("check: wrong shapes", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }), "art/needs-you.txt": f("stub\n", NOW - 40),
            "art/sweep.txt": f('{"header": ["Topic"]}\n', NOW - 40),
            "art/readings.json": f('{"recorded_at": 1, "feed_state": "weird", "rows": {}}', NOW - 40),
            "art/drive.txt": f("a summary\n", NOW - 40)})
    add("check: readings partial accepted", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }), "art/needs-you.txt": f("Nothing needs you.\n", NOW - 40),
            "art/sweep.txt": f("10:00 ✓ " + SUBJECT + " — 2 goals\n" + SWEEP_OK, NOW - 40),
            "art/readings.json": f(json.dumps({
                "recorded_at": NOW - 30, "feed_state": "partial",
                "rows": {"A task": {"liveness": "ABSENT", "in_flight": "unread",
                                    "feed": "unread", "external_wait": "unread"}}}), NOW - 40),
            "art/drive.txt": f("To open\nTo resume\n", NOW - 40)})
    add("check: refusal leg", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }), "art/needs-you.txt": f("WHO-NEEDS-ME-REFUSED: timed out\n", NOW - 40),
            "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40),
            "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("check: skip outranks refusal", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
        }), "art/needs-you.txt": f("WHO-NEEDS-ME-REFUSED: timed out\n", NOW - 40),
            "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40)})
    add("check: abandoned step excused", ["--check", "--topic", SUBJECT],
        {**goal_full_before("goal"),
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt",
                "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json",
            }),
            "state/" + SLUG + ".abandoned": f("%.3f drive\n" % (NOW - 20), NOW - 20)})
    add("check: abandoned step from earlier round ignored", ["--check", "--topic", SUBJECT],
        {**goal_full_before("goal"),
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt",
                "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json",
            }),
            "state/" + SLUG + ".abandoned": f("%.3f drive\n" % (NOW - 200), NOW - 200)})
    add("check: gated step excused", ["--check", "--topic", SUBJECT],
        {**goal_full_before("goal"),
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt",
                "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json",
            }),
            "state/" + SLUG + ".gated": f("%.3f drive\n" % (NOW - 20), NOW - 20)})
    add("check: non-finite abandonment ignored", ["--check", "--topic", SUBJECT],
        {**goal_full_before("goal"),
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt",
                "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json",
            }),
            "state/" + SLUG + ".abandoned": f("inf drive\nnan sweep\n", NOW - 20)})
    add("check: future abandonment ignored", ["--check", "--topic", SUBJECT],
        {**goal_full_before("goal"),
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt",
                "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json",
            }),
            "state/" + SLUG + ".abandoned": f("%.3f drive\n" % (NOW + 100), NOW - 20)})

    # ---- check: lapsed cadence / over budget / no artifact ------------------
    lapsed_before = {
        "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 100),
        "art/sweep.txt": f(SWEEP_OK, NOW - 100),
        "art/readings.json": f(READINGS_OK, NOW - 100),
        "art/drive.txt": f(DRIVE_OK, NOW - 100),
        "state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 2000.0, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }),
        "liveness/" + SLUG + ".cadence": f("900\n", NOW - 2000),
    }
    add("check: lapsed cadence complete round", ["--check", "--topic", SUBJECT], lapsed_before)
    add("check: lapsed cadence no artifact", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 2000.0),
         "liveness/" + SLUG + ".cadence": f("900\n", NOW - 2000)})
    add("check: lapsed cadence with skip", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 2000.0, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
        }), "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 100),
            "art/sweep.txt": f(SWEEP_OK, NOW - 100),
            "art/readings.json": f(READINGS_OK, NOW - 100),
            "liveness/" + SLUG + ".cadence": f("900\n", NOW - 2000)})
    ring = "".join("%d %d\n" % (NOW - 1000 + i * 10, 200 + i) for i in range(4))
    add("check: over budget verdict", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 400.0, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json",
            "drive": "<ROOT>/art/drive.txt",
        }),
         "state/" + SLUG + ".durations": f(ring, NOW - 100),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 5),
         "art/sweep.txt": f(SWEEP_OK, NOW - 5),
         "art/readings.json": f(READINGS_OK, NOW - 5),
         "art/drive.txt": f(DRIVE_OK, NOW - 5)})
    add("check: no-artifact verdict", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 400.0, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
        }),
         "state/" + SLUG + ".durations": f(ring, NOW - 100),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 30)})
    add("check: short round no sweep is incomplete", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
        }),
         "state/" + SLUG + ".durations": f(ring, NOW - 100),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 30)})
    add("check: empty fields past budget stays incomplete", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 400.0),
         "state/" + SLUG + ".durations": f(ring, NOW - 100)})

    # ---- fleet tier ---------------------------------------------------------
    add("fleet: full round green", ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        fleet_full_before())
    add("fleet: missing arm red", ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        fleet_full_before({"state/" + FLEET_SLUG + ".json": receipt(
            FLEET_SUBJECT, fields={"digest": "<ROOT>/art/digest.txt"})}))
    add("fleet: missing digest red", ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        fleet_full_before({"state/" + FLEET_SLUG + ".json": receipt(
            FLEET_SUBJECT, fields={"re-arm": "<ROOT>/art/fleet--fleet-manager.arms"})}))
    add("fleet: arm ring out of window red",
        ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        fleet_full_before({
            "art/fleet--fleet-manager.arms": f("%.0f 900\n%.0f 900\n" % (NOW - 7200, NOW - 5400), NOW - 5400),
            "stub/liveness-fleet--fleet-manager.json": f(json.dumps({
                "slack": 180, "period": 900, "period_ok": True,
                "arms": [[NOW - 7200, 900, False], [NOW - 5400, 900, False]]}), NOW - 1000),
        }))
    add("fleet: arm tail beat does not pay", ["--check", "--subject", FLEET_SUBJECT,
                                               "--branch", "fleet"],
        fleet_full_before({
            "stub/liveness-fleet--fleet-manager.json": f(json.dumps({
                "slack": 180, "period": 900, "period_ok": True,
                "arms": [[NOW - 30, 900, False]]}), NOW - 1000),
            "art/fleet--fleet-manager.arms.tail": f("%.0f\n" % (NOW - 30), NOW - 30),
        }))
    add("fleet: legacy column tail does not pay",
        ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        fleet_full_before({
            "stub/liveness-fleet--fleet-manager.json": f(json.dumps({
                "slack": 180, "period": 900, "period_ok": True,
                "arms": [[NOW - 30, 900, True]]}), NOW - 1000),
        }))
    add("fleet: digest stub red", ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        fleet_full_before({"art/digest.txt": f("ok\n", NOW - 30)}))
    add("fleet: never no-artifact", ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(
            FLEET_SUBJECT, round_started_at=NOW - 400.0, fields={"re-arm": "<ROOT>/art/fleet--fleet-manager.arms"}),
         "state/" + FLEET_SLUG + ".durations": f(ring, NOW - 100),
         "art/fleet--fleet-manager.arms": f("%.0f 900\n" % (NOW - 30), NOW - 30),
         "stub/liveness-fleet--fleet-manager.json": f(ARMS_OK, NOW - 1000)})
    add("fleet: unknown branch slug in receipt not found",
        ["--check", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + SLUG + ".json": receipt(FLEET_SUBJECT)})

    # ---- keepalive verdicts -------------------------------------------------
    verdict_receipt = receipt(SUBJECT, keepalive=[
        {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
         "session": "sess-12345678", "read_at": NOW - 50, "outcome": ""},
    ])
    add("keepalive: no outcome red", ["--check", "--topic", SUBJECT],
        {**goal_full_before("goal"),
         "state/" + SLUG + ".json": f(json.dumps({
             **json.loads(goal_full_before("goal")["state/" + SLUG + ".json"]["content"]),
             "keepalive": [{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
                            "session": "sess-12345678", "read_at": NOW - 50,
                            "outcome": ""}]}))})
    add("keepalive: unknown outcome red", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
            keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
                        "session": "sess-12345678", "read_at": NOW - 50,
                        "outcome": "refused:dirty-worktree"}]),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
         "art/sweep.txt": f(SWEEP_OK, NOW - 40),
         "art/readings.json": f(READINGS_OK, NOW - 40),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("keepalive: resume executed without stamp red", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
            keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
                        "session": "sess-12345678", "read_at": NOW - 50,
                        "outcome": "executed"}]),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
         "art/sweep.txt": f(SWEEP_OK, NOW - 40),
         "art/readings.json": f(READINGS_OK, NOW - 40),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("keepalive: resume executed with stamp green", ["--check", "--topic", SUBJECT],
        with_stub({
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
                keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
                            "session": "sess-12345678", "read_at": NOW - 50,
                            "outcome": "executed"}]),
            "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
            "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40),
            "art/drive.txt": f(DRIVE_OK, NOW - 40),
            "stub/keepalive-resumes.json": f(json.dumps({
                "sessions": [[NOW - 20, "sess-12345678"]]}), NOW - 1000)}))
    add("keepalive: stamp for another session red", ["--check", "--topic", SUBJECT],
        with_stub({
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
                keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
                            "session": "sess-12345678", "read_at": NOW - 50,
                            "outcome": "executed"}]),
            "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
            "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40),
            "art/drive.txt": f(DRIVE_OK, NOW - 40),
            "stub/keepalive-resumes.json": f(json.dumps({
                "sessions": [[NOW - 20, "other-session"]]}), NOW - 1000)}))
    add("keepalive: restart executed without spawn record red", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
            keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "restart",
                        "session": "sess-12345678", "read_at": NOW - 50,
                        "outcome": "executed"}]),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
         "art/sweep.txt": f(SWEEP_OK, NOW - 40),
         "art/readings.json": f(READINGS_OK, NOW - 40),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("keepalive: restart executed with spawn record green", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
            keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "restart",
                        "session": "sess-12345678", "read_at": NOW - 50,
                        "outcome": "executed"}]),
         "sessions/123.json": f(json.dumps({
             "sessionId": "sess-12345678", "startedAt": (NOW - 20) * 1000}), NOW - 1000),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
         "art/sweep.txt": f(SWEEP_OK, NOW - 40),
         "art/readings.json": f(READINGS_OK, NOW - 40),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("keepalive: deferred busy-target not skipped", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
            keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "restart",
                        "session": "sess-12345678", "read_at": NOW - 50,
                        "outcome": "deferred:busy-target"}]),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
         "art/sweep.txt": f(SWEEP_OK, NOW - 40),
         "art/readings.json": f(READINGS_OK, NOW - 40),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})

    # ---- start / finish / handback -----------------------------------------
    add("start: fresh round", ["--start", "--topic", SUBJECT])
    add("start: previous closed carries pair", ["--start", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(
            SUBJECT, round_started_at=NOW - 500.0, round_ended_at=NOW - 100.0,
            fields={"sweep": "/old"})})
    add("start: previous open goal round carries end", ["--start", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, NOW - 100, round_started_at=NOW - 500.0,
                                            fields={"sweep": "/old"})})
    add("start: previous goal open carries receipt mtime", ["--start", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 500.0)})
    add("start: fleet open no handback absorbed",
        ["--start", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT, round_started_at=NOW - 60.0),
         "liveness/" + FLEET_SLUG + ".cadence": f("900\n", NOW - 60)})
    add("start: fleet lapsed open absorbed with lapsed line",
        ["--start", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(
            FLEET_SUBJECT, round_started_at=NOW - 2000.0,
            fields={"digest": "<ROOT>/art/digest.txt"}),
         "art/digest.txt": f(DIGEST_OK, NOW - 100),
         "liveness/" + FLEET_SLUG + ".cadence": f("900\n", NOW - 2000)})
    add("start: fleet open with handback proceeds",
        ["--start", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT, round_started_at=NOW - 100.0),
         "handback/" + ("%.6f" % (NOW - 100.0)) + ".round": f("ended_at=%.6f\n" % (NOW - 50), NOW - 50)})
    add("start: fleet forced finish not in flight",
        ["--start", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(
            FLEET_SUBJECT, round_started_at=NOW - 100.0,
            forced_finish={"at": NOW - 50, "reason": "gone"})})
    add("finish: no round", ["--finish", "--topic", SUBJECT])
    add("finish: already closed", ["--finish", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_ended_at=NOW - 100.0)})
    add("finish: goal closes", ["--finish", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT)})
    add("finish: fleet refused without handback",
        ["--finish", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)})
    add("finish: fleet closes with handback",
        ["--finish", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT, round_started_at=NOW - 100.0),
         "handback/" + ("%.6f" % (NOW - 100.0)) + ".round": f("ended_at=%.6f\n" % (NOW - 50), NOW - 50)})
    add("finish: force records reason", ["--finish", "--subject", FLEET_SUBJECT,
                                         "--branch", "fleet", "--force", "--reason", "dead"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)})
    add("finish: force without reason refused", ["--finish", "--subject", FLEET_SUBJECT,
                                                 "--branch", "fleet", "--force"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)})
    add("finish: force records even after handback",
        ["--finish", "--subject", FLEET_SUBJECT, "--branch", "fleet", "--force",
         "--reason", "late"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT, round_started_at=NOW - 100.0),
         "handback/" + ("%.6f" % (NOW - 100.0)) + ".round": f("ended_at=%.6f\n" % (NOW - 50), NOW - 50)})
    add("handback: writes file", ["--handback", "--subject", FLEET_SUBJECT,
                                  "--branch", "fleet", "--round", "%.6f" % (NOW - 100.0),
                                  "--text", "summary\n"])
    add("handback: keeps first end", ["--handback", "--subject", FLEET_SUBJECT,
                                      "--branch", "fleet", "--round", "%.6f" % (NOW - 100.0),
                                      "--text", "second\n"],
        {"handback/" + ("%.6f" % (NOW - 100.0)) + ".round": f(
            "ended_at=%.6f\nold\n" % (NOW - 50), NOW - 50)})
    add("handback: missing round", ["--handback", "--subject", FLEET_SUBJECT,
                                    "--branch", "fleet"])
    add("handback: nonnumeric round", ["--handback", "--subject", FLEET_SUBJECT,
                                       "--branch", "fleet", "--round", "abc"])

    # ---- record / record-sweep-seconds -------------------------------------
    add("record: no round", ["--record", "--topic", SUBJECT, "--step", "drive",
                             "--path", "/tmp/x"])
    add("record: records step", ["--record", "--topic", SUBJECT, "--step", "drive",
                                 "--path", "<ROOT>/art/drive.txt"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={"needs-you": "/n"}),
         "art/drive.txt": f(DRIVE_OK, NOW - 10)})
    add("record: completes round writes duration", ["--record", "--topic", SUBJECT,
                                                    "--step", "drive",
                                                    "--path", "<ROOT>/art/drive.txt"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 60.0, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json"}),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 50),
         "art/sweep.txt": f(SWEEP_OK, NOW - 50),
         "art/readings.json": f(READINGS_OK, NOW - 50),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("record: duplicate round not duplicated", ["--record", "--topic", SUBJECT,
                                                   "--step", "drive",
                                                   "--path", "<ROOT>/art/drive.txt"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 60.0, fields={
            "needs-you": "<ROOT>/art/needs-you.txt",
            "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json"}),
         "state/" + SLUG + ".durations": f("%d 59\n" % (NOW - 1), NOW - 100),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 50),
         "art/sweep.txt": f(SWEEP_OK, NOW - 50),
         "art/readings.json": f(READINGS_OK, NOW - 50),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("sweep-seconds: fleet records", ["--sweep-seconds", "12.7", "--subject",
                                         FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)})
    add("sweep-seconds: no round", ["--sweep-seconds", "12", "--subject", FLEET_SUBJECT,
                                    "--branch", "fleet"])
    add("sweep-seconds: invalid number", ["--sweep-seconds", "abc", "--subject",
                                          FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)})
    add("sweep-seconds: negative", ["--sweep-seconds", "-5", "--subject",
                                    FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)})
    add("sweep-seconds: nan", ["--sweep-seconds", "nan", "--subject",
                               FLEET_SUBJECT, "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)})

    # ---- record-verdict / record-outcome -----------------------------------
    add("verdict: records", ["--record-verdict", "--topic", SUBJECT, "--goal", "Goal A",
                             "--vault", "<ROOT>/vault", "--verdict", "resume",
                             "--session", "sess-12345678"],
        {"state/" + SLUG + ".json": receipt(SUBJECT)})
    add("verdict: duplicate already owed", ["--record-verdict", "--topic", SUBJECT,
                                            "--goal", "Goal A", "--vault", "<ROOT>/vault",
                                            "--verdict", "resume", "--session", "sess-12345678"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, keepalive=[
            {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
             "session": "sess-12345678", "read_at": NOW - 10, "outcome": ""}])})
    add("verdict: no round", ["--record-verdict", "--topic", SUBJECT, "--goal", "Goal A",
                              "--vault", "<ROOT>/vault", "--verdict", "resume",
                              "--session", "sess-12345678"])
    add("verdict: no session", ["--record-verdict", "--topic", SUBJECT, "--goal", "Goal A",
                                "--vault", "<ROOT>/vault", "--verdict", "resume"],
        {"state/" + SLUG + ".json": receipt(SUBJECT)})
    add("outcome: executed", ["--record-outcome", "--topic", SUBJECT, "--goal", "Goal A",
                              "--outcome", "executed"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, keepalive=[
            {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
             "session": "sess-12345678", "read_at": NOW - 10, "outcome": ""}])})
    add("outcome: refused token", ["--record-outcome", "--topic", SUBJECT, "--goal",
                                   "Goal A", "--outcome", "refused:dirty-worktree"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, keepalive=[
            {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "restart",
             "session": "sess-12345678", "read_at": NOW - 10, "outcome": ""}])})
    add("outcome: invalid token", ["--record-outcome", "--topic", SUBJECT, "--goal",
                                   "Goal A", "--outcome", "refused:start-rate"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, keepalive=[
            {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "restart",
             "session": "sess-12345678", "read_at": NOW - 10, "outcome": ""}])})
    add("outcome: no open verdict", ["--record-outcome", "--topic", SUBJECT, "--goal",
                                     "Goal A", "--outcome", "executed"],
        {"state/" + SLUG + ".json": receipt(SUBJECT)})
    add("outcome: no round", ["--record-outcome", "--topic", SUBJECT, "--goal",
                              "Goal A", "--outcome", "executed"])
    add("outcome: filters by verdict", ["--record-outcome", "--topic", SUBJECT, "--goal",
                                        "Goal A", "--outcome", "executed",
                                        "--verdict", "restart"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, keepalive=[
            {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
             "session": "sess-12345678", "read_at": NOW - 10, "outcome": ""}])})

    # ---- debt / abandon / gate ---------------------------------------------
    add("debt: owed steps exit 12", ["--debt", "--subject", FLEET_SUBJECT,
                                     "--branch", "fleet"],
        fleet_full_before({"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)}))
    add("debt: clear exit 0", ["--debt", "--subject", FLEET_SUBJECT, "--branch", "fleet"],
        fleet_full_before())
    add("debt: only scopes gate", ["--debt", "--subject", FLEET_SUBJECT,
                                   "--branch", "fleet", "--only", "digest"],
        fleet_full_before({"state/" + FLEET_SLUG + ".json": receipt(FLEET_SUBJECT)}))
    add("debt: carried file with no receipt", ["--debt", "--subject", FLEET_SUBJECT,
                                               "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".debt": f("digest\n", NOW - 100)})
    add("debt: unreadable file", ["--debt", "--subject", FLEET_SUBJECT,
                                  "--branch", "fleet"],
        {"state/" + FLEET_SLUG + ".debt/placeholder": f("", NOW - 100)})
    add("debt: re-evaluates in-progress round", ["--debt", "--subject", FLEET_SUBJECT,
                                                 "--branch", "fleet"],
        fleet_full_before({"state/" + FLEET_SLUG + ".debt": f("digest\n", NOW - 100)}))
    add("abandon: pays step", ["--abandon", "--subject", FLEET_SUBJECT,
                               "--branch", "fleet", "--step", "digest"],
        {"state/" + FLEET_SLUG + ".debt": f("digest\nre-arm\n", NOW - 100)})
    add("abandon: unknown step", ["--abandon", "--subject", FLEET_SUBJECT,
                                  "--branch", "fleet", "--step", "digest"],
        {"state/" + FLEET_SLUG + ".debt": f("re-arm\n", NOW - 100)})
    add("abandon: no debt file", ["--abandon", "--subject", FLEET_SUBJECT,
                                  "--branch", "fleet", "--step", "digest"])
    add("gate: records step", ["--gate", "--topic", SUBJECT, "--step", "readings"],
        dirs=["state"])
    add("gate: fleet step", ["--gate", "--subject", FLEET_SUBJECT, "--branch", "fleet",
                             "--step", "digest"], dirs=["state"])

    # ---- render-cached / snapshot / count ----------------------------------
    add("render-cached: goal cached payload", ["--render-cached", "--topic", SUBJECT],
        {"predispatch/" + SLUG + ".table": f(
            "10:00 ✓ " + SUBJECT + " — 2 goals\n" + SWEEP_OK, NOW - 100)})
    add("render-cached: goal payload keeps top border", ["--render-cached", "--topic",
                                                         SUBJECT],
        {"predispatch/" + SLUG + ".table": f(SWEEP_OK, NOW - 100)})
    add("render-cached: topic cached payload", ["--render-cached", "--topic", SUBJECT,
                                                "--tier", "topic"],
        {"state/" + SLUG + ".sweep": f("10:00 ✓ x — 1 goal\n" + SWEEP_OK, NOW - 100)})
    add("render-cached: missing payload fallback goal", ["--render-cached", "--topic",
                                                         SUBJECT],
        {"predispatch/" + SLUG + ".tracked.txt": f("Task A\nTask B\n", NOW - 100)})
    add("render-cached: missing payload fallback topic", ["--render-cached", "--topic",
                                                          SUBJECT, "--tier", "topic"],
        {"predispatch/" + SLUG + ".tracked.txt": f("Task A\n", NOW - 100)})
    add("render-cached: marker-only payload fallback", ["--render-cached", "--topic",
                                                        SUBJECT],
        {"predispatch/" + SLUG + ".table": f("10:00 ✓ marker only\n", NOW - 100)})
    add("render-cached: empty payload fallback", ["--render-cached", "--topic", SUBJECT],
        {"predispatch/" + SLUG + ".table": f("", NOW - 100)})
    add("snapshot: copies payload", ["--snapshot", "--topic", SUBJECT],
        {"predispatch/" + SLUG + ".table": f(SWEEP_OK, NOW - 100)})
    add("snapshot: missing payload", ["--snapshot", "--topic", SUBJECT])
    add("snapshot: topic tier", ["--snapshot", "--topic", SUBJECT, "--tier", "topic"],
        {"state/" + SLUG + ".sweep": f(SWEEP_OK, NOW - 100)})
    add("count: baseline no prev", ["--count", "--topic", SUBJECT])
    add("count: moved row", ["--count", "--topic", SUBJECT],
        {"predispatch/" + SLUG + ".table": f(
            "┌──────┬────────┬───────┬─────┬──────┐\n"
            "│ Topic │ Status │ Phase │ Met │ Session │\n"
            "├──────┼────────┼───────┼─────┼──────┤\n"
            "│ Row  │ done   │ exec  │ 1/2 │ [a]  │\n"
            "└──────┴────────┴───────┴─────┴──────┘\n", NOW - 10),
         "predispatch/" + SLUG + ".table.prev": f(
            "┌──────┬────────┬───────┬─────┬──────┐\n"
            "│ Topic │ Status │ Phase │ Met │ Session │\n"
            "├──────┼────────┼───────┼─────┼──────┤\n"
            "│ Row  │ running│ plan  │ 0/2 │ [b]  │\n"
            "└──────┴────────┴───────┴─────┴──────┘\n", NOW - 100)})
    add("count: no change zero", ["--count", "--topic", SUBJECT],
        {"predispatch/" + SLUG + ".table": f(
            "┌──────┬────────┬───────┬─────┬──────┐\n"
            "│ Topic │ Status │ Phase │ Met │ Session │\n"
            "├──────┼────────┼───────┼─────┼──────┤\n"
            "│ Row  │ running│ plan  │ 0/2 │ [a]  │\n"
            "└──────┴────────┴───────┴─────┴──────┘\n", NOW - 10),
         "predispatch/" + SLUG + ".table.prev": f(
            "┌──────┬────────┬───────┬─────┬──────┐\n"
            "│ Topic │ Status │ Phase │ Met │ Session │\n"
            "├──────┼────────┼───────┼─────┼──────┤\n"
            "│ Row  │ running│ plan  │ 0/2 │ [b]  │\n"
            "└──────┴────────┴───────┴─────┴──────┘\n", NOW - 100)})
    add("count: topic frame", ["--count", "--topic", SUBJECT, "--tier", "topic"],
        {"state/" + SLUG + ".sweep": f(
            "┌──────┬────────┬───────┬─────┬─────────┐\n"
            "│ Goal │ Status │ Phase │ Met │ Manager │\n"
            "├──────┼────────┼───────┼─────┼─────────┤\n"
            "│ G    │ done   │ exec  │ 1/2 │ m       │\n"
            "└──────┴────────┴───────┴─────┴─────────┘\n", NOW - 10),
         "state/" + SLUG + ".sweep.prev": f(
            "┌──────┬────────┬───────┬─────┬─────────┐\n"
            "│ Goal │ Status │ Phase │ Met │ Manager │\n"
            "├──────┼────────┼───────┼─────┼─────────┤\n"
            "│ G    │ run    │ plan  │ 0/2 │ m       │\n"
            "└──────┴────────┴───────┴─────┴─────────┘\n", NOW - 100)})
    add("count: unparseable frame refuses", ["--count", "--topic", SUBJECT],
        {"predispatch/" + SLUG + ".table": f("not a table\n", NOW - 10),
         "predispatch/" + SLUG + ".table.prev": f("not a table\n", NOW - 100)})
    add("count: missing payload refuses", ["--count", "--topic", SUBJECT],
        {"predispatch/" + SLUG + ".table.prev": f(SWEEP_OK, NOW - 100)})

    # ---- tokens -------------------------------------------------------------
    transcript = "\n".join([
        json.dumps({"timestamp": "2025-10-09T01:00:10Z",
                    "message": {"id": "m1", "usage": {"output_tokens": 10}}}),
        json.dumps({"timestamp": "2025-10-09T01:00:11Z",
                    "message": {"id": "m1", "usage": {"output_tokens": 10}}}),
        json.dumps({"timestamp": "2025-10-09T01:00:12Z",
                    "message": {"id": "m2", "usage": {"output_tokens": 7}}}),
        json.dumps({"timestamp": "2025-10-09T00:50:00Z",
                    "message": {"id": "old", "usage": {"output_tokens": 99}}}),
    ]) + "\n"
    tokens_receipt = receipt(
        SUBJECT, round_started_at=NOW - 10.0,
        previous_round_started_at=NOW - 100.0, previous_round_ended_at=NOW - 50.0)
    # NOW is 2025-10-09T08:53:20Z; the window is NOW-100 .. NOW-50 = 08:51:40..08:52:30.
    # Use timestamps inside that window for the Go/Python parity.
    transcript = "\n".join([
        json.dumps({"timestamp": "2025-10-09T08:52:00Z",
                    "message": {"id": "m1", "usage": {"output_tokens": 10}}}),
        json.dumps({"timestamp": "2025-10-09T08:52:01Z",
                    "message": {"id": "m1", "usage": {"output_tokens": 10}}}),
        json.dumps({"timestamp": "2025-10-09T08:52:02Z",
                    "message": {"id": "m2", "usage": {"output_tokens": 7}}}),
        json.dumps({"timestamp": "2025-10-09T08:40:00Z",
                    "message": {"id": "old", "usage": {"output_tokens": 99}}}),
    ]) + "\n"
    add("tokens: sums deduped window", ["--tokens", "--topic", SUBJECT, "--session",
                                        "sess-12345678"],
        {"state/" + SLUG + ".json": tokens_receipt,
         "projects/proj/sess-12345678.jsonl": f(transcript, NOW - 100),
         "projects/proj/sess-12345678/subagents/a.jsonl": f(json.dumps({
             "timestamp": "2025-10-09T08:52:10Z",
             "message": {"id": "m3", "usage": {"output_tokens": 5}}}) + "\n", NOW - 100)})
    add("tokens: baseline", ["--tokens", "--topic", SUBJECT, "--session", "s"],
        {"state/" + SLUG + ".json": receipt(SUBJECT)})
    add("tokens: no previous end", ["--tokens", "--topic", SUBJECT, "--session", "s"],
        {"state/" + SLUG + ".json": receipt(
            SUBJECT, previous_round_started_at=NOW - 100.0)})
    add("tokens: no round", ["--tokens", "--topic", SUBJECT, "--session", "s"])
    add("tokens: no session", ["--tokens", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": tokens_receipt})
    add("tokens: no transcript", ["--tokens", "--topic", SUBJECT, "--session", "s"],
        {"state/" + SLUG + ".json": tokens_receipt})
    add("tokens: env session", ["--tokens", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": tokens_receipt,
         "projects/proj/sess-env.jsonl": f(transcript, NOW - 100)},
        env={"CLAUDE_CODE_SESSION_ID": "sess-env"})

    # ---- budget -------------------------------------------------------------
    add("budget: left", ["--budget", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 100.0),
         "liveness/" + SLUG + ".cadence": f("900\n", NOW - 100)})
    add("budget: spent", ["--budget", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 2000.0),
         "liveness/" + SLUG + ".cadence": f("900\n", NOW - 100)})
    add("budget: no round", ["--budget", "--topic", SUBJECT])
    add("budget: observed period basis", ["--budget", "--topic", SUBJECT],
        with_stub({
            "state/" + SLUG + ".json": receipt(SUBJECT, round_started_at=NOW - 100.0),
            "liveness/goal--" + SLUG + ".cadence": f("900\n", NOW - 100),
            "stub/liveness-goal--" + SLUG + ".json": f(json.dumps({
                "slack": 180, "period": 900, "period_ok": True, "arms": []}), NOW - 1000),
        }))
    # ---- prefix matching and slug matching ---------------------------------
    add("keepalive: resume stamp matches 8-char prefix", ["--check", "--topic", SUBJECT],
        with_stub({
            "state/" + SLUG + ".json": receipt(SUBJECT, fields={
                "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
                "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
                keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
                            "session": "sess-12345678", "read_at": NOW - 50,
                            "outcome": "executed"}]),
            "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
            "art/sweep.txt": f(SWEEP_OK, NOW - 40),
            "art/readings.json": f(READINGS_OK, NOW - 40),
            "art/drive.txt": f(DRIVE_OK, NOW - 40),
            "stub/keepalive-resumes.json": f(json.dumps({
                "sessions": [[NOW - 20, "sess-123"]]}), NOW - 1000)}))
    add("keepalive: restart spawn record matches prefix", ["--check", "--topic", SUBJECT],
        {"state/" + SLUG + ".json": receipt(SUBJECT, fields={
            "needs-you": "<ROOT>/art/needs-you.txt", "sweep": "<ROOT>/art/sweep.txt",
            "readings": "<ROOT>/art/readings.json", "drive": "<ROOT>/art/drive.txt"},
            keepalive=[{"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "restart",
                        "session": "sess-12345678", "read_at": NOW - 50,
                        "outcome": "executed"}]),
         "sessions/123.json": f(json.dumps({
             "sessionId": "sess-123", "startedAt": (NOW - 20) * 1000}), NOW - 1000),
         "art/needs-you.txt": f(NEEDS_YOU_OK, NOW - 40),
         "art/sweep.txt": f(SWEEP_OK, NOW - 40),
         "art/readings.json": f(READINGS_OK, NOW - 40),
         "art/drive.txt": f(DRIVE_OK, NOW - 40)})
    add("outcome: matches goal by slug", ["--record-outcome", "--topic", SUBJECT,
                                          "--goal", "goal a", "--outcome", "executed"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, keepalive=[
            {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
             "session": "sess-12345678", "read_at": NOW - 10, "outcome": ""}])})
    add("outcome: unknown token lists vocabulary", ["--record-outcome", "--topic", SUBJECT,
                                                    "--goal", "Goal A",
                                                    "--outcome", "deferred:busy-target"],
        {"state/" + SLUG + ".json": receipt(SUBJECT, keepalive=[
            {"goal": "Goal A", "vault": "<ROOT>/vault", "verdict": "resume",
             "session": "sess-12345678", "read_at": NOW - 10, "outcome": ""}])})

    return out


def main(argv):
    global MODULE_PATH
    if len(argv) != 3:
        print("usage: capture.py <python-helper> <out.json>", file=sys.stderr)
        return 2
    MODULE_PATH = os.path.abspath(argv[1])
    out_path = pathlib.Path(argv[2])
    out_path.parent.mkdir(parents=True, exist_ok=True)
    captured = cases()
    out_path.write_text(json.dumps({"cases": captured}, indent=1, ensure_ascii=False) + "\n",
                        encoding="utf-8")
    print("captured %d cases -> %s" % (len(captured), out_path))
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
