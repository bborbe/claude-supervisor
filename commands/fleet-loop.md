---
description: Arm the stateful fleet loop — invoked ONCE, then every wakeup runs the round `/supervisor:fleet-drive`. Repeats by default at its `--interval` (default 15 min) via ScheduleWakeup; TTS on problems (voice-mode gated); routes to managers. Never re-invoked from a wakeup.
allowed-tools:
  - ListAgents
  - SendMessage
  - Monitor
  - AskUserQuestion
  - ScheduleWakeup
  - mcp__supervisor__spawn_agent
  - mcp__supervisor__list_agents
  - mcp__supervisor__agent_status
  - mcp__supervisor__answer_permission
  - mcp__tts__say
  - Bash(python3:*)
  - Bash(date:*)
  - Bash(vault-cli:*)
  - Bash(ls:*)
  - Bash(cat:*)
  - Bash(mkdir:*)
  - Bash(echo:*)
  - Bash(grep:*)
  - Bash(pgrep:*)
  - Bash(comm:*)
  - Bash(sort:*)
  - Bash(kubectl*:*)
  - Bash(gh:*)
  - Bash(git log:*)
  - Bash(wezterm cli list:*)
  - Task
  - Read
  - Write
  - Edit
argument-hint: "[--interval <N>m] (interval defaults to 15m; the round repeats by default)"
---
⚠️ **A voiced question is also a board card** — any `mcp__tts__say` containing `?` is paired with an `attention-ask.py post` within 60 s. Rule and detector: [`docs/voice-asks.md`](../docs/voice-asks.md).

Answer one question: **does anything in the fleet need attention right now?**

Not `/supervisor:worker-drive` (session-scoped) and not `/fleet-status` (stateless). This is the **arm**, invoked once. The stateful fleet round remembers the last sweep, diffs against it, and acts only on evidence. It has side effects — a message consumes a peer's turn — so it never runs tighter than its 15-minute floor (§ Interval) and is never invoked back-to-back by a polling loop. The arm re-arms itself; every wakeup runs `${CLAUDE_PLUGIN_ROOT}/commands/fleet-drive.md`, the round.

The hard invariants and gates live in `${CLAUDE_PLUGIN_ROOT}/commands/steps/rules.md` — their single normative home. This file and the round do not restate them.

⚠️ This file's frontmatter grants `mcp__supervisor__spawn_agent`; the mode rule that governs every spawn — the `role`-forced mapping, the `mode:` field and both headless constraints — has its single home in `${CLAUDE_PLUGIN_ROOT}/docs/fleet-surface.md` § Spawn a worker item 6. Read it there; never restate it here.

## Interval

`--interval <N>m` sets the cadence — default **15 min**, floor **15 min**; any other argument is ignored. A below-floor value is **clamped up and announced** (`⚠️ --interval 5m is below the 15m floor — clamped to 15m`), never rejected, because a loop that refuses its own interval stops silently. For one look without a loop, run `/fleet-status` (read-only); `/fleet-drive` is the round by hand. The round repeats; there is no one-sweep flag — a single round still dispatches the drive leg, sends and writes back, so it was never a read-only look.

**The observed period is the authority; the declared interval is only a fallback.** `manager-liveness.py` builds the `STALE` limit from the subject's own head-to-arm gaps plus `SLACK`. For the **fleet subject** the period is the **larger of its 12-arm window's maximum and a persisted high-water mark** (`.hwm`, beside the `.arms`), capped at **2 × the median** — because an arm gap is start-to-start, a round's own duration sets a floor on that gap, and the `p90` discards exactly that tail: a healthy long round then reads `STALE`. The mark is monotonic and does **not** decay: `.arms` keeps only 12 rows, so a ring-recomputed maximum forgets a long gap within ~10 arms and the limit drops back to the ordinary cadence. Measured 2026-11-18: one round ran **1355 s** start-to-start against a then-live **1157 s** limit (`p90` 977 + `SLACK` 180), so the false `STALE` reproduced; the fleet limit moved to 1535 s, and the mark keeps it there once that gap ages out. **Every other branch keeps the `p90`** — a topic or goal manager's limit is unchanged by this. The declared `--interval` value is used only until three gaps exist (the first four rounds after an arm), and while a manager that has just lengthened its interval is floored at the new declared value so its old short gaps cannot put the limit below it. Do not raise the declared number to match — the overrun's cause is unverified, so raising it would move the target the measurement chases.

## Arm procedure

1. **Arm `ScheduleWakeup` FIRST — before the read half, not after it.** It is one-shot per call, so a long round (a drive leg, an escalation, a gate relay) that re-arms at its end is exactly the round that never reaches the re-arm and stops silently. Arm at the **clamped** interval with the prompt `/supervisor:fleet-drive --interval <N>m` — **name the ROUND, never the arm** — and `noop: false` (the round has not run yet, so `noop` cannot be honest at the head). A second `ScheduleWakeup` supersedes the first rather than stacking.
   ⚠️ **The fleet registration is written by the arm itself, so no arm site can leave it out.** `manager-liveness.py --arm --branch fleet` writes `~/.claude/state/worker-manager/<session-id>.json` beside the cadence it records, so the state `commands/steps/re-arm.md` forbids — registered-nowhere-but-armed — is unreachable from **either** arm site. `${CLAUDE_PLUGIN_ROOT}/commands/steps/re-arm.md` still runs `fleet-register.py` first, and that call is not redundant: it is the one that fails **loudly** (`REFUSED\t<reason>`) and skips the arm, where the arm's own write is deliberately **non-fatal** so a registration failure never destroys the liveness record the period is measured from.
   ⚠️ **This arm is also the fleet tier's loop-start, so it clears a stand-down — the only place that may.** Run `manager-liveness.py --arm --resume --subject "Fleet Manager" --branch fleet --interval "<clamped-seconds>"` here, once: a plain `--arm` never clears `fleet--fleet-manager.stopped`, so without it a `/supervisor:stop`ped fleet manager stays `STOPPED` for ever — `fleet-keeper.py` leaves it alone and `answer-path-check.py` refuses every spawn. The round's re-arm step stays plain. ⚠️ **This arm registers too** — it is the same `--arm`, so a loop armed and then interrupted before its first round still has an answer path. `--vault` defaults to the cwd, which is the vault the fleet session runs in.
2. **Then run the round** — read `${CLAUDE_PLUGIN_ROOT}/commands/fleet-drive.md` and follow its router table. Every step file it names is under `${CLAUDE_PLUGIN_ROOT}/commands/steps/`.

## Router

The router table has one home: `${CLAUDE_PLUGIN_ROOT}/commands/fleet-drive.md` § Router. The arm carries no copy of it — read the table there and follow it.

## Rationale and runbook

Why each rule exists — the incidents, measurements and superseded readings — lives in the Fleet Manager Session runbook (per-vault) § Fleet-Manager Command — Rationale and Measured History. Read it before changing a rule; the command bodies carry only what a round executes.
