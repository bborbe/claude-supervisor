#!/usr/bin/env python3
"""The fleet tier's keep-alive for a goal manager whose goal no topic declares.

Revived 2026-11-28 (operator ruling, card 159d5d58). The goal-manager tier was merged into
the topic tier on 2026-11-24 and this leg was retired to a refusing stub; that merge also
removed the goal page as an ownership source. Both are reversed here: a goal manager owns its
goal's workers, and a goal manager with **no topic above it at all** is a first-class shape —
the partial tree — so it needs a keeper of its own.

⚠️ **This leg never opens a goal manager.** How and when one is opened is unchanged: the
wrapper's flagged tick, on an operator flag. A goal with no recorded session is REPORTED, not
opened — a keeper that opened would be a second spawn route outside every gate.

The decision is deliberately thin because the chain lives in ONE place: `scripts/owner.py`.
This leg asks it two questions and re-derives neither — `declaring_topic()` (is this goal this
leg's population at all?) and `keeper_detail()` (what does the goal's OWN page say?).

⚠️ **The goal's OWN verdict, never `of_subject()`'s.** `of_subject(branch="goal")` answers with
the DECLARING TOPIC's ownership once the goal's own manager reads `not-owner`. Read here, that
printed an owning topic manager as *"goal manager <topic session> is live"* — a `jump` over a
goal manager that was in fact dead — so a goal a topic declares had its dead manager reported
healthy by the one leg asked about it. `keeper_detail()` keeps the rungs apart: its tier says
whether the goal's own page decided, and its fell-through list carries the goal's own
`not-owner` answer.

⚠️ **A goal a topic declares is refused, not kept.** `docs/session-tiers.md` § Keep-alive gives
this leg the goals NO topic declares; a declared goal's manager is kept by its own round and
the wrapper's flagged tick, and its open workers by the nearest live manager above it. Acting
on one here would be a second keeper on a row another tier already holds, so the answer is
`not-topicless` and exit 1 — a selection that handed this leg the wrong population should be
seen, not absorbed.

The first line of stdout is the verdict, one token:

  jump           the goal manager is live and armed — its own round is running
  resume         the recorded session is ABSENT — the only verdict that licenses a resume
  leave          the loop reads STOPPED — a deliberate stand-down is never resumed
  absent         the page records no session — reported, never opened
  not-topicless  a topic declares this goal — another tier keeps it; nothing is done here
  cannot-tell    a read could not decide — report, never act

Exit codes: 0 answered (`jump` / `resume` / `leave` / `absent`) · 1 refused or undecidable
(`not-topicless` / `cannot-tell`) · 2 argparse refused.
"""

from __future__ import annotations

import argparse
import importlib.util
import pathlib
import sys

_HERE = pathlib.Path(__file__).resolve().parent


def _owner():
    """`scripts/owner.py`, loaded by path — the module is not an importable package."""
    spec = importlib.util.spec_from_file_location("owner", str(_HERE / "owner.py"))
    mod = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(mod)
    return mod


def main(argv: list[str]) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--vault", required=True, help="the vault ROOT path")
    ap.add_argument("--goal", required=True, help="the goal whose manager this leg keeps")
    ap.add_argument("--goals-dir", help="override the goals folder")
    ap.add_argument("--topics-dir", help="override the topics folder")
    a = ap.parse_args(argv)

    o = _owner()
    goals_dir = a.goals_dir or ""
    topics_dir = a.topics_dir or ""

    # ⚠️ **Population first.** Whether a topic declares the goal decides whether this leg may
    # speak about it at all, and it is asked before the goal's own page is read: a declared
    # goal whose manager is live would otherwise be answered `jump` by a leg that does not
    # keep it. An unreadable topics folder is NOT "no topic declares it" — `declaring_topic()`
    # raises rather than answering, and that is `cannot-tell` here for the same reason.
    try:
        topic = o.declaring_topic(a.vault, a.goal, topics_dir)
    except o.Unreadable as err:
        print("cannot-tell")
        print(f"{a.goal}: could not establish that no topic declares it ({err}) — "
              f"an undecidable read never resumes")
        return 1
    except Exception as err:  # noqa: BLE001 — a probe failure is cannot-tell, never a crash
        print("cannot-tell")
        print(f"{a.goal}: the resolver could not answer ({err})")
        return 1
    if topic:
        print("not-topicless")
        print(f"{a.goal}: declared by topic {topic} — not this leg's population; its manager "
              f"is kept by its own round and the wrapper's flagged tick, its open workers by "
              f"the nearest live manager above it")
        return 1

    try:
        tier, rung, fell = o.keeper_detail(
            a.vault, goals=[a.goal], directory=goals_dir, topics_dir=topics_dir)
    except Exception as err:  # noqa: BLE001 — a probe failure is cannot-tell, never a crash
        print("cannot-tell")
        print(f"{a.goal}: the resolver could not answer ({err})")
        return 1

    # `keeper_detail()` returns the goal's own `Ownership` as the deciding rung when it owns or
    # is `cannot-tell`, and files it under `fell` when it reads `not-owner`. Either way `own`
    # below is the GOAL PAGE's verdict and nothing else's.
    if tier == o.KEEPER_GOAL:
        own = rung
    elif tier == o.KEEPER_FLEET and fell:
        own = fell[0][1]
    else:
        # A topic rung answered although none declared the goal a moment ago: the topics folder
        # changed between the two reads. Neither read is trusted over the other.
        print("cannot-tell")
        print(f"{a.goal}: the declaring-topic read changed between two reads — "
              f"an undecidable read never resumes")
        return 1

    # LIVE + armed → the goal manager is running its own round; nothing to do.
    if own.is_owner:
        print("jump")
        print(f"goal manager {own.session_id} is live ({own.describe()})")
        return 0

    # ⚠️ An unmeasurable manager is NOT an absent one. Resuming here would put a second
    # keeper on a goal that may already have one.
    if own.is_cannot_tell:
        print("cannot-tell")
        print(f"{a.goal}: {own.reason} ({own.describe()}) — an undecidable read never resumes")
        return 1

    # ⚠️ A deliberate stand-down is not a lapse. `manager-liveness.py --stop` writes
    # `<slug>.stopped` — `/supervisor:stop` runs it, and so does a finished goal manager through
    # `goal-finish-report.py --apply` — and `--state` then reports STOPPED, which `owner.py`
    # maps to this reason whatever the session reads.
    # ⚠️ `/supervisor:close` writes NO such marker, so a closed session is still
    # indistinguishable from a crashed one and is resumed below — the close marker is a
    # missing input, not a thing this leg can infer.
    if own.reason == "loop-stopped":
        print("leave")
        print(f"{a.goal}: cadence STOPPED — a deliberate stand-down is not a lapse")
        return 0

    # No session recorded → report, never open. Opening belongs to the flagged tick. The
    # resolver's detail rides along because a goal whose PAGE is missing lands here too, and
    # a dangling name must stay distinguishable from a page that simply records no manager.
    if own.reason == "no-session":
        print("absent")
        print(f"{a.goal}: no goal manager recorded — open one from the flagged tick, "
              f"never from this keeper" + (f" ({own.detail})" if own.detail else ""))
        return 0

    # ABSENT → the only verdict that licenses a resume, and it is matched by NAME. A
    # `not-owner` reason this leg does not know is not a licence: falling through to `resume`
    # on it would restart a manager on whatever word the resolver learns next.
    if own.reason == "session-absent":
        print("resume")
        print(f"{a.goal}: goal manager {own.session_id or '(none)'} is absent "
              f"({own.describe()}); resume with /supervisor:open --goal \"{a.goal}\"")
        return 0

    print("cannot-tell")
    print(f"{a.goal}: {own.verdict} for an unrecognised reason {own.reason!r} "
          f"({own.describe()}) — only `session-absent` licenses a resume")
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
