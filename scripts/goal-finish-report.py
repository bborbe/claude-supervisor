#!/usr/bin/env python3
"""A finished goal manager's last act: report UP the chain, then stand itself down.

The operator's ruling (2026-11-28): *"when every task is done and the goal is completed, the
goal manager closes its own session"* — and the finish report goes up the same chain the
takeover comes down. So this leg answers two questions and nothing else:

  * **who to report to** — the nearest live manager ABOVE the goal: the topic that declares it
    when that manager is live, otherwise the fleet manager (`owner.keeper_above()`; the goal's
    own manager is excluded, because a report to itself is no report at all);
  * **whether the goal is finished** — every success criterion ticked, no open box anywhere,
    `status: completed`, read off the page this run. A goal that is not finished is a refusal,
    never a stand-down.

⚠️ **This leg does not decide the report's content and it does not send it.** The goal manager
sends its own one-line report to the session id this prints, then runs `--apply` to record its
own stop (`manager-liveness --stop --branch goal` records the `.reset` epoch and writes no
`.stopped` marker; the goal page's `running: false` is the stop signal `owner.py` maps to
`STOPPED`). ⚠️ **The stand-down is the goal manager's own act** — no other
tier writes it, exactly as no other tier opens a goal manager.

⚠️ **An undecidable topic is a refusal, never a target and never the fleet.** When a topic
declares the goal and its manager reads `cannot-tell` — the liveness probe could not answer,
its loop is unarmed or sleeping, its page or folder would not open — nobody has established
that the topic manager is gone. Naming it as the target sends the report to a session that may
be dead, and falling through to the fleet sends it past a manager that may be live; either
way the stand-down that follows closes the only session that knew the goal had finished. So
the answer is `report-to: cannot-tell`, `action: refused`, exit 1, nothing written — the goal
manager stays up and asks again on its next round.

Usage:

    goal-finish-report.py --vault <root> --goal <name> [--topics-dir <dir>] [--apply]

Prints, in order, and nothing else above them:

    report-to: topic|fleet|cannot-tell
    session: <session id>, or - (the fleet manager's registration; or no target at all)
    subject: <topic name, or Fleet Manager>
    finished: yes|no
    action: report|stand-down|refused

followed by one prose line per reason. Exit 0 when it answered; 1 when it refused and wrote
nothing — the goal is not finished, or the report target is undecidable; 2 when the arguments
did not resolve to anything readable, or the stand-down verb itself failed.
"""

from __future__ import annotations

import argparse
import importlib.util
import json
import os
import re
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
#: The `claude-wrapper` binary — the Go `manager-liveness` subcommand replaces the
#: former Python script. `CLAUDE_WRAPPER_BIN` is the test/host override.
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)

#: Seconds the stand-down verb may take. It writes two small files; a hang is a failed
#: stand-down to report, not a reason to wedge the goal manager's last act.
STOP_TIMEOUT = 60


def _load(name, filename):
    """Import a sibling script by path — the filenames carry hyphens."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


_OWNER = None


def _owner():
    """`scripts/owner.py`, loaded once — the one resolver, and the seam a test injects through."""
    global _OWNER
    if _OWNER is None:
        _OWNER = _load("owner", "owner.py")
    return _OWNER


#: A page's `status:` frontmatter value.
_STATUS = re.compile(r"^status:[ \t]*[\"']?([A-Za-z_-]+)", re.MULTILINE)
#: An unticked or half-ticked checkbox anywhere on the page.
_OPEN_BOX = re.compile(r"^[ \t]*-[ \t]*\[( |/)\]", re.MULTILINE)


def finished(text: str) -> bool:
    """Is the goal page finished — `status: completed` and zero open boxes?

    ⚠️ **Both halves, never one.** A completed status with an open box is a page someone
    ticked the status on early; zero boxes with `in_progress` is a goal whose criteria were
    never written. Either alone would stand a manager down over unfinished work.

    ⚠️ **The status is the FRONTMATTER's.** A `status: completed` line in the body — a quoted
    example, a pasted child page — is prose, and a page whose frontmatter carries no status at
    all must not be finished by it. The boxes are counted over the whole page.
    """
    status = _STATUS.search(_owner().frontmatter(text))
    return bool(status) and status.group(1) == "completed" and not _OPEN_BOX.search(text)


def page_path(vault: str, goal: str, goals_dir: str) -> str:
    """The goal page's path, matched by exact basename — never a fuzzy match."""
    o = _owner()
    return o.page_path(vault, goal, "goal", goals_dir)


#: `report-to:` when a topic declares the goal and its manager's state could not be decided.
UNDECIDED = "cannot-tell"


def report_target(vault: str, goal: str, topics_dir: str) -> tuple:
    """`(tier, subject, session, why)` — where a finished goal manager reports, one rung up.

    `why` is empty for an answer and names the undecidable read for a refusal, in which case
    `tier` is `UNDECIDED` and `session` is empty: a caller cannot send to a target this
    function did not establish.

    ⚠️ **Only an `owner` topic with a recorded session is a topic target.** `keeper_above()`
    returns the topic rung for `owner` AND for `cannot-tell`, so the tier alone does not say
    the manager is live. The test is on the verdict, and it is written as "is an owner" rather
    than "is not cannot-tell", so a verdict this leg has not met refuses instead of reporting.
    """
    o = _owner()
    tier, own = o.keeper_above(vault, goal, topics_dir)
    if tier == o.KEEPER_FLEET:
        # The fleet rung has no subject page: its session is the fleet registration, resolved
        # by the fleet round. Naming it here would be a second reader of that registration.
        return o.KEEPER_FLEET, "Fleet Manager", "", ""
    try:
        subject = o.declaring_topic(vault, goal, topics_dir)
    except o.Unreadable:
        subject = ""
    subject = subject or "(declaring topic)"
    if tier == o.KEEPER_TOPIC and own is not None and own.is_owner and own.session_id:
        return tier, subject, own.session_id, ""
    if own is None:
        why = f"the resolver named tier {tier!r} with no ownership answer"
    else:
        why = (f"{own.verdict} ({own.reason}: {own.describe()})"
               + (f"; {own.detail}" if own.detail else ""))
    return UNDECIDED, subject, "", why


def stand_down(goal: str) -> tuple:
    """`(exit code, message)` from `manager-liveness --stop --branch goal`.

    ⚠️ **The verb's output is captured, never inherited.** It prints `stopped <slug>` on its
    own stdout, and a child writes straight to the descriptor while this script's lines sit in
    a buffer — so through a pipe the child's line landed ABOVE `report-to:`, and a caller
    reading line 1 as the target read `stopped goal--…` instead. The message is the verb's
    last line (its refusal, when it refuses), carried into this script's own reason line.
    """
    script = CLAUDE_WRAPPER
    try:
        done = subprocess.run(
            [script, "manager-liveness", "--stop", "--subject", goal, "--branch", "goal"],
            check=False, capture_output=True, text=True, timeout=STOP_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as err:
        return 1, f"the stand-down verb could not run ({err})"
    lines = [ln for ln in ((done.stderr or "") + (done.stdout or "")).splitlines() if ln.strip()]
    if done.returncode != 0:
        refusal = [ln for ln in (done.stderr or "").splitlines() if ln.strip()]
        return done.returncode, (refusal or lines or ["no output"])[-1].strip()
    return 0, (lines or [""])[-1].strip()


def vault_name(vault: str) -> str:
    """The registered vault NAME for a root path — `vault-cli --vault` takes a name.

    An absolute path is matched against `vault-cli config list`; a name passes through
    unchanged. When the config cannot be read or names no match, the value is returned as
    given so vault-cli's own refusal is the reported error.
    """
    if not vault or not os.path.isabs(vault):
        return vault
    try:
        done = subprocess.run(
            ["vault-cli", "config", "list", "--output", "json"],
            check=False, capture_output=True, text=True, timeout=STOP_TIMEOUT)
        entries = json.loads(done.stdout) if done.returncode == 0 else None
    except (OSError, subprocess.SubprocessError, ValueError):
        return vault
    target = os.path.realpath(vault)
    for entry in entries or []:
        if not isinstance(entry, dict):
            continue
        path = entry.get("path")
        if not isinstance(path, str) or not path:
            continue
        if os.path.realpath(path) == target:
            name = entry.get("name")
            return name if isinstance(name, str) and name else vault
    return vault


def clear_running(goal: str, vault: str) -> str:
    """Clear the goal page's `running` field — the stop signal (no `.stopped` marker).

    Returns "" on success, a reason string on failure. `--stop` records only the `.reset`
    epoch; `running: false` is what the page-preferring reader (`owner.py`'s `loop_state`
    through `manager-liveness --state`) reads as `STOPPED`.
    """
    try:
        done = subprocess.run(
            ["vault-cli", "--vault", vault_name(vault), "goal", "set", "--", goal,
             "running", "false"],
            check=False, capture_output=True, text=True, timeout=STOP_TIMEOUT)
    except (OSError, subprocess.SubprocessError) as err:
        return f"vault-cli could not run ({err})"
    if done.returncode != 0:
        detail = (done.stderr or done.stdout or "").strip().splitlines()
        return detail[-1] if detail else f"exit {done.returncode}"
    return ""


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--vault", required=True, help="the vault ROOT path")
    ap.add_argument("--goal", required=True, help="the goal whose manager has finished")
    ap.add_argument("--goals-dir", default="24 Goals", help="where the goal pages live")
    ap.add_argument("--topics-dir", default="", help="override the topics directory")
    ap.add_argument("--apply", action="store_true",
                    help="record the stop and clear running once the goal reads finished")
    a = ap.parse_args(argv)

    path = page_path(a.vault, a.goal, a.goals_dir)
    if not path:
        print(f"goal-finish-report: no page for {a.goal} under {a.goals_dir}", file=sys.stderr)
        return 2
    try:
        with open(path, encoding="utf-8") as fh:
            text = fh.read()
    except (OSError, UnicodeDecodeError) as err:
        print(f"goal-finish-report: {path} is unreadable ({err})", file=sys.stderr)
        return 2

    tier, subject, session, undecided = report_target(a.vault, a.goal, a.topics_dir)
    done = finished(text)
    print(f"report-to: {tier}")
    print(f"session: {session or '-'}")
    print(f"subject: {subject}")
    print(f"finished: {'yes' if done else 'no'}")
    if not done or undecided:
        print("action: refused")
        if not done:
            print(f"{a.goal} is not finished — every criterion ticked and `status: completed` "
                  "are both required before a manager stands down")
        if undecided:
            print(f"{a.goal}: the manager of declaring topic {subject} is undecidable — "
                  f"{undecided}; no report target is named and no stand-down is written, "
                  "because an undecidable manager is neither a live one to report to nor a "
                  "gone one to report past")
        return 1
    if not a.apply:
        print("action: report")
        print(f"report to {subject} ({session or 'the fleet registration'}), "
              f"then re-run with --apply to stand down")
        return 0
    rc, message = stand_down(a.goal)
    if rc != 0:
        print("action: refused")
        print(f"manager-liveness --stop exited {rc} ({message}); "
              "no stand-down was written")
        return 2
    clear_error = clear_running(a.goal, a.vault)
    if clear_error:
        print("action: refused")
        print(f"vault-cli could not clear running ({clear_error}); "
              "the stop was recorded but the page was not cleared")
        return 2
    print("action: stand-down")
    print(f"{a.goal}: stand-down recorded; the session may now close")
    return 0

if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
