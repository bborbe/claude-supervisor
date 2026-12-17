#!/usr/bin/env python3
"""Capture the parity fixture for `service-guard` from the PYTHON, before deletion.

The script exposes `main(argv, runner=run, sleep=time.sleep)` — both instruments are
injectable — so the capture drives it with a STUB RUNNER rather than stubbing four
binaries on PATH. That is the only way to pin the measurement contract:

  * `footprint -p <pid>` is the footprint instrument, never `ps -o rss` (the two diverge
    by more than an order of magnitude on macOS);
  * `ps -o pcpu=` is sampled `CPU_SAMPLES` times and compared as a MEDIAN, so `sleep` is
    stubbed to a no-op and the five readings are scripted per case.

Each case records the config it was run against, the argv, the stub's per-command
outputs, and the run's three streams plus exit code. The stub also records the CALL
ORDER, because `--apply`'s reopen has a load-bearing sequence (phase, clear
`completed_date`, status LAST) that a stdout comparison cannot see.

Usage: python3 testdata/cmdhelpers/capture_batch18.py > testdata/cmdhelpers/service_guard.json
"""
import importlib.util
import io
import json
import os
import shutil
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.abspath(os.path.join(HERE, "..", ".."))
SCRIPT = os.path.join(REPO, "scripts", "service-guard.py")


def load_module():
    spec = importlib.util.spec_from_file_location("service_guard", SCRIPT)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


def build_case(name, services, argv_extra=None, responses=None, failing=None):
    """Run the Python's main() against a stub runner and record the outcome."""
    module = load_module()
    root = tempfile.mkdtemp(prefix="service-guard-")
    config = os.path.join(root, "config.json")
    with io.open(config, "w", encoding="utf-8") as handle:
        json.dump(services, handle, indent=2)

    responses = responses or {}
    failing = failing or {}
    calls = []

    def stub(cmd):
        joined = " ".join(str(part) for part in cmd)
        calls.append(joined)
        for prefix, code in failing.items():
            if joined.startswith(prefix):
                raise module.subprocess.CalledProcessError(code, cmd)
        for prefix, output in responses.items():
            if joined.startswith(prefix):
                return output
        raise module.subprocess.CalledProcessError(1, cmd)

    out, err = io.StringIO(), io.StringIO()
    real_out, real_err = sys.stdout, sys.stderr
    sys.stdout, sys.stderr = out, err
    try:
        exit_code = module.main(
            ["--config", config] + (argv_extra or []),
            runner=stub,
            sleep=lambda _seconds: None,
        )
    finally:
        sys.stdout, sys.stderr = real_out, real_err
        shutil.rmtree(root, ignore_errors=True)

    return {
        "name": name,
        "services": services,
        "argv": argv_extra or [],
        "responses": responses,
        "failing": failing,
        "stdout": out.getvalue().replace(config, "<CONFIG>").replace(root, "<ROOT>"),
        "stderr": err.getvalue().replace(config, "<CONFIG>").replace(root, "<ROOT>"),
        "exit": exit_code,
        "calls": calls,
    }


PID_SERVICE = [{
    "label": "com.example.svc", "max_footprint_mb": 150, "max_cpu_pct": 5,
    "task": "Some Task", "vault": "private-personal",
}]

LAUNCHCTL_OK = '{\n\t"PID" = 4242;\n}'
FOOTPRINT_OK = '  phys_footprint: 100 MB'
FOOTPRINT_BIG = '  phys_footprint: 200 MB'
CPU_OK = "2.0\n"
CPU_BIG = "40.0\n"

CASES = [
    build_case(
        "an OK reading",
        PID_SERVICE,
        responses={
            "launchctl list": LAUNCHCTL_OK,
            "footprint -p 4242": FOOTPRINT_OK,
            "ps -o pcpu= -p 4242": CPU_OK,
        },
    ),
    build_case(
        "a footprint breach",
        PID_SERVICE,
        responses={
            "launchctl list": LAUNCHCTL_OK,
            "footprint -p 4242": FOOTPRINT_BIG,
            "ps -o pcpu= -p 4242": CPU_OK,
        },
    ),
    build_case(
        "a cpu breach",
        PID_SERVICE,
        responses={
            "launchctl list": LAUNCHCTL_OK,
            "footprint -p 4242": FOOTPRINT_OK,
            "ps -o pcpu= -p 4242": CPU_BIG,
        },
    ),
    build_case(
        "a service that is not running is UNKNOWN, never OK",
        PID_SERVICE,
        responses={"launchctl list": "{\n}"},
    ),
    build_case(
        "an unreadable footprint is UNKNOWN",
        PID_SERVICE,
        responses={"launchctl list": LAUNCHCTL_OK, "footprint -p 4242": "nothing here"},
    ),
    build_case(
        "a disabled entry reads OFF",
        [dict(PID_SERVICE[0], enabled=False)],
        responses={},
    ),
    build_case(
        "a pattern entry aggregates its instances",
        [{
            "name": "worker.py", "match": {"pgrep": "worker.py"},
            "max_footprint_mb": 150, "max_cpu_pct": 5,
            "task": "Some Task", "vault": "private-personal",
        }],
        responses={
            "pgrep -f worker.py": "11\n22\n",
            "footprint -p 11": "  phys_footprint: 40 MB",
            "footprint -p 22": "  phys_footprint: 90 MB",
            "ps -o pcpu= -p 11": "1.0\n",
            "ps -o pcpu= -p 22": "2.0\n",
        },
    ),
    build_case(
        "a pattern that matches nothing is UNKNOWN",
        [{
            "name": "worker.py", "match": {"pgrep": "worker.py"},
            "max_footprint_mb": 150, "task": "Some Task", "vault": "private-personal",
        }],
        failing={"pgrep -f worker.py": 1},
    ),
    build_case(
        "a malformed config is REFUSED",
        [{"max_footprint_mb": 150, "task": "Some Task", "vault": "private-personal"}],
        responses={},
    ),
    build_case(
        "a config that is not a list is REFUSED",
        {"label": "x"},
        responses={},
    ),
    build_case(
        "a zero bar is REFUSED",
        [dict(PID_SERVICE[0], max_footprint_mb=0)],
        responses={},
    ),
    build_case(
        "no config file prints no config and exits 0",
        [],
        argv_extra=["--config", "/nonexistent/service-guard.json"],
        responses={},
    ),
    build_case(
        "apply reopens a completed row, status last",
        PID_SERVICE,
        argv_extra=["--apply"],
        responses={
            "launchctl list": LAUNCHCTL_OK,
            "footprint -p 4242": FOOTPRINT_BIG,
            "ps -o pcpu= -p 4242": CPU_OK,
            'vault-cli --vault private-personal task get Some Task status --output json':
                '{"value": "completed"}',
            "vault-cli --vault private-personal task set Some Task phase execution": "",
            "vault-cli --vault private-personal task clear Some Task completed_date": "",
            "vault-cli --vault private-personal task set Some Task status in_progress": "",
        },
    ),
    build_case(
        "apply leaves an aborted row alone",
        PID_SERVICE,
        argv_extra=["--apply"],
        responses={
            "launchctl list": LAUNCHCTL_OK,
            "footprint -p 4242": FOOTPRINT_BIG,
            "ps -o pcpu= -p 4242": CPU_OK,
            'vault-cli --vault private-personal task get Some Task status --output json':
                '{"value": "aborted"}',
        },
    ),
    build_case(
        "apply leaves an already-open row alone",
        PID_SERVICE,
        argv_extra=["--apply"],
        responses={
            "launchctl list": LAUNCHCTL_OK,
            "footprint -p 4242": FOOTPRINT_BIG,
            "ps -o pcpu= -p 4242": CPU_OK,
            'vault-cli --vault private-personal task get Some Task status --output json':
                '{"value": "in_progress"}',
        },
    ),
]

json.dump(CASES, sys.stdout, indent=2, ensure_ascii=False)
sys.stdout.write("\n")
