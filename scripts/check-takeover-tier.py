#!/usr/bin/env python3
"""The topic act leg's dispatch names the tier its goal-drive gate must ask as.

`agents/topic-drive-act.md` resolves the keeper at `--tier topic`, then dispatches
`agents/goal-drive.md` for a goal this tier keeps. `goal-drive` runs the same takeover gate,
and its tier is an INPUT — a goal round names none and asks as `goal`. Unnamed, the dispatch
asks one rung below the keeper the topic tier just proved, answers `report topic`, and holds
every row: the measured zero-act round (2026-12-01, `Development Pipeline Throughput`).

A prose input is exactly the thing a later edit drops silently — the dispatch reads fine, the
gate reads fine, and the round acts on nothing. This guard pins both halves: the topic act leg
names `tier: topic` on the dispatch, and goal-drive's gate line reads the named tier with its
`goal` default instead of the constant `<this leg's tier>`.

**What this proves, and what it does not.** It proves the text is present and the old constant
is gone. It does not prove a round acted; the live evidence is the round's own drive artifact.
"""

import sys
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
TOPIC_ACT = REPO / "agents" / "topic-drive-act.md"
GOAL_DRIVE = REPO / "agents" / "goal-drive.md"

#: The hand-down the topic act leg must state on its goal-drive dispatch.
TOPIC_MARKER = "tier: topic"
#: The input goal-drive's gate line must read (default `goal`, named by the caller).
GOAL_MARKER = "the tier your dispatch named"
#: The constant this change replaces — asking as `goal` for a topic-kept goal holds every row.
OLD_CONSTANT = "--tier <this leg's tier>"


def main() -> int:
    failures: list[str] = []

    topic = TOPIC_ACT.read_text(encoding="utf-8")
    if TOPIC_MARKER not in topic:
        failures.append(
            f"{TOPIC_ACT.relative_to(REPO)}: the goal-drive dispatch does not name {TOPIC_MARKER!r}.\n"
            "      Unnamed, goal-drive asks as `goal` and holds every row this tier keeps."
        )

    goal = GOAL_DRIVE.read_text(encoding="utf-8")
    if GOAL_MARKER not in goal:
        failures.append(
            f"{GOAL_DRIVE.relative_to(REPO)}: the gate line does not read {GOAL_MARKER!r}.\n"
            "      The tier is an input; a constant re-holds the topic tier's rows."
        )
    if OLD_CONSTANT in goal:
        failures.append(
            f"{GOAL_DRIVE.relative_to(REPO)}: still carries {OLD_CONSTANT!r}.\n"
            "      That constant is the defect: it asks as `goal` for a topic-kept goal."
        )

    if failures:
        print(f"takeover-tier FAILED: {len(failures)} problem(s)", file=sys.stderr)
        for f in failures:
            print(f"  - {f}", file=sys.stderr)
        return 1

    print(
        "takeover-tier ok: the topic act leg names tier: topic and goal-drive reads the named tier"
    )
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
