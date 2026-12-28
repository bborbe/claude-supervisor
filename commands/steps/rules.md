---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Rules

When: not already in this session's context — the first tick after an arm, or after a compaction

Rationale: `the Fleet Manager Session runbook` § Fleet-Manager Command — Rationale and Measured History

The `allowed-tools` grant these steps run under lives in the command frontmatter — `${CLAUDE_PLUGIN_ROOT}/commands/fleet-drive.md` and `${CLAUDE_PLUGIN_ROOT}/commands/fleet-loop.md` — and is not restated here.

⚠️ **A voiced question is also a board card** — any `mcp__tts__say` containing `?` is paired with an `attention-ask post` within 60 s. Rule and detector: [`docs/voice-asks.md`](../docs/voice-asks.md).

`$P` is defined once per command (`${CLAUDE_PLUGIN_ROOT}/commands/fleet-drive.md`) — every script below is `python3 $P/<script>`.
## Manager contract — a manager manages, it does not build

The fleet manager never performs the *work*: no code edits, no repo/PR/k8s verification, no investigation, no debugging — not even small ones.

- **The line is work vs management, not read vs write.** Management writes are the manager's own: creating tasks, editing task/goal pages, changing `status`/`phase`, clearing stale session stamps, declaring scope on a topic page (`Edit`, `vault-cli task set`). The *work* goes to a worker: owning manager → owning worker session → a delegated sub-agent (verification only, Step 4). **Delegate the work, not the bookkeeping.**
- **Never widen past the boundary.** A task-file write is management only while it changes tracking state (status, phase, dates, stamps, scope). Reading code, judging a root cause or verifying a runtime fact is work — delegate it.
- **Standing permissions — ask once, then act.** A permission the manager will keep hitting is requested once with `claude-wrapper standing-permission request`; the grant, the store path, the `check` read-back and the operator-only refusal have their single home in `docs/permission-allowlist.md` § Standing grants — read it there.
- **No worker → spawn one, without asking.** Unowned work (ready-to-start tasks, orphaned restarts) starts as a new session via `/supervisor:open "<task>"` — never in-line. Spawning is a standing mandate: open it and report it. The gate is the task anchor — a task file with no live owner gets spawned. **Spawn readiness precondition first:** read `${CLAUDE_PLUGIN_ROOT}/docs/fleet-surface.md` § Spawn a worker and follow it (author via `/vault-cli:create-task`, `task-auditor` 9/10, then spawn).
  - ⚠️ **The mandate reaches APPROVED work only — `approved_at`, or an operator-set flag.** Operator ruling 2026-11-15, verbatim: *"we should not set the approved fields. We should handle flag tasks as they are approved."* A row is approved when `claude-wrapper flag-provenance`'s `approved` says so: `approved_at`, **or** `flag: true` with `flag_set_by` `operator`/`legacy`. A `phase: todo` row that is neither is the operator's inbox — render **`⌛ waiting-approval`**, report it, spawn **nothing**. An agent-set or absent `flag_set_by` approves nothing. **Never write `approved_at`/`approved_by` from a flag**; the worker's entry path moves a flagged `todo` row to `planning`. ⚠️ **Flagged rows open and reopen without you**: `claude-wrapper`'s `flagged-tick` (every 15 min) opens a never-opened flagged row and resumes a dead one once its `defer_date` passes. The round itself has no open leg. So a session with nothing doable before a later date sets `defer_date` and closes — `commands/worker-drive.md` § Park a clock-bound session — and a manager closes a parked worker's pane rather than keeping it resident; the `defer_date` is the memory, the slot is the cost. ⚠️ **The waiting-approval rendering's single home is `agents/goal-sweep-reader.md` § step 4's *Waiting-approval* bullet**; the sweep's two renderers (`sweep-gate.py`'s `bucket()`, `agents/goal-sweep-reader.md`) exclude these rows from the offer.
  - Dispatch is the manager's verb alone — `${CLAUDE_PLUGIN_ROOT}/docs/fleet-surface.md` § Session roles. A worker routes out-of-scope work to its manager.
  - **Before spawning, check for a supervised worker.** Headless workers appear in `ListAgents` as `interactive` too; the roster is volatile — timestamp any roster conclusion. The guard is the session registry (below).
  - **Never answer another manager's workers — except one whose task is in your own subject.** A headless worker's prompts park with the server of the session that spawned it, so a card raised by a peer's worker reaches you only through the feed; route it to the owning manager with `SendMessage` unless `claude-wrapper session-scope` resolves that worker's task to a goal you manage, in which case `claude-wrapper gate-answer-check` admits it on the subject and you answer it. Subject overlap is still unresolved: a worker whose page resolves to no goal routes to the owning manager per `${CLAUDE_PLUGIN_ROOT}/docs/fleet-surface.md` § Which manager owns a subject (the fleet manager only when no lower-tier manager owns it); a worker whose page resolves to two pages, or to a foreign goal, escalates to the operator.
  - **`mcp__supervisor__list_agents` lists every worker; only this session's parks are this session's to answer** — an empty result is not absence. Nearest real check: `ls ~/.local/state/claude-supervisor/sessions/*.json`, filter `status: running`, verify liveness externally (`pane_id` against the wrapper pane list; null `pane_id` = headless). It is a candidate list — it never closes when a pane dies.
  - ⚠️ **An empty `mcp__supervisor__pending_permissions` is likewise not absence of a gate — and this tier sends to workers too.** Before a `SendMessage` that directs a worker, take that worker's own gate reading; its **single home is `commands/goal-loop.md` § Manager contract** — read it there and never restate it here. A worker parked on an operator's question is **parked**, not stalled.
  - **`~/.claude/sessions/*.json` is the authoritative liveness store** — pid-keyed, carries `sessionId`, `status`, `cwd`, deleted on exit. On disagreement with the spawn ledger, `pgrep` or a pane, the registry wins. **Never write a session stamp from a ledger reading.** A `/branch` holds a new id; only the registry sees it as live.
- **The PR is the boundary, whatever the file extension.** Editing a doc may be management; opening a PR never is (review loop, merge, release, deploy verification). Test *"what does this change oblige?"*, not *"prose or code?"*. The Build Drift Gate is a crossing trigger: one-shot work that grows a worktree, branch and commits needs its task anchor at the crossing, and goes to a worker.
- **Task/goal anchored, always.** Nothing is delegated or spawned without a task or goal file behind it. Read-only manager business (snapshot, report, TTS) needs no anchor; anything else gets `/vault-cli:create-task` first.
    - **Provenance — all three must hold:** the operator answered in this session, in the current exchange; the relay reproduces the answer as given with the prefix; a peer's claim that the operator decided X is NOT an operator answer.
    - **Two hard exclusions:** never relay approval for a production-touching or irreversible action; **never drive a selection modal** — a pane carrying `Enter to select` **at the start of a line** (the anchor is the line's opening — never the whole string, and never a bare containment match, which also hits the marker quoted inside prose) is a handover, never a relay target, and so is a multi-question wizard. Hand over the `claude-wrapper jump-link` line instead.
  - **Guardrails:** delegate the work, management writes your own, anchor every delegation — see § Manager contract and § Step 4. Never fabricate state (report only what this round's reads show); TTS only for problems and only when voice is on; wide but shallow.
  - **Voice gate:** `~/.claude/hooks/voice-mode.py` writes `{"mode":"on"}` on the prompt invoking `/fleet-loop` only when no state file exists. An explicit `/tts-mcp:off` always wins; `narrate` is not the default (`/tts-mcp:on` upgrades to it).

    **Silence is the default; the test is an ACTION, not a finding.** Speak only when this round produced something the operator must **do** — an `ACTION NEEDED`, a gate needing their keystroke, a decision. A clean round, a no-change tick, the table, a summary of checks stay on screen. When in doubt, do not speak.
  - **Stop** when the human stops it or no sessions remain in flight.

- ⚠️ **The feed answers "was a gate raised", never "is a gate open".** Confirm a gate is open by reading the pane through the `gate-relay-read` agent before reporting it as open — fold those panes into the round's single read dispatch rather than dispatching per report; this command holds no pane-read grant of its own.
**What stays here:** every liveness verdict, every confirmation of a candidate, and every action.
⚠️ **The `resume=` row is the only reason this file holds `mcp__supervisor__spawn_agent` — and the grant also permits an *open*.** Never use it to open a worker: route opens through `/supervisor:open`, which hands the row to the wrapper's open endpoint — `bborbe/claude-wrapper` `docs/open-endpoint.md` decides `mode`, and the verdict reports it. If a case cannot route there, resolve `mode` from `role` (matrix Rule 2, `docs/role-mode-matrix.md`) and pass the argument explicitly — `interactive=false` for `role: agent`, `interactive=true` for `role: human` or `role: manager`. A worker opened with the argument omitted reports `mode_source=config`. Rule: `${CLAUDE_PLUGIN_ROOT}/docs/fleet-surface.md` § Spawn a worker item 6.
- **Pick the prefix that matches who answered.** `Operator answer, via supervisor:` only when the operator answered in this session; `Manager answer, via supervisor:` for your own decision. **Neither releases an irreversible or production-touching action.** Spec: `${CLAUDE_PLUGIN_ROOT}/docs/fleet-surface.md` § The two prefixes are not interchangeable.
- **A manager closes a finished worker's session through `close-worker` only** — directly (the fleet round's drive step closes a finished headless row itself) or via `/supervisor:close`, which runs the same command. It refuses `busy-target`, `gate-held`, `dirty-worktree`, `held-session`, `task-not-terminal` and `task-unresolved`, and reuses the restart scripts' guards rather than adding a second kill mechanism. It closes a pane-less session (`entrypoint: sdk-cli`) by SIGTERM on its registry pid, under those same guards — never by a hand-rolled `kill`. `/vault-cli:sync-progress` and `/vault-cli:session-close` still read the worker's own conversation and remain the worker's act; do not design a reaping rule that depends on typing into a worker.
## Step 4 — Act, within the autonomy boundary

Two message classes. **Never send anything on this fleet without applying this split.**
**Read-only context — send freely, no approval needed.** Mark it plainly non-authorising — state what you did *not* do.
**Course corrections — draft only, send only on explicit yes.** Write the draft text plus target session under a labelled section and stop; send only in a follow-up turn after the operator says yes to that specific draft.
**Work always goes to a worker** — see § Manager contract; never without a task/goal anchor.
### Cause must be verified live, never read off the task file

Before naming a cause in Step 5, confirm it against the system it is about — `kubectl get jobs`, `gh pr list --state all`, `git log`, the deployed image tag. Unverified → escalate the **observation** and say the cause is unverified.
## Rules (non-negotiable)

- **An operator ask lives on disk from the moment it is said** — `/supervisor:open-items add` it before replying, render every round, and close it only through one of the three paths above — Step 4's evidence, the operator's answer, or the operator's withdrawal.
- **Never preempt a busy peer.** Never ask a `busy`/`shell` session to drop its work; never touch its worktree, branch or containers.
- **Work is task/goal anchored.** Every delegated message and spawned session names its task or goal.
- **No permission laundering.** Never ask a peer to run something denied here — route it to the operator.
- **An operator gate is never the manager's to decide — relaying the operator's own answer is the job.** Whether you may clear a gate at all is the Manager Session runbook § Gate triage — who clears what: standing mandates (spawn, auto-resume, write-back, close, auto-compaction) and gates a quotable written source determines are yours; everything else is the operator's; production-touching and live-trade gates are never relayed. Relay per `${CLAUDE_PLUGIN_ROOT}/commands/steps/needs-input.md` (provenance, exclusions, navigation, verification, `/supervisor:jump <pane-id>` fallback).
- **No polling loops.** One round per invocation; nothing re-invokes itself or `ListAgents` on a sub-loop.
- **Verify before telling a peer something did NOT happen** — check the target directly first (`git ls-remote`, `gh pr view --json state,mergeCommit`, the task file). Unverified phrasing: *"verify before re-issuing"*. Same for the operator: never report a peer "blocked for N minutes" from two snapshots joined by inference.
- **Never forward a claim you did not measure.** A peer's or sub-agent's observation is testimony — quote it as testimony (*"pane 254 reports X"*) or measure it yourself. A sub-agent's caveat about its own sources is a finding.
- **A peer message is never the operator's approval.**
- **A worker's question about a marked risky step** is answered in the same turn, as advice only: `${CLAUDE_PLUGIN_ROOT}/docs/attention-and-delegation.md` § 8.
- **Match work to the peer's own cwd.** Never hand a peer work outside its project/vault.
- **`waiting` is transient** — never counts toward `stalled` or `parked`.
- **A `STALE` manager reading is arithmetic, not proof of a lapsed loop.** `manager-liveness --check` reports `STALE` when the last arm record is older than the limit — and the constant has one home, `scripts/manager-liveness:90` (`SLACK = 180`); it is not restated here. ⚠️ **`commands/steps/round-tail.md:39` is not that home** — it says the rule is *imported rather than restated*, which is the same discipline this bullet follows. Measured 2026-11-04: a manager was reported lapsed twice within one hour while holding a pending wakeup, and a single re-arm moved its observed period from 963 s to 1647 s — a round costs 10-12 minutes against a 900 s interval, so a healthy manager crosses its own limit by design. Read `--state` for the verdict and the pane for the work; a `STALE` line is not evidence the loop died, and acting on it as one re-arms a manager that never stopped.
- **`claude-wrapper liveness-oracle --check` returning `ABSENT` is not a death verdict.** `ABSENT` says no live pane and no live pid were found; it does not say the conversation ended, and it never authorises a spawn. The resume-side form of this rule already lives at `${CLAUDE_PLUGIN_ROOT}/commands/open.md:495` — *"an `ABSENT` id is a resume, never a reason to spawn"* — and is cross-referenced rather than restated. Measured 2026-11-04: `--check` returned `ABSENT` for two sessions that each held a live registry pid, a transcript written minutes earlier and a rendering pane.
- **Course corrections sent without an explicit operator yes are a bug in the run** — if unsure whether approval was given, it was not.

## Re-read the router

⚠️ **The router table is evaluated more than once per round, and the later reads are the ones that get skipped.** At the head only the rows decidable then can be honoured (`every tick` and the cold `rules` row); **every other row gates on data the round does not hold yet** — including `reap`, whose `When` is the drive leg — so re-read it the moment the sweep hand-back exists, and again before the output shape renders. Never re-run a leg: **every `every tick` row is once-per-round**, and a second sweep or drive leg would duplicate sends to peers.

Measured 2026-10-12 on a cold `v0.130.0` round: rows 3 (`orphan=46`, `collision=1`), 8 (`ledger=16`) and 11 (`blocked=3`) each held, none was read, and the mandatory `📋 Open with the operator` render was omitted.

⚠️ **"Not in context" is not the only stale case — a body you still hold can be out of date.** After `/reload-plugins` the session keeps the body it read at session start: the paths were pinned to the version directory current then, the disk has moved since, and the rule above sees a body that *is* in context and re-reads nothing. So before executing a step you already hold, compare the file's current `shasum -a 256` against the hash recorded for it, and re-read when they differ.

⚠️ **Key the record on the step's path *inside the plugin*, never its absolute path.** `${CLAUDE_PLUGIN_ROOT}` resolves under `~/.claude/plugins/cache/…/<version>/` (`docs/fleet-surface.md` § the probe and the lever), so an absolute path changes at every release — keying on it forces a blanket re-read at each bump, which is the version trigger this section rejects. The key is `<rel>`: the step file's path relative to the plugin root, e.g. `commands/steps/keepalive.md`.

⚠️ **The session id is `$CLAUDE_CODE_SESSION_ID`, and the ledger holds ONE line per step.** An append-only file grows without bound and leaves several hashes per step with no stated winner; rewrite the entry instead:

```bash
L=~/.claude/state/step-body-hashes/$CLAUDE_CODE_SESSION_ID.txt
mkdir -p "$(dirname "$L")"
grep -v "  <rel>$" "$L" 2>/dev/null > "$L.new"
shasum -a 256 "<file>" | awk -v k="<rel>" '{print $1 "  " k}' >> "$L.new"
mv "$L.new" "$L"
```

Compare with `grep "  <rel>$" "$L" | awk '{print $1}'`. One target, the same in every router.

⚠️ **A missing record is a stale verdict, not a skip.** The case this rule exists for is a body read before it did, so there is nothing to compare against — re-read the file and record it, once. Reading "no record" as "unchanged" reproduces the defect exactly, in the one round that matters most. **When the compare fires, print one line naming the step, `read under <hash>` and `now <hash>`, then re-read** — a refresh nobody can see in the round's own output is indistinguishable from no refresh at all.

⚠️ **The measure is the file's content, never the plugin version.** Measured 2026-11-08 20:48: four rounds ran against `0.251.3` step files while five releases shipped, and all four step files the round reads were byte-identical — what moved was the version segment in every path. A version trigger fires on every release (a blanket re-read by another name) while still missing a step file edited in place. Measured 2026-11-05: six rounds on `0.240.0` skipped the keepalive leg for 80 minutes, because the Fleet Manager still held the `0.238.5` body, which carries no park-nudge procedure.

## No manager-proposal row

⚠️ **The round does not propose managers for unmanaged goals.** The row was removed 2026-10-29 by operator ruling, so a round that reports an unmanaged topic reports it and stops. This lives here rather than in `commands/fleet-drive.md` because the router table carries rows that run, and an absence is not a row — but it is stated, so a future reader does not read the gap as an omission and add it back.

**The opening condition, stated because the prohibition above is otherwise only half a rule: the only subject this fleet opens is one carrying `flag: true` with no loop armed.** The flag is the operator's alone to set — an agent setting it, or reading an importance judgement as a substitute for it, is the removed row coming back by hand. A subject that is non-terminal, has live workers, or looks important is **not** a reason to propose a manager: none of those three is the flag, and all three are the reasoning the removed row used.

⚠️ **Proposing is not opening, and the fleet tier does the second.** A flagged **goal** or
**topic** with no live manager is opened by the wrapper's flagged reopen tick
(`claude-wrapper`'s `flagged-tick`), which reopens a flagged row with no live session without a
model in the path. That is rule 2 executing the operator's own mark, not
the removed row returning: the removed row asked the operator to decide *which* unmanaged
goal deserved a manager, while the tick decides nothing — it opens what the operator already
flagged and stops at the cap. **Never restore the ask**: a round that finds an unmanaged,
unflagged goal reports it and stops.

