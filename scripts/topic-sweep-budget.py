#!/usr/bin/env python3
"""The topic act leg's sweep bound -- a wall clock, never a per-goal count.

`agents/topic-drive-act.md` step 1 runs the goal round's legs for every goal this tier
keeps, and the `supervisor:goal-sweep-reader` dispatch in that loop was bounded by
nothing. Its duration was a function of how many goals carried a session-bearing open
row, which is exactly the number that grows as the fleet grows -- so the round got
slower as the topic succeeded.

Measured on `Development Pipeline Throughput` (60 declared goals, 900 s tick): round 24
dispatched 16 sweep-readers and ran 33 min, round 25 dispatched 10 and ran 35 min, and
cutting the drives from 16 to 2 did NOT shorten the round -- the sweep dispatches were
the whole of it. Round 26 fit only because the caller pasted a hard cap into the
dispatch prompt.

WHY A WALL CLOCK AND NOT A GOAL CAP. A cap truncates coverage and reports nothing, so a
narrowed sweep is indistinguishable from a complete one. A wall clock that ends the loop
LOUDLY is the opposite shape: the bound is named, the goals swept are counted, and every
goal left is reported as unswept. A caller reading the report can tell a bounded stop
from a complete sweep. This is the same rule, and the same three-branch contract, as
`scripts/drive-audit-budget.py` one tier down.

⚠️ **This bound can only ever SHORTEN a walk.** It admits no goal the leg would have
skipped, and it licenses no act on a goal it did not sweep -- an unswept goal is
reported, never driven.

Usage:
  topic-sweep-budget.py --started-at <ISO8601> [--budget-seconds N]
                        [--swept N] [--total M] [--remaining NAME ...] [--now <ISO8601>]

`--started-at` is the ACT LEG's own start, read once with
`date -u +%Y-%m-%dT%H:%M:%SZ` and passed unchanged on every call. It is one clock for
the whole loop, not one per goal: 60 goals against a per-goal clock would bound the
round at 60 x the constant, which is no bound at all. A naive stamp is read as local
time. `--now` exists so a caller that already read the clock can pass it, and so the
boundary is testable without a sleep.

Output is one line, and the leading token is the contract:

  CONTINUE elapsed=<n>s remaining=<n>s swept=<n>/<total>
  TERMINAL: topic sweep budget exhausted -- ... left unswept: <name>, <name>

Exit: 0 CONTINUE (dispatch the next goal's sweep) / 3 TERMINAL (stop and report the
      remainder) / 2 REFUSED (the arguments are unusable -- never read as a verdict).

⚠️ **REFUSED is not CONTINUE and not TERMINAL.** An unusable `--started-at` -- absent,
unparseable, or in the future -- is a read that failed, and a failed read is not a
measurement. A caller that treats it as CONTINUE has no bound at all, and one that
treats it as TERMINAL stops a sweep on a typo. Report it and take neither branch.
"""
import argparse
import datetime
import sys

#: The default wall-clock bound for one act leg's sweep loop, in seconds.
#:
#: Sized from the measurements in the module docstring and the 900 s tick: a sweep
#: dispatch costs roughly 1.3-2.3 min, and the round's non-sweep legs cost several
#: minutes of their own, so 600 s leaves the rest of the tick for them. It is a backstop
#: for the large sweep set, NOT a per-round allowance -- a quiet round dispatches one
#: sweep and never approaches it.
DEFAULT_BUDGET_SECONDS = 600

CONTINUE = 0
REFUSED = 2
TERMINAL = 3


class Refused(Exception):
    """The arguments are unusable. Never a verdict about the budget."""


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


def progress(swept, total):
    """`<n>/<total>`, or `<n>/?` when the caller did not pass a total."""
    return "%d/%s" % (swept, total if total else "?")


def render_terminal(elapsed, budget, swept, total, remaining):
    """The TERMINAL line. One line, leading token fixed, nothing after it.

    It names the bound, the progress, and every goal left, because the whole point of
    choosing a wall clock over a goal cap is that the stop is legible: a reader must be
    able to tell a bounded sweep from a complete one without re-deriving anything.
    """
    left = max(total - swept, 0) if total else 0
    named = ", ".join(remaining) if remaining else "none named"
    return (
        "TERMINAL: topic sweep budget exhausted -- elapsed %ds >= budget %ds; "
        "swept %s goals, %d left unswept: %s -- reported as a failure, never a hold"
        % (int(elapsed), budget, progress(swept, total), left, named)
    )


def main():
    parser = argparse.ArgumentParser(
        description="Bound the topic act leg's per-goal sweep loop by wall clock."
    )
    parser.add_argument(
        "--started-at",
        required=True,
        help="the act leg's own start, ISO8601 (read once with `date -u +%%Y-%%m-%%dT%%H:%%M:%%SZ`)",
    )
    parser.add_argument(
        "--budget-seconds",
        type=int,
        default=DEFAULT_BUDGET_SECONDS,
        help="the wall-clock bound for this act leg's sweep loop (default %d)" % DEFAULT_BUDGET_SECONDS,
    )
    parser.add_argument("--swept", default="0", help="goals already swept this leg")
    parser.add_argument("--total", default="0", help="goals in this leg's sweep set")
    parser.add_argument(
        "--remaining",
        action="append",
        default=[],
        metavar="NAME",
        help="a goal left unswept; repeat once per goal so TERMINAL can name them",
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
        swept = non_negative(args.swept, "swept")
        total = non_negative(args.total, "total")
        if args.budget_seconds <= 0:
            raise Refused("--budget-seconds must be positive: %d" % args.budget_seconds)
    except Refused as exc:
        print("topic-sweep-budget: REFUSED -- %s" % exc, file=sys.stderr)
        print(
            "  a refused read is not a measurement: take neither the CONTINUE nor the "
            "TERMINAL branch on it",
            file=sys.stderr,
        )
        return REFUSED

    elapsed = (now - started).total_seconds()
    if elapsed < 0:
        print(
            "topic-sweep-budget: REFUSED -- --started-at is %ds in the future (clock skew, "
            "or the wrong stamp); an unreadable elapsed time is not a budget verdict"
            % int(-elapsed),
            file=sys.stderr,
        )
        return REFUSED

    if elapsed >= args.budget_seconds:
        left = max(total - swept, 0) if total else 0
        if total and args.remaining and len(args.remaining) != left:
            print(
                "topic-sweep-budget: REFUSED -- %d goal(s) left unswept but %d "
                "`--remaining` name(s) given; pass one per unswept goal so the TERMINAL "
                "line names every one (a single name under-reports the remainder while "
                "the count stays correct)" % (left, len(args.remaining)),
                file=sys.stderr,
            )
            return REFUSED
        print(render_terminal(elapsed, args.budget_seconds, swept, total, args.remaining))
        return TERMINAL

    print(
        "CONTINUE elapsed=%ds remaining=%ds swept=%s"
        % (int(elapsed), int(args.budget_seconds - elapsed), progress(swept, total))
    )
    return CONTINUE


if __name__ == "__main__":
    sys.exit(main())
