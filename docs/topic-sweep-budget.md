# The topic sweep budget

The single home for the topic act leg's wall-clock bound: why it exists, why it is a
clock rather than a goal count, and what its three branches mean.
`agents/topic-drive-act.md` step 1 states the rule and points here; the script is
`scripts/topic-sweep-budget.py`.

## The defect

`agents/topic-drive-act.md` step 1 runs the goal round's legs for every goal this tier
keeps — tracked set, readings, `supervisor:goal-sweep-reader`, save, drive. Nothing
bounded the loop, so its duration was a function of how many goals carried a
session-bearing open row, which is exactly the number that grows as the fleet grows.

Measured on `Development Pipeline Throughput` (60 declared goals, 900 s tick):

| Round | Sweep-reader dispatches | Goals driven | Act-leg wall time |
|---|---|---|---|
| 24 | 16 | 16 | 33 min |
| 25 | 10 | 2 | 35 min |
| 26 | 1 (caller-capped at 4) | 1 | 14 min |

Round 25 is the measurement: cutting the drives from 16 to 2 did **not** shorten the
round — the ten sweep dispatches were the whole 35 minutes. Round 26 fit only because
the caller pasted a hard cap into the dispatch prompt; the agent file still permitted
unbounded sweeps, so the overrun returned the moment a caller did not.

## Why a wall clock, and not a goal cap

A goal cap truncates coverage and reports nothing, so a narrowed sweep is
indistinguishable from a complete one. A wall clock that ends the loop **loudly** is the
opposite shape: the bound is named, the goals swept are counted, and every goal left is
reported as unswept. A caller reading the report can tell a bounded stop from a complete
sweep.

**The bound can only ever shorten a walk.** It admits no goal the leg would have
skipped, and it licenses no act on a goal it did not sweep.

## The contract

Read the act leg's own start **once** (`date -u +%Y-%m-%dT%H:%M:%SZ`) and, **before
every `goal-sweep-reader` dispatch**, run:

```bash
python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/topic-sweep-budget.py \
  --started-at "<that stamp>" --swept <n> --total <m> --remaining "<goal>" [--remaining "<goal>" ...]
```

⚠️ **One clock for the whole loop, never one per goal.** The act leg is a single agent
session that loops over the topic's goals; a clock restarted per goal would bound the
round at `goals x the constant`, which is no bound at all.

The verdict is the leading token:

| token | exit | act |
|---|---|---|
| `CONTINUE` | 0 | dispatch the next goal's sweep |
| `TERMINAL:` | 3 | **stop dispatching** — print the line verbatim on the report's `Waiting` block, and report every goal it names as `Not swept (budget)` |
| `REFUSED` | 2 | the read failed, so there is **no** bound — say so, and take **neither** branch |

⚠️ **`REFUSED` is a third state, not a flavour of the other two.** A caller that reads a
refused clock as `CONTINUE` has no bound at all while every check reads green — the exact
unbounded state the fix exists to end. A caller that reads it as `TERMINAL` stops a
sweep on a typo.

⚠️ **One `--remaining` per unswept goal, always.** The count (`total − swept`) and the
names are two halves of one report, and a single name for a larger remainder reads as
complete while hiding the rest. When `--total` is given and the names do not match the
remainder, the script answers `REFUSED` rather than print a half-named line.

⚠️ **An unswept goal is reported, never driven.** A goal the bound left gets no sweep,
no drive and no verdict — it is named under `Not swept (budget)` so the next
round picks it up.

## Single homes

- **The bound's value** is the `DEFAULT_BUDGET_SECONDS` constant in
  `scripts/topic-sweep-budget.py`, and nowhere else. A second copy in prose is one a
  `grep` cannot tell from a real one.
- **The rule** is `agents/topic-drive-act.md` step 1.
- **This page** is the rationale. `scripts/check-topic-sweep-budget.py` keeps the clause
  wired to the script — the callee exists, the script is named at least twice, the
  verdict read precedes the dispatch, all three branch tokens survive, and the value is
  stated nowhere in the prose. `scripts/tests/test_topic_sweep_budget.py` exercises the
  bound's own verdicts, including the at-the-bound case and the `REFUSED` third state.
