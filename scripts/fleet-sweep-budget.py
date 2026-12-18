#!/usr/bin/env python3
"""The fleet sweep leg's share of the round's time bound -- a share, never an absolute.

`agents/fleet-sweep-reader.md` reads the four channels, the ledger and the per-session
task files, and nothing bounded it. The fleet round DOES have a bound (`period + SLACK`,
the manager receipt's `window()`), but that bound is consulted only BETWEEN legs
(`agents/fleet-round.md` -- "before dispatching each leg, and again before waiting on one
that has not returned"), so a sweep that runs long spends the whole round and the drive
leg never starts.

Measured 2026-12-13 on the fleet manager session `f36feabd`: three consecutive rounds
returned `revived/blocked/reaped = not-run`, the last with the sweep at **784 s** against
a **1080 s** round bound -- the bound was spent before row 5 could start. A fourth round
(`1797199848.290610`) ran its drive leg, but the sweep alone took ~11 min, so the flagged
batch card and the flagged drive ran in reduced form and no UNVERIFIABLE escalation cards
were posted.

WHY A SHARE AND NOT AN ABSOLUTE. The round's limit is `period + SLACK`, which follows the
manager's observed cadence -- it is 1080 s at the default 15-minute tick and grows when
the cadence is clamped up. An absolute cap tuned at one cadence would starve the sweep at
a longer one and starve the drive leg at a shorter one. A share of the round's own limit
tracks it. (`scripts/topic-sweep-budget.py` uses an absolute because the topic act leg
loops over goals with no round limit to take a share OF; this is the difference, not an
inconsistency.)

⚠️ **The bound can only ever SHORTEN a sweep.** It admits no pass the reader would have
skipped, and it licenses no act on a section it did not read -- a section the share left
is reported `UNKNOWN (pass not run)`, never rendered as a count.

Usage:
  fleet-sweep-budget.py --subject "Fleet Manager" --branch fleet
                        --started-at <ISO8601> [--share-percent N]
                        [--completed N] [--total M] [--remaining NAME ...]
                        [--now <ISO8601>]

`--started-at` is the SWEEP leg's own start, read once with
`date -u +%Y-%m-%dT%H:%M:%SZ` and passed unchanged on every call. It is one clock for the
whole sweep, never one per pass: a clock restarted per pass would bound the sweep at
`passes x the constant`, which is no bound at all.

The round's limit is NOT passed in and NOT restated here. It is the manager receipt's
`window()` -- the same rule, so the delegate, the manager's `--check` and this share cannot
disagree about how long the round is allowed to take.

Output is one line, and the leading token is the contract:

  CONTINUE elapsed=<n>s remaining=<n>s share=<n>s completed=<n>/<total> (round limit ...)
  TERMINAL: fleet sweep share exhausted -- <cause>; overshoot=<n>s;
            completed <n>/<m> sections, <k> left unread: <name>, <name>

Exit: 0 CONTINUE (run the next pass) / 3 TERMINAL (stop, mark every unread section
      `UNKNOWN (pass not run)`, hand back) / 2 REFUSED (the arguments or the round's
      receipt are unusable -- never read as a verdict).

⚠️ **REFUSED is not CONTINUE and not TERMINAL.** An unusable `--started-at`, an
unreadable receipt, or a receipt with no open round is a read that failed, and a failed
read is not a measurement. A caller that treats it as CONTINUE has no bound at all while
every check reads green -- the exact unbounded state this exists to end -- and one that
treats it as TERMINAL stops a sweep on a typo. Report it and take neither branch.
"""
import argparse
import datetime
import json
import re
import subprocess
import os
import sys

#: The sweep's share of the round's limit, as a percentage.
#:
#: The single home for the value: `docs/fleet-sweep-budget.md` names this constant and
#: states no number, and `pkg/check/fleet_sweep_budget.go` fails if the number appears in
#: the prose. Sized from the measurements in the module docstring: a 784 s sweep against
#: a 1080 s round left nothing for the drive leg, while the rounds that completed both
#: legs did so in roughly half the bound -- so the sweep is allowed just over half, and
#: the remainder is the drive leg's.
DEFAULT_SWEEP_SHARE_PERCENT = 60

CONTINUE = 0
REFUSED = 2
TERMINAL = 3


class Refused(Exception):
    """The arguments or the receipt are unusable. Never a verdict about the share."""


STATE_DIR = os.path.expanduser(
    os.environ.get("MANAGER_RECEIPT_STATE_DIR")
    or os.path.join(os.environ.get("XDG_STATE_HOME") or "~/.local/state",
                    "claude-supervisor", "manager-receipts")
)
LEGACY_STATE_DIR = (
    None
    if os.environ.get("MANAGER_RECEIPT_STATE_DIR")
    else os.path.expanduser("~/.claude/state/manager-receipts")
)
LIVENESS_STATE_DIR = os.path.expanduser(
    os.environ.get("MANAGER_LIVENESS_STATE_DIR")
    or os.path.join(os.environ.get("XDG_STATE_HOME") or "~/.local/state",
                    "claude-supervisor", "sweep-gate")
)
LEGACY_LIVENESS_STATE_DIR = (
    None
    if os.environ.get("MANAGER_LIVENESS_STATE_DIR")
    else os.path.expanduser("~/.claude/state/sweep-gate")
)
CLAUDE_WRAPPER = os.environ.get("CLAUDE_WRAPPER_BIN") or os.path.expanduser(
    "/opt/homebrew/bin/claude-wrapper"
)
BRANCHES = ("", "fleet")
_LIVENESS_BRANCHES = ("goal", "topic", "fleet", "task")


def _base_slug(subject):
    return re.sub(r"[^a-z0-9]+", "-", subject.lower()).strip("-")


def _slug(subject, branch=""):
    if branch not in BRANCHES:
        raise ValueError("branch must be one of %r, got %r" % (BRANCHES, branch))
    base = _base_slug(subject)
    return "%s--%s" % (branch, base) if branch else base


def _liveness_path(name, ext):
    return os.path.join(LIVENESS_STATE_DIR, "%s.%s" % (name, ext))


def _liveness_resolve(name, ext):
    prefixed = _liveness_path(name, ext)
    if os.path.exists(prefixed):
        return prefixed
    base = name.split("--", 1)[1] if "--" in name else None
    if base:
        legacy = _liveness_path(base, ext)
        if os.path.exists(legacy):
            return legacy
    if LEGACY_LIVENESS_STATE_DIR:
        legacy_prefixed = os.path.join(
            LEGACY_LIVENESS_STATE_DIR, "%s.%s" % (name, ext)
        )
        if os.path.exists(legacy_prefixed):
            return legacy_prefixed
        if base:
            legacy_base = os.path.join(
                LEGACY_LIVENESS_STATE_DIR, "%s.%s" % (base, ext)
            )
            if os.path.exists(legacy_base):
                return legacy_base
    return prefixed


def _liveness_exists(name, ext):
    if os.path.exists(_liveness_path(name, ext)):
        return True
    if LEGACY_LIVENESS_STATE_DIR:
        return os.path.exists(os.path.join(LEGACY_LIVENESS_STATE_DIR, "%s.%s" % (name, ext)))
    return False


def _liveness_slug(s):
    if any(s.startswith("%s--" % b) for b in _LIVENESS_BRANCHES if b):
        return s
    for branch in _LIVENESS_BRANCHES:
        name = "%s--%s" % (branch, s)
        if _liveness_exists(name, "cadence") or _liveness_exists(name, "arms"):
            return name
    return s


def _liveness_json(slug_value):
    try:
        proc = subprocess.run(
            [CLAUDE_WRAPPER, "manager-liveness", "--json", "--slug", slug_value],
            capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.SubprocessError):
        return None
    if proc.returncode != 0 or not (proc.stdout or "").strip():
        return None
    try:
        return json.loads(proc.stdout)
    except ValueError:
        return None


def window(s, now):
    """(started_at, limit, basis) for the round in progress -- the receipt's own rule."""
    d = {}
    for directory in [STATE_DIR] + ([LEGACY_STATE_DIR] if LEGACY_STATE_DIR else []):
        try:
            with open(os.path.join(directory, "%s.json" % s), encoding="utf-8") as fh:
                d = json.load(fh)
            break
        except (OSError, ValueError):
            continue
    if not isinstance(d, dict):
        d = {}
    if not isinstance(d, dict):
        d = {}
    started = d.get("round_started_at")
    if not started:
        return None, None, "no receipt"
    live = _liveness_slug(s)
    view = _liveness_json(live) or {}
    slack = view.get("slack", 180)
    period = view.get("period", 0) if view.get("period_ok") else 0
    if period:
        return started, period + slack, "period=%ds(observed,1x+%s)" % (int(period), slack)
    try:
        with open(_liveness_resolve(live, "cadence"), encoding="utf-8") as fh:
            interval = int(fh.read().strip())
    except (OSError, ValueError):
        interval = 900
    return started, interval + slack, "period=%ds(reported,1x+%s)" % (interval, slack)


def parse_stamp(text, flag):
    """An ISO8601 stamp as an aware datetime. A naive one is read as local time."""
    raw = text.strip()
    if raw.endswith(("Z", "z")):
        raw = raw[:-1] + "+00:00"
    try:
        stamp = datetime.datetime.fromisoformat(raw)
    except ValueError:
        raise Refused("--%s is not an ISO8601 timestamp: %r" % (flag, text))
    if stamp.tzinfo is None:
        stamp = stamp.astimezone()
    return stamp


def non_negative(text, flag):
    """A count as a non-negative int. A bad one refuses rather than defaulting."""
    try:
        value = int(text)
    except ValueError:
        raise Refused("--%s is not an integer: %r" % (flag, text))
    if value < 0:
        raise Refused("--%s is negative: %d" % (flag, value))
    return value


def round_limit(subject, branch, now):
    """The round's own limit in seconds, from the receipt's `window()`.

    Refuses rather than guessing: no receipt, or a receipt with no open round, means the
    share has no denominator, and an invented one is a bound on nothing.

    ⚠️ **Every failure here is `REFUSED`, never a traceback.** An unknown `--branch`
    (`slug()` raises `ValueError`) or a receipt module that cannot be loaded would
    otherwise escape the `Refused` handler as an uncaught exception and exit 1 — a code
    the caller reads as neither `CONTINUE` nor `TERMINAL` nor `REFUSED`, which is the
    three-state contract this script exists to keep.
    """
    try:
        slug_value = _slug(subject, branch)
        started, limit, basis = window(slug_value, now)
    except Refused:
        raise
    except Exception as exc:  # noqa: BLE001 -- every failure is REFUSED, never exit 1
        raise Refused("cannot resolve the round's limit (%s: %s)" % (type(exc).__name__, exc))
    if started is None or not limit:
        raise Refused(
            "no open round for %s (%s) -- the sweep's share has no round to take a share "
            "of; run --start first" % (slug_value, basis)
        )
    return float(limit), basis


def progress(completed, total):
    """`<n>/<total>`, or `<n>/?` when the caller did not pass a total."""
    return "%d/%s" % (completed, total if total else "?")


def render_terminal(elapsed, share, completed, total, remaining):
    """The TERMINAL line. One line, leading token fixed, nothing after it.

    It names the share, the overshoot, the progress and every section left unread,
    because the whole point of a wall clock over a pass cap is that the stop is legible:
    a reader must be able to tell a bounded sweep from a complete one without
    re-deriving anything.
    """
    left = max(total - completed, 0) if total else len(remaining)
    named = ", ".join(remaining) if remaining else "none named"
    return (
        "TERMINAL: fleet sweep share exhausted -- elapsed %ds >= share %ds; "
        "overshoot=%ds; completed %s sections, %d left unread: %s -- reported as a "
        "failure, never a hold" % (int(elapsed), int(share), max(int(elapsed) - int(share), 0),
                                   progress(completed, total), left, named)
    )


def refuse_remainder(total, completed, remaining):
    """True when the named remainder does not match `total - completed`.

    The count and the names are two halves of one report: a name count that does not
    match the remainder hides sections while the count stays correct.
    """
    left = max(total - completed, 0) if total else 0
    if total and len(remaining) != left:
        print(
            "fleet-sweep-budget: REFUSED -- %d section(s) left unread but %d "
            "`--remaining` name(s) given; pass exactly one per unread section, and none "
            "when none are left (a name count that does not match the remainder hides "
            "sections while the count stays correct)" % (left, len(remaining)),
            file=sys.stderr,
        )
        return True
    return False


def main():
    parser = argparse.ArgumentParser(
        description="Bound the fleet sweep leg by its share of the round's limit."
    )
    parser.add_argument("--subject", required=True,
                        help='the round subject (the fleet tier uses "Fleet Manager")')
    parser.add_argument("--branch", default="fleet",
                        help="the session tier; `fleet` selects the fleet round's receipt")
    parser.add_argument(
        "--started-at",
        required=True,
        help="the sweep leg's own start, ISO8601 (read once with "
             "`date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ`)",
    )
    parser.add_argument(
        "--share-percent",
        type=int,
        default=DEFAULT_SWEEP_SHARE_PERCENT,
        help="the sweep's share of the round's limit, in percent (default %d)"
             % DEFAULT_SWEEP_SHARE_PERCENT,
    )
    parser.add_argument("--completed", default="0", help="sections already read this sweep")
    parser.add_argument("--total", default="0", help="sections in this sweep's set")
    parser.add_argument(
        "--remaining",
        action="append",
        default=[],
        metavar="NAME",
        help="a section left unread; repeat once per section so TERMINAL can name them",
    )
    parser.add_argument(
        "--now",
        default=None,
        help="the current time, ISO8601 (defaults to the real clock; a test seam)",
    )
    args = parser.parse_args()

    try:
        started = parse_stamp(args.started_at, "started-at")
        now = parse_stamp(args.now, "now") if args.now else datetime.datetime.now().astimezone()
        completed = non_negative(args.completed, "completed")
        total = non_negative(args.total, "total")
        if not 0 < args.share_percent < 100:
            raise Refused("--share-percent must be between 1 and 99: %d" % args.share_percent)
        limit, basis = round_limit(args.subject, args.branch, now.timestamp())
    except Refused as exc:
        print("fleet-sweep-budget: REFUSED -- %s" % exc, file=sys.stderr)
        print(
            "  a refused read is not a measurement: take neither the CONTINUE nor the "
            "TERMINAL branch on it",
            file=sys.stderr,
        )
        return REFUSED

    elapsed = (now - started).total_seconds()
    if elapsed < 0:
        print(
            "fleet-sweep-budget: REFUSED -- --started-at is %ds in the future (clock skew, "
            "or the wrong stamp); an unreadable elapsed time is not a share verdict"
            % int(-elapsed),
            file=sys.stderr,
        )
        return REFUSED

    share = limit * args.share_percent / 100.0
    # ⚠️ Validated on EVERY branch, never only on TERMINAL. A mismatched remainder is a
    # refused read whatever the clock says: checking it only when the share is spent let a
    # CONTINUE answer a report whose count and names disagree, and the reader would then
    # carry that malformed pair into the next pass.
    if refuse_remainder(total, completed, args.remaining):
        return REFUSED

    if elapsed >= share:
        print(render_terminal(elapsed, share, completed, total, args.remaining))
        return TERMINAL

    print(
        "CONTINUE elapsed=%ds remaining=%ds share=%ds completed=%s (round limit %ds, %s)"
        % (int(elapsed), int(share - elapsed), int(share), progress(completed, total),
           int(limit), basis)
    )
    return CONTINUE


if __name__ == "__main__":
    sys.exit(main())
