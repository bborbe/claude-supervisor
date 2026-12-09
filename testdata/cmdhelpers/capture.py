#!/usr/bin/env python3
"""Capture parity fixtures for the `claude-wrapper <name>` command helpers.

    python3 -I testdata/cmdhelpers/capture.py <scripts-dir> <out-dir>

The oracle is the Python, captured BEFORE any deletion. The Go tests are asserted
against these files; they are never regenerated from the Go's own output, which
would make the comparison self-referential.

`capture.py` is the fixture generator, not a build or test dependency: `make test`
never runs it and it is not shipped. Keep it so a later reader can see exactly
which inputs produced each expectation, and re-capture deliberately — never to make
a failing Go test pass.

Every fixture records the INPUT tree (relative path → file body) beside the
expected stdout/stderr/exit, and the temporary working directory is normalised to
`<DIR>` so the Go test can rebuild the same tree in its own temp dir and compare
byte for byte.
"""
import json
import os
import subprocess
import sys
import tempfile
from datetime import datetime, timezone


def normalise(text, workdir):
    return text.replace(workdir, "<DIR>")


def run(script, args, workdir, stdin=None):
    """Run one Python helper and record its observable surface."""
    if not os.path.isfile(script):
        raise SystemExit("capture: %s does not exist — pass the scripts dir as an absolute path" % script)
    proc = subprocess.run(
        [sys.executable, "-I", script] + args,
        input=stdin,
        capture_output=True,
        text=True,
        cwd=workdir,
    )
    return {
        "args": [normalise(arg, workdir) for arg in args],
        "stdout": normalise(proc.stdout, workdir),
        "stderr": normalise(proc.stderr, workdir),
        "exit": proc.returncode,
    }


def snapshot(root):
    """Every file under root as {relative path: body}."""
    tree = {}
    for directory, _subdirs, names in os.walk(root):
        for name in sorted(names):
            path = os.path.join(directory, name)
            with open(path, encoding="utf-8") as handle:
                tree[os.path.relpath(path, root)] = handle.read()
    return tree


def capture_closure_name_safe(scripts, workdir):
    script = os.path.join(scripts, "closure-name-safe.py")
    cases = ["plain-name", "a b", 'quote"inside', "dollar$sign", "back`tick", "back\\slash",
             "mixed $ and `", "single'quote", "tab\there"]
    return [run(script, [case], workdir) for case in cases]


def capture_pane_less_report(scripts, workdir):
    script = os.path.join(scripts, "pane-less-report.py")
    state = os.path.join(workdir, "pane-less-state")
    rounds = []
    plan = [("", 3)] * 4 + [("12", 3), ("", 3)]
    for pane, threshold in plan:
        rounds.append(run(script, ["--session", "sess-1", "--pane", pane,
                                   "--state-dir", state, "--threshold", str(threshold)], workdir))
    rounds.append(run(script, ["--session", "", "--state-dir", state], workdir))
    final = json.loads(open(os.path.join(state, "sess-1.json"), encoding="utf-8").read())
    final.pop("last_round_at", None)
    return {
        "plan": [{"session": "sess-1", "pane": pane, "threshold": threshold}
                 for pane, threshold in plan],
        "rounds": rounds,
        "final_state": final,
    }


def capture_stamp_check(scripts, workdir):
    script = os.path.join(scripts, "stamp-check.py")
    tasks = os.path.join(workdir, "tasks")
    os.makedirs(tasks, exist_ok=True)

    def write(name, frontmatter):
        with open(os.path.join(tasks, name), "w", encoding="utf-8") as handle:
            handle.write("---\n" + frontmatter + "\n---\n\nbody\n")

    write("Two Open.md",
          "status: in_progress\nclaude_session_id: aaaa1111-2222-3333-4444-555566667777")
    write("Also Open.md",
          "status: next\nclaude_session_id: aaaa1111-2222-3333-4444-555566667777")
    write("Finished.md",
          "status: completed\nclaude_session_id: bbbb1111-2222-3333-4444-555566667777")
    write("Suspect Open.md",
          "status: in_progress\nclaude_session_id: cccc1111-2222-3333-4444-555566667777\n"
          "metrics_sessions:\n    - session_id: dddd1111-2222-3333-4444-555566667777\n"
          "      started_at: \"2026-12-08T10:00:00+01:00\"")
    write("Suspect Finished.md",
          "status: completed\nclaude_session_id: cccc1111-2222-3333-4444-555566667777")
    write("Unstamped.md", "status: next")
    write("Empty Stamp.md", "status: next\nclaude_session_id:")
    write("Quoted Stamp.md",
          "status: aborted\nclaude_session_id: \"eeee1111-2222-3333-4444-555566667777\"")
    empty = os.path.join(workdir, "empty-tasks")
    os.makedirs(empty, exist_ok=True)
    return {
        "tree": snapshot(tasks),
        "tree_root": "tasks",
        "text": run(script, [tasks], workdir),
        "json": run(script, [tasks, "--json"], workdir),
        "missing": run(script, [os.path.join(workdir, "absent")], workdir),
        "empty": run(script, [empty], workdir),
    }


def capture_wake_misses(scripts, workdir):
    script = os.path.join(scripts, "wake-misses.py")
    state = os.path.join(workdir, "sweep-gate-loop")
    vault = os.path.join(state, "private-personal")
    os.makedirs(vault, exist_ok=True)

    def ledger(slug, lines):
        with open(os.path.join(vault, slug + ".ledger.txt"), "w", encoding="utf-8") as handle:
            handle.write("\n".join(lines) + "\n")

    ledger("miss", [
        "2026-12-08T10:00:00+00:00\twake=WOKEN\tsession=aaaa1111\tlive=yes",
        "2026-12-08T11:00:00+00:00\twake=NO-PANE\tsession=bbbb2222\tlive=no",
    ])
    ledger("stale", [
        "2026-12-01T10:00:00+00:00\twake=NO-PANE\tsession=cccc3333\tlive=unknown",
    ])
    ledger("reached", [
        "2026-12-08T11:30:00+00:00\twake=WOKEN\tsession=dddd4444\tlive=yes",
    ])
    ledger("guarded", [
        "2026-12-08T11:40:00+00:00\twake=SKIP:busy\tsession=eeee5555\tlive=yes",
    ])
    ledger("none-only", [
        "2026-12-08T11:45:00+00:00\twake=none",
    ])
    ledger("no-column", [
        "2026-12-08T11:50:00+00:00\tno wake here",
    ])
    with open(os.path.join(vault, "miss.json"), "w", encoding="utf-8") as handle:
        json.dump({"topic": "The Miss Subject"}, handle)
    now = int(datetime(2026, 12, 9, 15, 0, 0, tzinfo=timezone.utc).timestamp())
    result = run(script, ["--state-dir", state, "--max-age-hours", "48", "--now", str(now)], workdir)
    result["tree"] = snapshot(state)
    result["now_epoch"] = now
    result["max_age_hours"] = 48
    result["state_subdir"] = "sweep-gate-loop"
    return result


def capture_undriven_plan(scripts, workdir):
    script = os.path.join(scripts, "undriven-plan.py")

    def decide(payload):
        return run(script, ["decide"], workdir, stdin=json.dumps(payload))

    base = {
        "coverage_ran": True,
        "goal_phase": "execution",
        "rows": [],
        "pending": [],
        "cap": {"mode": "headless", "live": 1, "soft": 3},
        "card": {"open": False},
    }

    def with_rows(rows, **overrides):
        payload = json.loads(json.dumps(base))
        payload["rows"] = rows
        payload.update(overrides)
        return payload

    row_two_way = {"box": "SC1", "kind": "sc", "order": 1, "driving": "none",
                   "proposal": "create", "door": "two-way", "door_reason": "fits a worker",
                   "blast_radius": "one task", "rollback": "abort the task"}
    row_wide = {"box": "SC2", "kind": "sc", "order": 2, "driving": "none",
                "proposal": "create", "door": "one-way-wide", "door_reason": "restructure",
                "blast_radius": "two services", "rollback": "revert the PR"}
    row_rescope = {"box": "DoD1", "kind": "dod", "order": 3, "driving": "none",
                   "proposal": "re-scope"}
    row_dup = {"box": "DoD2", "kind": "dod", "order": 4, "driving": "none",
               "proposal": "create", "door": "two-way", "door_reason": "x",
               "dup_of": "Existing Task", "blast_radius": "b", "rollback": "r"}
    row_card = {"box": "SC3", "kind": "sc", "order": 3, "driving": "none",
                "proposal": "create", "door": "one-way-self-contained",
                "door_reason": "self contained", "blast_radius": "one task",
                "rollback": "abort the task"}

    cases = {
        "no_change": with_rows([row_two_way], coverage_ran=False),
        "two_way_open": with_rows([row_two_way]),
        "two_way_at_cap": with_rows([row_two_way],
                                    cap={"mode": "headless", "live": 3, "soft": 3}),
        "talk_through": with_rows([row_wide]),
        "re_scope": with_rows([row_rescope]),
        "dedup": with_rows([row_dup]),
        "card": with_rows([row_card]),
        "card_open": with_rows([row_card], card={"open": True}),
        "second_file_next_round": with_rows([row_two_way, row_wide]),
        "pending_approve": with_rows([], pending=[
            {"task": "Some Task", "planned_by": "goal-plan-undriven", "door": "two-way",
             "phase": "todo"},
            {"task": "Operator Row", "planned_by": "goal-plan-undriven", "door": "two-way",
             "phase": "todo", "operator_flagged": True},
        ]),
        "malformed": {"coverage_ran": True},
        "row_without_box": with_rows([{"kind": "sc", "driving": "none",
                                       "proposal": "create", "door": "two-way",
                                       "door_reason": "x", "blast_radius": "b",
                                       "rollback": "r"}]),
        "card_not_a_dict": with_rows([row_two_way], card="open"),
    }
    return {name: {"payload": payload, "run": decide(payload)} for name, payload in cases.items()}


def main(argv):
    if len(argv) != 3:
        print(__doc__.strip().splitlines()[2], file=sys.stderr)
        return 2
    scripts, outdir = os.path.abspath(argv[1]), os.path.abspath(argv[2])
    os.makedirs(outdir, exist_ok=True)
    with tempfile.TemporaryDirectory() as workdir:
        fixtures = {
            "closure_name_safe.json": capture_closure_name_safe(scripts, workdir),
            "pane_less_report.json": capture_pane_less_report(scripts, workdir),
            "stamp_check.json": capture_stamp_check(scripts, workdir),
            "wake_misses.json": capture_wake_misses(scripts, workdir),
            "undriven_plan.json": capture_undriven_plan(scripts, workdir),
        }
    for name, payload in fixtures.items():
        with open(os.path.join(outdir, name), "w", encoding="utf-8") as handle:
            json.dump(payload, handle, indent=2, sort_keys=True)
            handle.write("\n")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
