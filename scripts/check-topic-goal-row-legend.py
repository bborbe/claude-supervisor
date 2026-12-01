#!/usr/bin/env python3
"""The goal-row legend classifies from `status`, and the liveness/phase keys must not come back.

`agents/topic-sweep-reader.md` step 3 classifies a goal row into a Status cell, and
`docs/sweep-output.md` is the file it points at as the single source for the icons. They
disagreed until 2026-11-30: the agent keyed `⌛` on `phase: todo`, `🔄` on the topic manager
being live and `🚀` on it NOT being live — so inside a topic round, where the manager is live
every time it runs, `🚀` was unreachable and every non-terminal goal read `🔄`. A caller
worked around it by pasting a corrected rule into the dispatch prompt; the defect returned the
moment a caller did not.

The rule is a *reading* — which words a bullet is built around — so no check can prove the
legend is right. What it can prove is that the specific keys that produced the defect are
absent, and that the buckets the doc requires are present. That is the whole claim.

⚠️ **The scan is scoped to the bullet definitions, not the block.** The block's own rationale
says "inside a topic round the topic manager is live every time it runs" — that sentence is the
reason the rule exists, and a whole-block grep for `is live` would fail on the explanation of
the thing it is guarding. Only the text after each bullet's em dash is a definition.

⚠️ **`phase: execution` inside `⚠️ problem` is legitimate and must survive the scan.** That
bullet is the goal-tier orphan shape: `status: in_progress` is its key, and `phase: execution`
narrows it. The forbidden key is `phase: todo`, which is what made a queued goal render `⌛`.
The distinction is the point — a blanket "no `phase` anywhere" rule would delete the orphan
shape and is not what the render doc says.

**What this proves, and what it does not.** It proves the five required buckets are present,
that each names a `status` key, that `⌛` is not a bucket, that `backlog` is stated to render no
glyph, and that no bullet definition carries one of the four forbidden predicates. It cannot
prove the buckets are *true* of the goal pages — that is a reading, and the round that produced
this guard is the evidence that no grep catches it. Anchored on the clauses' own opening words,
never on line numbers: the block moved by three lines inside one day (measured 2026-11-30).
"""

import re
import sys
from pathlib import Path

REPO = Path(__file__).resolve().parent.parent
DEFAULT = REPO / "agents" / "topic-sweep-reader.md"

START_RE = re.compile(r"^3\. \*\*Classify each goal row\.\*\*", re.M)
END_RE = re.compile(r"^4\. \*\*Count the goals\.\*\*", re.M)

# A bullet: three-space indent, `- **`<glyph> <word>`**` — then the definition.
BULLET_RE = re.compile(r"^\s{3}- \*\*`(?P<glyph>[^`]+)`\*\* — (?P<defn>.*)$", re.M)

REQUIRED = {
    "✅ done": "status: completed",
    "⏸️ blocked/hold": "status: hold",
    "🔄 progressing": "status: in_progress",
    "🚀 ready-to-start": "status: next",
    "⚠️ problem": "status: in_progress",
}

# The four predicates that produced the 2026-11-30 defect. `phase: todo` is the old `⌛` key;
# the other three are the liveness keys. `phase: execution` is deliberately NOT here.
FORBIDDEN = (
    "phase: todo",
    "topic manager is live",
    "is not live",
    "LIVE",
)


def legend_block(text: str) -> str:
    start = START_RE.search(text)
    if not start:
        sys.exit("FAIL: step 3 ('Classify each goal row') not found in the agent file.")
    rest = text[start.end():]
    end = END_RE.search(rest)
    if not end:
        sys.exit("FAIL: step 4 ('Count the goals') not found — cannot bound the legend block.")
    return rest[: end.start()]


def main() -> int:
    path = Path(sys.argv[1]) if len(sys.argv) > 1 else DEFAULT
    text = path.read_text(encoding="utf-8")
    block = legend_block(text)
    bullets = {m.group("glyph"): m.group("defn").strip() for m in BULLET_RE.finditer(block)}

    failures: list[str] = []

    for glyph, key in REQUIRED.items():
        defn = bullets.get(glyph)
        if defn is None:
            failures.append(f"missing bucket {glyph!r}")
            continue
        if key not in defn:
            failures.append(f"{glyph!r} does not name its key {key!r} — it is not status-keyed")

    # ⚠️ The key is the WHOLE backticked label (`⌛ waiting-approval`), never the glyph alone —
    # `"⌛" in bullets` is therefore always False and guards nothing. Match on the label's first
    # token. Measured 2026-11-30: the bot review caught this dead branch on the first push.
    if any(label.split()[0].rstrip("️") == "⌛" for label in bullets):
        failures.append(
            "`⌛` is a bucket again — the doc's `⌛` is waiting-on-human and has no goal-level "
            "producer; `status: next` renders `🚀`"
        )

    for glyph, defn in bullets.items():
        for bad in FORBIDDEN:
            if bad in defn:
                failures.append(f"{glyph!r} carries the retracted key {bad!r}")

    if "backlog" not in block or "NO glyph" not in block:
        failures.append("the block no longer states that `status: backlog` renders NO glyph")

    if "status: next" not in block:
        failures.append("the block no longer states `status: next` -> `🚀`")

    # `status: todo` is a documented legacy alias for `next` (vault-cli reads it as one) and
    # 9 goal pages in the operator's vault still carry it. A legend keyed only on `next`
    # renders those blank — the regression the bot review caught on 2026-11-30.
    if "status: todo" not in block:
        failures.append(
            "the block no longer names `status: todo` as the legacy alias of `next` — "
            "every goal page carrying it would render a blank Status cell"
        )

    if failures:
        print("FAIL: goal-row legend contradicts docs/sweep-output.md", file=sys.stderr)
        for f in failures:
            print(f"  - {f}", file=sys.stderr)
        return 1

    print(f"  goal-row legend status-keyed ({len(bullets)} buckets, no liveness/phase key)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
