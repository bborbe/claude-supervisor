---
description: ONE round of the manager loop for ONE subject — reap the finished, nudge the stuck, spawn on the handover, classify, render and re-arm. The same round the wakeup runs, and runnable by hand. Name via $1, else detected from the session; the branch (topic vs goal) is auto-detected, never guessed. Manager Session runbook.
allowed-tools:
  - Task
  - Skill
  - Read
  - Edit
  - Monitor
  - AskUserQuestion
  - Bash(grep:*)
  - Bash(ls:*)
  - Bash(cat:*)
  - Bash(awk:*)
  - Bash(mkdir:*)
  - Bash(vault-cli:*)
  - Bash(pgrep:*)
  - Bash(ps:*)
  - Bash(stat:*)
  - Bash(find:*)
  - Bash(date:*)
  - Bash(python3:*)
  - Bash(curl:*)
  - Bash(jq:*)
  - Bash(claude-wrapper:*)
  - Bash(close-worker:*)
  - Bash(attention-controller-board-count:*)
  - Bash(echo:*)
  - Bash(gh:*)
  - Bash(git tag:*)
  - Bash(kubectl*:*)
  - ListAgents
  - SendMessage
  - mcp__tts__say
  - mcp__supervisor__spawn_agent
  - mcp__supervisor__list_agents
  - mcp__supervisor__agent_status
  - mcp__supervisor__answer_permission
  - mcp__supervisor__await_permission
argument-hint: "[goal|topic] [--interval <N>m] (subject detected when omitted; interval defaults to 15m)"
---
Manager-drive — **the round**: one round, once, against one subject. **This is the round, not the arm.** The wakeup runs this command; the arm (`/supervisor:goal-loop`) is invoked **once**, never from a wakeup — this file is the **round** (read every wakeup), `commands/goal-loop.md` the **arm** (read once). ⚠️ **The liveness record is the exception — row 0a writes it every round; "not the arm" governs only the wakeup.**

⚠️ **A manager-tier verb — never run it from a worker session.** A worker carries a *task*; a manager a subject and a loop; driving a tracked set from a worker collapses the two roles silently (`docs/fleet-surface.md` § Session roles). A worker needing a subject driven routes it to its manager with `SendMessage`.

## Router — read a step file only when its When holds

Paths are relative to `${CLAUDE_PLUGIN_ROOT}/`.

| # | Step | When | File |
|---|---|---|---|
| 0 | Pre-dispatch gate | by-hand rounds only | `commands/steps/round-predispatch.md` |
| 0a | Write liveness record | every round, before the pre-dispatch gate | `commands/steps/round-liveness.md` |
| 1 | Resolve subject and tracked set | every tick (declaration read refreshes per firing) | `commands/steps/goal-resolve.md` |
| 2 | Round readings | every tick, **before** the sweep dispatch | `commands/steps/round-readings.md` |
| 2b | Quiet check | every tick, after the readings | `commands/steps/round-quiet.md` |
| 3 | Sweep | every tick | `commands/steps/goal-sweep.md` |
| 4c | Closure | every tick, after the sweep | `commands/steps/goal-closure.md` |
| 4 | Classify rows | every tick, after the sweep | `commands/steps/goal-classify.md` |
| 4b | Coverage | every tick, before the drive leg | `commands/steps/goal-coverage.md` |
| 4d | Plan undriven boxes | every tick, after row 4b | `commands/steps/goal-plan-undriven.md` |
| 4g | Recommend scope | every tick | `commands/steps/manager-recommend.md` |
| 4e | Recheck stalled goal | the `claude-wrapper goal-stall` trigger fired (exit 10), or a criterion's probe is invalid | `commands/steps/goal-recheck.md` |
| 4f | Approve | an unflagged `phase: todo` row, before row 5 | `commands/steps/manager-approve.md` |
| 5 | Drive | every tick, after the table renders | `commands/steps/goal-drive.md` |
| 5b | Parked workers | every tick, after the drive leg returns | `commands/steps/goal-parked.md` |
| 5d | Own parks | every tick | `commands/steps/own-parks.md` |
| 6 | Spawn on handover | the drive leg returned `To open` / `To resume` rows | `commands/steps/goal-spawn.md` |
| 7 | Repair | the `Audit` block carried `repairable` rows | `commands/steps/goal-repair.md` |
| 8 | Gate relay | the round has `waiting-on-human` or `waiting-approval` rows | `commands/steps/goal-gates.md` |
| 9 | Under-target offer | live workers below target **and** no ready row | `commands/steps/goal-under-target.md` |
| 11 | Fleet-manager handoff | a fleet-loop session is on `ListAgents` and the sets changed | `commands/steps/goal-handoff.md` |
| 12 | Tail — re-arm `Monitor` | end of every tick | `commands/steps/round-tail.md` |
| 13 | Self-improvement | before the session ends, or a sweep exposes a gap | `commands/steps/round-self-improvement.md` |
| 14 | Unowned check | before declaring any member task unowned | `commands/steps/goal-unowned.md` |

⚠️ **Row 4c runs before row 4, whatever its label reads** — the classify decides its `done` bucket from `status`, so a page closed after it reads as active and rows 5–6 act on that stale bucket.

⚠️ **Opening a worker is bound by `docs/fleet-surface.md` § Spawn a worker item 6** — the mode is passed in both directions (`mode: headless` → `interactive=false`, `mode: interactive` → `interactive=true`). This file grants the tool but does not open; the binding and call live in `commands/steps/goal-spawn.md`.

**Read a step file only when its `When` holds**; if its text is not in context (after a compaction, say) **re-read it**, and **re-read on a content change too** (`steps/rules.md` § Re-read the router).

⚠️ **The `#` column is a stable label, not a running order — `When` sequences the round.** Rows 6–7 are referenced by number elsewhere; a new step takes a letter suffix (`4b` between 4 and 5).

⚠️ **The rules do not live here, deliberately.** Always-hold invariants and gates are inline in the arm (`commands/goal-loop.md`); each per-round rule lives in one step file above — a rule with two homes drifts. This command is the map; for a rule not in a step file you read, read the arm or that step file, never act from memory of a previous round.

⚠️ **A round assumes no context left over from the previous round** — state lives on disk (tracked-set file, snapshot, verdicts cache); re-read what a step needs.

## Arguments

- **`$1` (optional — resolved from the session when omitted):** the **subject** — a goal name matching a page in `24 Goals/`, or a topic name matching a page in `23 Topics/` *(operator's vault)*. The branch is detected from the resolved page (step 1), never assumed. `/goal-drive "Sample Task"` → explicit; `/goal-drive` (bare) → § Subject resolution in the arm (`docs/subject-resolution.md`), the same rule `/goal-loop` and `/goal-status` use. ⚠️ **A topic subject's round is `commands/topic-drive.md`** — this command no longer grants the wakeup tools.
- **`--interval <N>m`** is carried on the wake prompt, not set by this command. The goal loop arms no wakeup — the detached sweep gate types the round prompt with this interval on a change (`/supervisor:goal-loop` § step 3 arms no `ScheduleWakeup`). ⚠️ **This command arms nothing** — step 12 re-arms only the `Monitor` channels that expire mid-tick. ⚠️ **Row 0a reads it too** — it passes the clamped seconds to `manager-liveness --arm` (`--interval > 0`).

## What this command must never do

- **Never classify.** The sweep is `supervisor:goal-sweep-reader`'s; a second classification here would drift from the loop's.
- **Never decide an operator gate.** You surface it; the operator answers it in the session that raised it.
- **Close only via `/supervisor:close`** (`steps/rules.md`); reaping means *sending the evidence*.
- **Never claim an act the agent reported it could not perform.** If a tool failed to bind, the agent says so; carry that through, don't smooth it.
