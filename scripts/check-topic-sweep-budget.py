#!/usr/bin/env python3
"""The topic act leg's sweep bound has one home in code, and the clause keeps it there.

`agents/topic-drive-act.md` step 1 dispatches one `supervisor:goal-sweep-reader` per
goal this tier keeps and nothing bounded the loop, so a large sweep set ran the round
past its tick -- measured on `Development Pipeline Throughput` at 33-35 min for 10-16
dispatches against a 900 s tick. The bound now lives in
`scripts/topic-sweep-budget.py`, and this is the gate that keeps it there.

Same shape, and the same reason, as `check-drive-audit-budget.py` one tier down: a
contract an agent executes by hand needs a mechanical check, not a keep-in-sync
sentence.

Eight assertions, all required:

  (a) **`scripts/topic-sweep-budget.py` exists on disk.** The mention count below cannot
      tell a name from a working call, and a leg naming a script that is not there dies
      at runtime with `No such file` while every other assertion reads green.
  (b) `agents/topic-drive-act.md` **names the script** at least twice -- the call, and
      the single-home reference to its constant.
  (c) **The verdict read PRECEDES the sweep dispatch.** A clause that names the script
      after the dispatch it is meant to guard is prose, not a bound. Asserted by
      position: the first `topic-sweep-budget.py` mention must come before the first
      `supervisor:goal-sweep-reader` mention in the file.
  (d) The clause carries **all three branch tokens** -- `CONTINUE`, `TERMINAL:` and
      `REFUSED`. A clause naming only the happy path has dropped the stop it exists for.
  (e) **The bound's VALUE is not restated in the agent file.** The number has one home --
      the script's constant -- for the same reason the drive tier's does: a second copy
      is one a `grep` cannot tell from a real one.
  (f) **The output format carries the sweep evidence.** A `Sweep` header naming the
      dispatched count and the verbatim verdict line, and a `Not swept (budget)` header.
      Without them the round report cannot show the bound was evaluated per dispatch, and
      a criterion that asks for it has no producer -- the failure mode the drive tier
      avoided by rendering `task-auditor dispatches this run: <n> of <m> rows`.
  (g) **The clause passes the previous dispatch's measured duration.** A clause that
      names the script but never passes `--dispatch-seconds` leaves the bound a
      check-before-dispatch, so the overshoot stays a whole dispatch -- the defect the
      reservation exists to remove.
  (h) **The output format renders the overshoot and the last dispatch's duration.** The
      `Not swept (budget)` block must carry the literal `overshoot=` and `last-dispatch=`
      tokens, or the round report cannot quote the number a criterion asks for.

**What this check does not prove.** It reads what the files *say*. A clause that names
the script and then dispatches anyway passes here and fails at runtime -- that half is
behavioural, and `scripts/tests/test_topic_sweep_budget.py` is where the bound's own
verdicts are exercised. The live round's own report quoting the verdict line is the
third half, and it is SC3's.
"""
import re
import sys
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent

#: The one file allowed to name the script and to carry the clause.
ACT = "agents/topic-drive-act.md"

#: The script's name, as the clause must call it.
SCRIPT = "topic-sweep-budget.py"
MIN_SCRIPT_MENTIONS = 2  # the call, and the constant's single-home reference

#: The dispatch the bound must precede.
DISPATCH = "supervisor:goal-sweep-reader"

#: Every branch of the script's contract that the clause must keep naming.
BRANCH_TOKENS = ("CONTINUE", "TERMINAL:", "REFUSED")

#: The bound's value is READ from the script, never restated here. A hardcoded copy
#: would keep hunting for the old number after a legitimate retune, so assertion (e)
#: would silently stop guarding while every other line still read green.


def bound_value(script):
    """The script's own `DEFAULT_BUDGET_SECONDS`, or None when it cannot be read."""
    match = re.search(
        r"^DEFAULT_BUDGET_SECONDS = (\d+)$", script.read_text(encoding="utf-8"), re.MULTILINE
    )
    return match.group(1) if match else None


def main():
    failures = []

    act = REPO / ACT
    if not act.exists():
        print("check-topic-sweep-budget: FAIL", file=sys.stderr)
        print("  - %s does not exist -- the act leg has no body to check" % ACT, file=sys.stderr)
        return 1

    body = act.read_text(encoding="utf-8")

    # (a) the callee exists. Checked BEFORE the mention count, because a name is exactly
    # what the mention count cannot tell from a working call.
    script = REPO / "scripts" / SCRIPT
    if not script.exists():
        failures.append(
            "%s names `%s` but scripts/%s does not exist -- the leg would run a command "
            "that is not there, and the mention count below would still be green"
            % (ACT, SCRIPT, SCRIPT)
        )

    # (b) the script is actually wired in.
    mentions = body.count(SCRIPT)
    if mentions < MIN_SCRIPT_MENTIONS:
        failures.append(
            "%s names `%s` %d time(s), fewer than the %d a call and a single-home "
            "reference need -- the bound is being enforced some other way"
            % (ACT, SCRIPT, mentions, MIN_SCRIPT_MENTIONS)
        )

    # (c) the verdict read comes first. A bound stated after its dispatch guards nothing.
    script_at = body.find(SCRIPT)
    dispatch_at = body.find(DISPATCH)
    if script_at == -1 or dispatch_at == -1:
        failures.append(
            "%s does not carry both `%s` and `%s`, so the ordering of the verdict read "
            "against the dispatch cannot be established" % (ACT, SCRIPT, DISPATCH)
        )
    elif script_at > dispatch_at:
        failures.append(
            "%s dispatches `%s` BEFORE it names `%s` -- a bound the leg reads only after "
            "the dispatch it is meant to guard is prose, not a bound"
            % (ACT, DISPATCH, SCRIPT)
        )

    # (d) all three branches survive in the prose.
    for token in BRANCH_TOKENS:
        if token not in body:
            failures.append(
                "%s no longer names the `%s` branch of the bound -- a clause that keeps "
                "only the happy path has dropped the stop it exists for" % (ACT, token)
            )

    # (e) the value is not restated. The constant's NAME may appear; its number may not.
    # Fails CLOSED: a script whose constant cannot be read is a broken single-home rule,
    # not a free pass -- otherwise a reformatted constant silently disables this assertion.
    value = bound_value(script) if script.exists() else None
    if script.exists() and value is None:
        failures.append(
            "scripts/%s exists but no `DEFAULT_BUDGET_SECONDS = <n>` line could be read -- "
            "assertion (e) fails closed rather than passing with nothing to compare" % SCRIPT
        )
    elif value and value in body:
        failures.append(
            "the bound's value `%s` appears in %s -- it has one home, the "
            "`DEFAULT_BUDGET_SECONDS` constant in scripts/%s, and a second copy is one a "
            "`grep` cannot tell from a real one" % (value, ACT, SCRIPT)
        )

    # (f) the output format carries the sweep evidence. A criterion that asks the round
    # report for a dispatch count and a per-dispatch verdict line needs a producer.
    for header, what in (
        ("Sweep\n", "the dispatched count and the verbatim verdict line"),
        ("Not swept (budget)\n", "every goal left past the bound"),
    ):
        if header not in body:
            failures.append(
                "%s's output format no longer carries the `%s` header (%s) -- the round "
                "report cannot show the bound was evaluated, and a criterion asking for "
                "it has no producer" % (ACT, header.strip(), what)
            )

    # (g) the clause passes the previous dispatch's measured duration. Without it the
    # bound is a check-before-dispatch again, and the overshoot is a whole dispatch.
    if "--dispatch-seconds" not in body:
        failures.append(
            "%s never passes `--dispatch-seconds` -- the bound is a check-before-dispatch "
            "again, so the overshoot stays a whole dispatch (the defect the reservation "
            "removes)" % ACT
        )

    # (h) the output format renders the numbers a criterion quotes. A criterion asking
    # the report for the overshoot and the last dispatch's duration needs a producer.
    for token, what in (
        ("overshoot=", "the overshoot"),
        ("last-dispatch=", "the last dispatch's duration"),
    ):
        if token not in body:
            failures.append(
                "%s's output format no longer carries `%s` (%s) -- the round report "
                "cannot quote it, and a criterion asking for it has no producer"
                % (ACT, token, what)
            )

    if failures:
        print("check-topic-sweep-budget: FAIL", file=sys.stderr)
        for failure in failures:
            print("  - %s" % failure, file=sys.stderr)
        return 1

    print(
        "topic-sweep-budget ok: scripts/%s exists, %s names it %d time(s) before the "
        "dispatch, all %d branch tokens survive, it passes --dispatch-seconds, its output "
        "carries overshoot=/last-dispatch=, and the bound's value is stated nowhere in "
        "the prose" % (SCRIPT, ACT, mentions, len(BRANCH_TOKENS))
    )
    return 0


if __name__ == "__main__":
    sys.exit(main())
