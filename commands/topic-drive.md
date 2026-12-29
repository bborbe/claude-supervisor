---
description: ONE round of the TOPIC manager loop — read the goals this topic declares, drive each goal's rows through the goal-drive act leg, render the goal table. The round the detached sweep gate wakes, and runnable by hand. Drives goals, never workers.
allowed-tools:
  - Task
  - Read
  - Edit
  - Monitor
  - Skill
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
  - Bash(claude-wrapper:*)
  - Bash(close-worker:*)
  - Bash(echo:*)
  - Bash(gh:*)
  - Bash(git tag:*)
  - Bash(wezterm cli list:*)
  - ListAgents
  - SendMessage
  - mcp__tts__say
  - mcp__supervisor__list_agents
  - mcp__supervisor__agent_status
  - mcp__supervisor__answer_permission
  - mcp__supervisor__manager_census
argument-hint: "[topic] [--interval <N>m] (topic detected when omitted)"
---
⚠️ **A voiced question is also a board card** — any `mcp__tts__say` containing `?` is paired with an `attention-ask post` within 60 s. [`docs/voice-asks.md`](../docs/voice-asks.md).

Topic-drive — **the topic tier's round**. The detached sweep gate wakes it by naming THIS
command; the arm (`/supervisor:topic-loop`) is invoked **once** and is **never** re-invoked
from a wake. ⚠️ **This round arms no wakeup** — the sweep gate is the topic tier's sole wake
source.

⚠️ **A topic-tier verb — never run it from a worker session.** A worker carries a task; a
manager carries a subject and a loop. A worker that needs a subject driven routes it to its
manager with `SendMessage` and says so.

⚠️ **The rows are GOALS.** The topic tier may open a worker, but it does so on demand
with `/supervisor:open --task`, never by sweeping one here (`docs/session-tiers.md` § The
three tiers). A worker row is reported upward to this topic manager.

## Router — read a step file only when its When holds

| # | Step | When | File |
|---|---|---|---|
| 0a | Write the liveness record | every round, before the pre-dispatch gate | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-liveness.md` |
| 1 | Resolve the topic and its declared goals | manager start; the declaration read re-runs every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/topic-resolve.md` |
| 2 | Take the round's readings | every tick, **before** the sweep dispatch | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-readings.md` |
| 2b | Quiet check | every tick, after the readings | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-quiet.md` |
| 3 | Sweep — the goal rows and their manager state | every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/topic-sweep.md` |
| 4c | Closure — close what the evidence already finished | every tick, after the sweep | `${CLAUDE_PLUGIN_ROOT}/commands/steps/goal-closure.md` |
| 4f | Approve the goals and tasks the topic's criteria need | an unflagged `phase: todo` row, before row 5 | `${CLAUDE_PLUGIN_ROOT}/commands/steps/manager-approve.md` |
| 4g | Recommend scope | every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/manager-recommend.md` |
| 5 | Drive — dispatch the act leg for every declared goal | every tick, after the sweep — gated on the frozen-tree predicate | `${CLAUDE_PLUGIN_ROOT}/commands/steps/topic-drive-act.md` |
| 5d | Own parks | every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/own-parks.md` |
| 6 | Start — the goal managers the topic's open boxes need | every tick, after row 5d | `${CLAUDE_PLUGIN_ROOT}/commands/steps/topic-start-goals.md` |
| 12 | Tail — re-arm the `Monitor` channels | end of every tick | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-tail.md` |
| 13 | Self-improvement | before the session ends, or a sweep exposes a gap | `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-self-improvement.md` |

⚠️ **The rules do not live here, and that is deliberate.** Every always-hold invariant and
gate is **inline in the arm** (`commands/topic-loop.md`); every per-round rule lives in
**exactly one** step file above. Restating a rule here would give it two homes, and a rule
with two homes drifts. If you need a rule that is not in a step file you have read, read the
arm or the step file — do not act from memory of a previous round.

## Arguments

- **`$1` (optional — resolved from the session when omitted):** the **topic name**. A goal
  name is the wrong tier — print `❌ "<name>" is a goal, not a topic — use
  /supervisor:goal-drive.` and stop.
- **`--interval <N>m`** is the **arm's**, not this command's: accepted so the wakeup's
  prompt parses. Step 12 re-arms only the `Monitor` channels (no `noop` correction).

## Drive — the act leg, dispatched from step 5

⚠️ **Row 0a — this topic manager's own liveness record — runs here each round, before the drive.** It records the **topic's** cadence, not a goal's; a loop-sourced subject would arm a goal under the topic branch. Rule: `${CLAUDE_PLUGIN_ROOT}/commands/steps/round-liveness.md` — `--branch topic`.

⚠️ **The per-goal keep-alive is retired (2026-11-24); goal OWNERSHIP is not (2026-11-28).**
There is no `--goal` keep-alive path left to call; never record a goal manager's verdict. A goal manager is kept alive by its own round while it reads
`owner`. The round's act is the **goal-drive act leg**, dispatched per declared goal from
`commands/steps/topic-drive-act.md` (router row 5), and the act leg asks
`claude-wrapper takeover-leg` before driving: a goal whose manager is live is **not** driven
here, and a goal whose manager is gone is driven as a **takeover — open workers only**, with
new work reported `WAITING` and never opened.

⚠️ **Drop every goal whose page reads a terminal `status` before driving it** — the goal-drive
act leg reaps a finished worker; it never re-opens a closed goal.

## Start — the goal managers the topic's open boxes need (R10)

The topic manager starts the goal manager of an approved goal that closes a named open item of
the topic (operator ruling 2026-12-28, `docs/design.md` R10). The step is
`commands/steps/topic-start-goals.md` (router row 6): it reads the topic's open closing items,
asks `claude-wrapper topic-start decide` which goals may start, and opens each `start[]` goal
with `/supervisor:open --goal "<goal>"`. A refused goal is a table line with its named reason,
never a start.

⚠️ **The bounds hold:** at most 3 goal managers per topic (`topicstart.DefaultPerTopic`) and
never past the fleet's manager ceiling. A goal manager the wrapper's flagged tick opens on an
operator flag is unchanged. The act leg opens no goal manager — it drives rows; the start is
this round's own row 6.

⚠️ **`topic-spawn.py --rank` and `/supervisor:topic-spawn "<goal>"` stay gone.** `topic-spawn`
is the topic ceiling check only (`--topic-open`, `commands/topic-spawn.md`); the start lives in
this round's step, not in a spawn script.

## What this round must never do

- **Never manage a worker** — no `goal-spawn`, no `SendMessage` to a worker, no nudging a
  task. A worker row is reported to this topic manager; the act leg drives it.
- **Never classify a task.** This tier's rows are goals and their managers; the task buckets
  are the goal round's, in `agents/goal-sweep-reader.md`.
- **Never decide an operator gate.** You surface it; the operator answers it.
- **Operator work reaches the operator in one of three ways — never as a verdict request in your closer.** The test and its order are in [`docs/attention-and-delegation.md`](../docs/attention-and-delegation.md) § 4 and [`docs/role-mode-matrix.md`](../docs/role-mode-matrix.md) § Rule 5; apply them, do not restate them. A single answer (a yes/no, a pick between named options) → an attention card. Work the operator must do (an export, a play-test, a review of generated output) → file it as its own `role: human` row assigned to the operator, add it to the driving agent row's `blocked_by`, and name that row in your closer line — the closer names the row, it never carries the request. A row whose own work is finished and waits only on the operator's verdict → `phase: human_review`, raised by the worker's `/vault-cli:complete-task`; you read that phase, you never write it, and you put no card and no row on top.
- **Close on complete evidence; tick only with an inline citation.** This tier closes only
  the topic page itself (**SC + `# Completion Gate`** — the topic's own contract, and the
  reason the reader takes `--kind topic`) — never a task, which belongs to its goal's manager
  and which this tier never reads — through `${CLAUDE_PLUGIN_ROOT}/commands/steps/goal-closure.md`,
  which is the rule's only execution home and carries the verbs, the `--vault` contract and
  the terminal guard. ⚠️ **Tick only on a resolved citation (Step 0); never set `status` to close**
  — closure follows the evidence, and a close that would need
  `--force` is one you do not make. A member goal, closable or not, is routed to its own
  manager (it closes it on its own SC + DoD), never closed from here.
- **Never claim an act the script reported it could not perform.** If a tool failed to bind,
  carry that through rather than smoothing it.
