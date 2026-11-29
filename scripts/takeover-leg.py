#!/usr/bin/env python3
"""May THIS tier act on a row? The takeover gate — the rule's one executable home.

`docs/session-tiers.md` § The nearest-live-manager chain states the takeover contract in
prose: when a manager goes `not-owner`, the next live tier keeps its still-open rows alive,
nudges them, answers their gates and reaps the finished ones; it opens **no new worker** for
that subject; and a tier never acts on a row whose nearest lower manager reads `owner`, so no
row is driven twice.

Until this script, that rule had no executable home at all. The nudge and reap legs are prose
in `agents/goal-drive.md` (steps 1 and 2) and `agents/topic-drive.md`, so a prompt could keep
the sentence and drop the call — which is exactly what a prose pin cannot catch. This script
is the call: the two agent docs ask it and act on its first field, and
`scripts/tests/test_takeover_leg.py` drives it against a fixture vault.

Compose, never re-derive
------------------------
Every ownership answer comes from `scripts/owner.py`'s `keeper_detail()`. This file holds no
rule of its own about sessions, loops, pages or vaults — if it ever grew one, the resolver and
this gate would drift and a row would be driven by two tiers or none. The gate only maps the
resolver's `(tier, Ownership)` answer plus the requested action onto a decision.

Decisions — one line, first field
---------------------------------
  act       this tier is the keeper and may perform the requested action
  hold      a lower manager owns the row, or the read is unresolved — do nothing
  waiting   an `open` on a taken-over subject; new work waits for a goal manager
  report    a HIGHER tier owns the row; leave it to that tier

⚠️ **Fail closed.** `cannot-tell`, an unreadable owner, a missing `--vault`, a missing subject
or any exception out of the resolver answers `hold`, never `act`. A takeover that acts on an
unresolved owner drives another manager's workers — the worst failure this chain can produce —
so `hold` is the tested default, not an edge case.

Why Python, not Go
------------------
The go-first rule does not reach this file: it composes `scripts/owner.py`, which is Python and
ships inside a Claude Code plugin with no build step (the plugin escape hatch in the vault's
Development Guide). A new Python script here is continuity with its one dependency, not drift.

Usage
-----
    takeover-leg.py --vault <root> --tier topic --action nudge --goal "<goal>"
    takeover-leg.py --vault <root> --tier topic --action reap  --goal "<goal>"
    takeover-leg.py --vault <root> --tier topic --action open  --goal "<goal>"

`--goal` is repeatable and tried in order, exactly as `owner.py --keeper` tries them;
`--task-topic` covers a goal-less task under a topic. Prints
`<decision>\\t<keeper>\\t<reason>` and exits 0 for every decision it can reach. Exit 2 means
the invocation could not be answered and line 1 is still `hold` — a caller that reads field 1
is safe either way.
"""
import argparse
import importlib.util
import os
import sys

HERE = os.path.dirname(os.path.abspath(__file__))

TIERS = ("goal", "topic", "fleet")
ACTIONS = ("nudge", "reap", "open")

#: The chain's order, used only to tell a LOWER owner (hold) from a HIGHER one (report). This
#: is not an ownership rule — the resolver decided who owns the row; this says whether the
#: asking tier sits below or above that answer.
_RANK = {"goal": 0, "topic": 1, "fleet": 2}


def _load(name, filename):
    """Import a sibling script as a module — never a copy of its rules."""
    spec = importlib.util.spec_from_file_location(name, os.path.join(HERE, filename))
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


owner = _load("owner", "owner.py")


def decide(asking, action, keeper, own):
    """`(decision, reason)` for one row — the takeover contract as four branches.

    `asking` is the tier performing the action, `action` one of `nudge`/`reap`/`open`,
    `keeper` the tier `owner.keeper_detail()` named, and `own` the Ownership of the rung that
    answered (`None` for the fleet fallback, which has no page).

    ⚠️ **`cannot-tell` is checked first and answers `hold`.** The resolver returns the rung's
    own tier alongside an undecidable Ownership; acting on that tier would treat an
    unmeasurable manager as absent and start a second writer over it.
    """
    if own is not None and own.is_cannot_tell:
        return "hold", "cannot-tell (%s)" % own.describe()
    if keeper == asking:
        # The takeover is open workers only: only a goal manager opens its goal's workers.
        if action == "open" and asking != "goal":
            return "waiting", "takeover is open workers only; new work waits for a goal manager"
        return "act", "this tier is the keeper (%s)" % keeper
    if _RANK[asking] > _RANK[keeper]:
        return "hold", "owned by the %s manager" % keeper
    return "report", "the %s tier owns it" % keeper


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="May this tier act on a row? The takeover gate.")
    parser.add_argument("--vault", default=None, help="the vault ROOT path")
    parser.add_argument("--tier", choices=TIERS, default="topic",
                        help="the tier asking (default: topic)")
    parser.add_argument("--action", choices=ACTIONS, default="nudge",
                        help="the action it wants to perform (default: nudge)")
    parser.add_argument("--goal", action="append", default=[],
                        help="a goal the row declares; repeatable, tried in order")
    parser.add_argument("--task-topic", action="append", default=[],
                        help="a topic the row sits under with no goal; repeatable")
    parser.add_argument("--dir", default="", help="override the subject directory")
    parser.add_argument("--topics-dir", default="", help="override the topics directory")
    args = parser.parse_args(argv)

    # ⚠️ **A refusal still prints `hold` on line 1.** The caller reads field 1, so an
    # invocation it could not answer must not look like an `act` with an empty reason.
    if not (args.vault or "").strip():
        print("hold\t\tmissing --vault")
        return 2
    if not args.goal and not args.task_topic:
        print("hold\t\tno subject (--goal or --task-topic)")
        return 2

    try:
        keeper, own, _fell = owner.keeper_detail(
            args.vault, goals=args.goal, task_topics=args.task_topic,
            directory=args.dir, topics_dir=args.topics_dir)
    except Exception as err:  # noqa: BLE001 — every failure is `hold`, never a crash
        print("hold\t\tresolver error: %s" % err)
        return 2

    decision, reason = decide(args.tier, args.action, keeper, own)
    print("%s\t%s\t%s" % (decision, keeper, reason))
    return 0


if __name__ == "__main__":
    sys.exit(main())
