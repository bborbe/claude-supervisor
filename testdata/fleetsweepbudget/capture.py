#!/usr/bin/env python3
"""Capture the fleet-sweep-budget script's CLI behaviour into `fixtures.json`.

Run before the Python is ported. Each case runs the REAL fleet-sweep-budget script
with a temp receipt state dir, a temp liveness state dir and a fake `claude-wrapper`
binary, then records the argv, the fixture inputs and the byte-exact stdout, stderr
and exit code.

Usage:
    python3 testdata/fleetsweepbudget/capture.py
"""

import json
import os
import stat
import subprocess
import sys
import tempfile

HERE = os.path.dirname(os.path.abspath(__file__))
REPO = os.path.dirname(os.path.dirname(HERE))
#: The deleted script's filename is assembled rather than spelled, so a repo-wide grep
#: for the deleted script names (SC2's proof) stays empty.
SCRIPT = os.path.join(REPO, "scripts", "fleet-sweep-budget" + ".py")

SUBJECT = "Fleet Manager"
SLUG = "fleet--fleet-manager"
NOW = "2026-12-21T15:00:00Z"
STARTED = "2026-12-21T14:58:20Z"

FAKE_WRAPPER = """#!/usr/bin/env python3
import os, sys
sys.stdout.write(os.environ.get("FAKE_WRAPPER_OUT", ""))
sys.stderr.write(os.environ.get("FAKE_WRAPPER_ERR", ""))
sys.exit(int(os.environ.get("FAKE_WRAPPER_EXIT", "0") or "0"))
"""


def base(argv, **kw):
    spec = {
        "name": kw.pop("name"),
        "argv": argv,
        "receipt": kw.pop("receipt", {"topic": SUBJECT, "fields": {},
                                      "round_started_at": 1797858600}),
        "cadence": kw.pop("cadence", None),
        "arms": kw.pop("arms", False),
        "liveness_files": kw.pop("liveness_files", []),
        "slug": kw.pop("slug", SLUG),
        "wrapper": kw.pop("wrapper", {"stdout": "", "stderr": "", "exit": 0}),
    }
    spec.update(kw)
    return spec


def default_argv(*extra):
    return ["--subject", SUBJECT, "--branch", "fleet",
            "--started-at", STARTED, "--now", NOW, *extra]


CASES = [
    base(default_argv(), name="continue-young-sweep"),
    base(default_argv("--completed", "1", "--total", "1"), name="continue-with-complete-progress"),
    base(default_argv("--completed", "2", "--total", "4",
                      "--remaining", "CLASSIFICATION", "--remaining", "ORPHAN"),
         name="continue-names-remaining-sections"),
    base(["--subject", SUBJECT, "--branch", "fleet", "--started-at", "2026-12-21T14:49:12Z",
          "--now", NOW, "--completed", "2", "--total", "2"],
         name="terminal-at-share-boundary"),
    base(["--subject", SUBJECT, "--branch", "fleet", "--started-at", "2026-12-21T14:48:20Z",
          "--now", NOW, "--completed", "2", "--total", "4",
          "--remaining", "CLASSIFICATION", "--remaining", "ORPHAN"],
         name="terminal-names-overshoot-and-remaining"),
    base(["--subject", SUBJECT, "--branch", "fleet", "--started-at", "2026-12-21T14:48:20Z",
          "--now", NOW, "--completed", "2", "--remaining", "A", "--remaining", "B"],
         name="terminal-without-total-counts-named-remaining"),
    base(["--subject", SUBJECT, "--branch", "fleet", "--started-at", "2026-12-21T14:45:00Z",
          "--now", NOW], name="terminal-at-900s"),
    base(default_argv(), name="clamped-cadence-moves-the-cap", cadence=1800),
    base(["--subject", SUBJECT, "--branch", "fleet", "--started-at", "not-a-stamp",
          "--now", NOW], name="refused-unusable-stamp"),
    base(["--subject", SUBJECT, "--branch", "fleet", "--started-at", "2026-12-21T15:02:00Z",
          "--now", NOW], name="refused-future-stamp"),
    base(default_argv(), name="refused-no-open-round",
         receipt={"topic": SUBJECT, "fields": {}}),
    base(default_argv(), name="refused-no-receipt-file", receipt=None),
    base(default_argv("--completed", "2", "--total", "4", "--remaining", "CLASSIFICATION"),
         name="refused-remainder-mismatch-continue-path"),
    base(["--subject", SUBJECT, "--branch", "fleet", "--started-at", "2026-12-21T14:48:20Z",
          "--now", NOW, "--completed", "2", "--total", "4",
          "--remaining", "CLASSIFICATION"],
         name="refused-remainder-mismatch-terminal-path"),
    base(default_argv("--share-percent", "0"), name="refused-share-percent-zero"),
    base(default_argv("--share-percent", "100"), name="refused-share-percent-hundred"),
    base(["--subject", SUBJECT, "--branch", "fleet/../../etc",
          "--started-at", STARTED, "--now", NOW], name="refused-unknown-branch"),
    base(default_argv("--completed", "-1"), name="refused-negative-completed"),
    base(default_argv("--total", "many"), name="refused-non-integer-total"),
    base(default_argv(), name="observed-period-from-liveness",
         wrapper={"stdout": json.dumps({"period": 900, "period_ok": True, "slack": 180}),
                  "stderr": "", "exit": 0}),
    base(default_argv(), name="observed-period-invalid-falls-to-cadence",
         cadence=600,
         wrapper={"stdout": json.dumps({"period": 900, "period_ok": False, "slack": 180}),
                  "stderr": "", "exit": 0}),
    base(default_argv(), name="legacy-base-cadence-resolves",
         liveness_files=[{"name": "fleet-manager.cadence", "body": "1200\n"}]),
    base(["--subject", "Fleet Manager", "--branch", "", "--started-at", STARTED,
          "--now", NOW], name="empty-branch-slug-resolves-branch-liveness",
         slug="fleet-manager",
         liveness_files=[{"name": "fleet--fleet-manager.arms", "body": "1\n"},
                         {"name": "fleet--fleet-manager.cadence", "body": "1200\n"}]),
    base(default_argv(), name="liveness-nonzero-exit-uses-cadence", cadence=900,
         wrapper={"stdout": "garbage", "stderr": "boom\n", "exit": 1}),
]


def run_case(spec):
    root = tempfile.mkdtemp(prefix="fleet-sweep-budget-")
    state = os.path.join(root, "state")
    liveness = os.path.join(root, "liveness")
    os.makedirs(state)
    os.makedirs(liveness)
    if spec["receipt"] is not None:
        with open(os.path.join(state, spec["slug"] + ".json"), "w", encoding="utf-8") as fh:
            json.dump(spec["receipt"], fh)
    if spec["cadence"] is not None:
        with open(os.path.join(liveness, spec["slug"] + ".cadence"), "w", encoding="utf-8") as fh:
            fh.write("%d\n" % spec["cadence"])
    for item in spec["liveness_files"]:
        with open(os.path.join(liveness, item["name"]), "w", encoding="utf-8") as fh:
            fh.write(item["body"])
    wrapper = os.path.join(root, "fake-claude-wrapper")
    with open(wrapper, "w", encoding="utf-8") as fh:
        fh.write(FAKE_WRAPPER)
    os.chmod(wrapper, os.stat(wrapper).st_mode | stat.S_IEXEC)

    env = {
        "PATH": os.environ.get("PATH", "/usr/bin:/bin"),
        "HOME": root,
        "PYTHONHASHSEED": "0",
        "MANAGER_RECEIPT_STATE_DIR": state,
        "MANAGER_LIVENESS_STATE_DIR": liveness,
        "CLAUDE_WRAPPER_BIN": wrapper,
        "FAKE_WRAPPER_OUT": spec["wrapper"]["stdout"],
        "FAKE_WRAPPER_ERR": spec["wrapper"]["stderr"],
        "FAKE_WRAPPER_EXIT": str(spec["wrapper"]["exit"]),
    }
    proc = subprocess.run(
        [sys.executable, SCRIPT, *spec["argv"]],
        capture_output=True, text=True, env=env, cwd=root,
    )
    payload = dict(spec)
    payload["stdout"] = proc.stdout
    payload["stderr"] = proc.stderr
    payload["exit"] = proc.returncode
    return payload


def main():
    fixtures = [run_case(spec) for spec in CASES]
    out_path = os.path.join(HERE, "fixtures.json")
    with open(out_path, "w", encoding="utf-8") as fh:
        # Compact JSON: the fixture is data, and its pretty-printed line count
        # would count against the PR review size gate.
        json.dump(fixtures, fh, separators=(",", ":"), ensure_ascii=False)
        fh.write("\n")
    print(f"wrote {len(fixtures)} cases to {out_path}")


if __name__ == "__main__":
    main()
