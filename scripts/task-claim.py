#!/usr/bin/env python3
"""The task-claim ledger: which live manager has claimed which approved task.

The claim-on-slot rule ([[Give Every Approved Task a Manager Who Owns Its Start,
Not Just an Assignee]], Task B) needs a record that outlives the round in which a
manager picked a task up. This is that record: a manager claims the
highest-priority eligible task for a goal it owns when a slot frees, and the claim
moves the task's `assignee` off the operator in the same invocation -- so "a
manager started this" is a frontmatter fact (SC3), not a session's word.

⚠️ Keyed on `<vault>/<task>`, never on the manager and never on the round. The
task is the thing claimed; a manager-keyed store could not answer "is this task
already claimed" without scanning every manager, and a round-keyed one would
forget a claim the moment the round ended. This is the same reasoning the
asked-ledger and the ownership-claim store each record for their own subject.

⚠️ This is NOT the ownership-claim store (`ownership-claims.json`, keyed on a
gated SESSION) and NOT the asked-ledger (`asked-ledger.json`, keyed on a blocked
session or row). Those answer "who adopted this pane" and "has this been asked".
This one answers "who claimed this TASK and which worker session runs it". One
file serving two answers would break whichever it did not keep.

⚠️ `claim` runs `vault-cli task set <task> assignee <manager>` in the SAME
invocation, and rolls the ledger entry back if that write fails. A claim whose
assignee never moved is a record of work that did not happen -- the failure mode
SC3's cohort read exists to catch, written by the very script meant to prevent it.

⚠️ The manager is proven live AND an owner of the goal before anything is written:
`claim` shells out to `manager-for.py`, the one ownership rule (`manager_for_goal`
via `session-liveness.py`). A dead manager, an unreadable fleet, or a goal owned
by a different live manager all refuse (exit 2) and write nothing. An unreadable
fleet is UNKNOWN, never "no manager" -- a claim on an unknown fleet would move an
assignee onto a manager that may not exist.

Storage: `$XDG_STATE_HOME/claude-supervisor/task-claims.json` (default `~/.local/state/…`;
override `SUPERVISOR_TASK_CLAIMS`),
written only through this script (flock on a sidecar, then atomic tmp+rename).
Never hand-edit the file.

Subcommands: claim | start | release | list

Exit codes are a contract:
  0  the verb ran and wrote (or found nothing to write)
  2  refused, or a read failed -- UNKNOWN, never read as "claimed"
"""

import argparse
import datetime
import fcntl
import json
import os
import subprocess
import sys

HERE = os.path.dirname(os.path.abspath(__file__))
MANAGER_FOR = os.path.join(HERE, "manager-for.py")
VAULT_CLI = os.environ.get("SUPERVISOR_VAULT_CLI") or "vault-cli"

LEDGER = os.environ.get("SUPERVISOR_TASK_CLAIMS") or os.path.join(
    os.environ.get("XDG_STATE_HOME") or os.path.expanduser("~/.local/state"),
    "claude-supervisor",
    "task-claims.json",
)
LOCK = LEDGER + ".lock"
REFUSED = 2  # exit: refused / unreadable -- never read as "claimed"


def now():
    return datetime.datetime.now(datetime.timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def vault_key(vault):
    """The vault component of the key -- the name, from a name or a path.

    `private-personal` and `/Users/x/Documents/Obsidian/private-personal` must key
    the SAME entry, or a claim written from one form is invisible to a read from
    the other. The basename is the join both forms share.
    """
    v = (vault or "").rstrip("/")
    return os.path.basename(v) or v


def claim_key(vault, task):
    return "%s/%s" % (vault_key(vault), " ".join((task or "").split()))


class LedgerReadError(Exception):
    """The ledger exists but is not a claims map -- UNKNOWN, never "no claims".

    An absent file is the empty ledger: nothing has been claimed yet. A file that
    exists and cannot be parsed (or parses to the wrong shape) is a broken
    instrument, and reading it as empty is how a live claim silently disappears --
    the caller would report "no claims" for a ledger it could not read. Every verb
    refuses instead (exit 2), matching the contract above.
    """


def _read():
    try:
        with open(LEDGER, encoding="utf-8") as handle:
            data = json.load(handle)
    except FileNotFoundError:
        return {"version": 1, "claims": {}}
    except (OSError, ValueError) as exc:
        raise LedgerReadError("cannot read %s: %s" % (LEDGER, exc))
    if not isinstance(data, dict) or not isinstance(data.get("claims"), dict):
        raise LedgerReadError("%s is not a claims map" % LEDGER)
    return data


def _write(data):
    parent = os.path.dirname(LEDGER)
    if parent:
        os.makedirs(parent, exist_ok=True)
    tmp = LEDGER + ".tmp.%d" % os.getpid()
    # ⚠️ `os.open` with an explicit `0o600`, not a bare `open()`: this is the repo's
    # state-file convention (`session-identity.py`, `fleet-register.py`), and a bare
    # `open()` lands at the umask -- typically 0644 -- leaving the file
    # world-readable for the instant between the write and any later chmod.
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
    with os.fdopen(fd, "w", encoding="utf-8") as handle:
        json.dump(data, handle, indent=2, sort_keys=True)
        handle.write("\n")
    os.replace(tmp, LEDGER)


class Locked(object):
    """Hold the sidecar lock across a read-modify-write. Two rounds race here."""

    def __enter__(self):
        parent = os.path.dirname(LOCK)
        if parent:
            os.makedirs(parent, exist_ok=True)
        self.handle = open(LOCK, "a+")
        fcntl.flock(self.handle.fileno(), fcntl.LOCK_EX)
        return self

    def __exit__(self, *exc):
        fcntl.flock(self.handle.fileno(), fcntl.LOCK_UN)
        self.handle.close()
        return False


def manager_owns_goal(manager, goal, vault):
    """`(owned, reason)` -- the one ownership rule, via `manager-for.py`.

    A non-zero exit is UNKNOWN, never "no manager": the caller refuses. A goal that
    resolves no live manager refuses, and so does a goal owned by a DIFFERENT live
    manager -- a claim must not move an assignee onto a manager that does not own
    the goal, exactly as the approval gate must not.
    """
    cmd = [sys.executable, MANAGER_FOR, "--goal", goal, "--vault", vault, "--json"]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True)
    except OSError as exc:
        return False, "manager-for.py did not run: %s" % exc
    if proc.returncode != 0:
        detail = (proc.stderr or proc.stdout or "").strip()
        return False, "manager-for.py exited %d (fleet UNKNOWN): %s" % (proc.returncode, detail)
    try:
        answer = json.loads(proc.stdout)
    except ValueError:
        return False, "manager-for.py emitted unparseable output"
    name = answer.get("manager")
    if not name:
        return False, "goal %r resolves no live manager" % goal
    if name != manager:
        return False, "goal %r is owned by %r, not %r" % (goal, name, manager)
    return True, "owned"


def set_assignee(vault, task, manager):
    """`(rc, detail)` for `vault-cli --vault <v> task set <task> assignee <manager>`."""
    cmd = [VAULT_CLI, "--vault", vault, "task", "set", task, "assignee", manager]
    try:
        proc = subprocess.run(cmd, capture_output=True, text=True)
    except OSError as exc:
        return 127, "vault-cli did not run: %s" % exc
    return proc.returncode, (proc.stderr or proc.stdout or "").strip()


def _session_id(args):
    return (
        getattr(args, "manager_session_id", None)
        or os.environ.get("CLAUDE_CODE_SESSION_ID")
        or os.environ.get("CLAUDE_SESSION_ID")
    )


def cmd_claim(args):
    key = claim_key(args.vault, args.task)
    manager = " ".join((args.manager or "").split())
    if not manager:
        print("error: --manager is empty; a claim names its manager", file=sys.stderr)
        return REFUSED

    owned, reason = manager_owns_goal(manager, args.goal, args.vault)
    if not owned:
        print("refused %s: %s" % (key, reason), file=sys.stderr)
        return REFUSED

    took_over = None
    claimed_at = now()
    written = {
        "vault": args.vault,
        "task": args.task,
        "key": key,
        "manager": manager,
        "manager_session_id": _session_id(args),
        "claimed_at": claimed_at,
        "goal": args.goal,
        "round": args.round,
        "worker_session_id": None,
    }
    with Locked():
        data = _read()
        entry = data["claims"].get(key)
        if not isinstance(entry, dict):
            entry = None
        if entry and entry.get("manager") and entry.get("manager") != manager:
            took_over = entry.get("manager")
        written["worker_session_id"] = (entry or {}).get("worker_session_id")
        # ⚠️ Order is ledger-then-assignee, and the two writes cannot be one atom.
        # A crash between them leaves a claim whose assignee never moved -- a record
        # of work that did not happen. The reverse order is worse: an assignee that
        # moved with no record is what SC3's cohort read counts as a bypass, and no
        # later run can tell it from a hand-edit. So the ledger goes first, a failed
        # vault write rolls it back, and a crashed one leaves a claim `release` can
        # drop and a re-`claim` can rewrite.
        data["claims"][key] = written
        _write(data)

    rc, detail = set_assignee(args.vault, args.task, manager)
    if rc != 0:
        # The vault never moved, so a ledger entry would record work that did not
        # happen. Roll it back -- but only while it is still OUR entry: another
        # round may have claimed the same task between our write and this failure,
        # and popping blindly would delete their live claim.
        with Locked():
            data = _read()
            if data["claims"].get(key) == written:
                data["claims"].pop(key, None)
                _write(data)
        print(
            "refused %s: vault-cli task set exited %d: %s" % (key, rc, detail),
            file=sys.stderr,
        )
        return REFUSED

    if took_over:
        print("claimed %s (manager %s, took over from %s, round %s)"
              % (key, manager, took_over, args.round))
    else:
        print("claimed %s (manager %s, round %s)" % (key, manager, args.round))
    return 0


def cmd_start(args):
    key = claim_key(args.vault, args.task)
    with Locked():
        data = _read()
        entry = data["claims"].get(key)
        if not isinstance(entry, dict):
            print("refused %s: no claim to start" % key, file=sys.stderr)
            return REFUSED
        entry["worker_session_id"] = args.worker_session_id
        _write(data)
    print("started %s (worker %s)" % (key, args.worker_session_id))
    return 0


def cmd_release(args):
    key = claim_key(args.vault, args.task)
    with Locked():
        data = _read()
        entry = data["claims"].pop(key, None)
        if entry is None:
            print("no claim for %s" % key)
            return 0
        _write(data)
    holder = entry.get("manager", "?") if isinstance(entry, dict) else "?"
    print("released %s (was held by %s)" % (key, holder))
    return 0


def cmd_list(args):
    data = _read()
    claims = data["claims"]
    if args.json:
        print(json.dumps({"count": len(claims), "claims": claims}, indent=2, sort_keys=True))
        return 0
    if not claims:
        print("task-claims: no claims")
        return 0
    print("task-claims: %d claim(s)" % len(claims))
    for key in sorted(claims):
        entry = claims[key]
        if not isinstance(entry, dict):
            print("  %-48s  (malformed entry)" % key)
            continue
        worker = entry.get("worker_session_id") or "-"
        print(
            "  %-48s  manager=%s  worker=%s  round=%s  %s"
            % (
                key,
                entry.get("manager", "?"),
                worker,
                entry.get("round", "?"),
                entry.get("claimed_at", "?"),
            )
        )
    return 0


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="The task-claim ledger: which live manager claimed which task."
    )
    sub = parser.add_subparsers(dest="command", required=True)

    p_claim = sub.add_parser("claim", help="claim a task for a goal's live manager")
    p_claim.add_argument("--vault", required=True, help="the vault path or name")
    p_claim.add_argument("--task", required=True, help="the task name")
    p_claim.add_argument("--manager", required=True, help="the claiming manager's name")
    p_claim.add_argument(
        "--manager-session-id",
        default=None,
        help="the manager's session id; defaults to $CLAUDE_CODE_SESSION_ID",
    )
    p_claim.add_argument("--goal", required=True, help="the goal the task advances")
    p_claim.add_argument("--round", required=True, help="the round id the claim belongs to")
    p_claim.set_defaults(func=cmd_claim)

    p_start = sub.add_parser("start", help="record the worker session that runs a claimed task")
    p_start.add_argument("--vault", required=True)
    p_start.add_argument("--task", required=True)
    p_start.add_argument("--worker-session-id", required=True)
    p_start.set_defaults(func=cmd_start)

    p_release = sub.add_parser("release", help="drop a claim")
    p_release.add_argument("--vault", required=True)
    p_release.add_argument("--task", required=True)
    p_release.set_defaults(func=cmd_release)

    p_list = sub.add_parser("list", help="render every claim")
    p_list.add_argument("--json", action="store_true")
    p_list.set_defaults(func=cmd_list)

    args = parser.parse_args(argv)
    try:
        return args.func(args)
    except LedgerReadError as exc:
        print("refused: %s (UNKNOWN, not empty)" % exc, file=sys.stderr)
        return REFUSED


if __name__ == "__main__":
    sys.exit(main())
