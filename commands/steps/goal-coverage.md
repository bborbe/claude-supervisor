---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Coverage

When: every tick, before the drive leg

Rationale and incident history: the Manager Session runbook § Command rationale — maintained.

- ⚠️ **Ask the gate first — it decides how many dispatches this tick warrants, and on a no-change tick the answer is none.** Run it before any dispatch:

```
claude-wrapper manager-coverage-gate \
  --tracked "<the tracked-set path step 2 wrote>" \
  --delta "<the sweep's own delta, as the sweep reader rendered it>" \
  --changed "<the names the sweep reports as moved, comma-separated>" \
  --subject "<absolute path to the subject page>"
```

  - **Exit 0, nothing on stdout → dispatch no coverage agent and skip the coverage-map dispatch below.** The sweep already answered the question this map exists to answer; re-deriving it buys the same answer again at subagent prices. ⚠️ **The stall digest below still runs** — it is what every tick does even on a no-change sweep, so a stalled goal's unchanged counter advances on a quiet tick.
  - **Exit 10 → one owner path per line on stdout: dispatch exactly one agent per line**, as below. That is the whole contract — the line count IS the dispatch count.
  - **Exit 2 → the gate could not read the tracked set.** Fall back to the round's own tracked set and dispatch every owner. Fail open, never fail quiet: a coverage map silently skipped on a tick that moved leaves the round reporting a stale table as current, and nothing announces the loss.
  - **Exit 3 → the gate refused an unrecognised delta.** Dispatch no coverage agent and do not fall back to the full owner set; the gate's stderr names the offending token and the accepted tokens. Report the refusal and fix the delta (pass the literal `change` on a moving tick) — a refused delta is neither a no-change tick nor a reason to dispatch every owner.
  - ⚠️ **`--changed` is comma- or newline-separated, NEVER whitespace-separated.** Task names contain spaces, so a whitespace split shreds every name, none resolves, and the gate falls open on every call — the saving gone while every fail-open assertion still passes. This suite caught exactly that on its first run.
  - ⚠️ **`--delta` takes the sweep's own rendering — pass it as it stands.** The gate accepts the whole `Delta: …` line, its leading clause, or the bare token: `no-change` / `no change` / `unchanged` / `nochange` read as NO CHANGE, `change` / `changed` as CHANGE. ⚠️ **Only the no-change rendering is decided for you.** The sweep reader renders a *change* as prose (`Delta: <what moved>`) and renders `uncomputable` in the same shape, so the gate refuses both by name at exit 3 rather than guess between them — pass the literal `change` on a moving tick. Measured 2026-10-16: passing the rendered `Delta: no change` line verbatim fell open and dispatched every owner, because the gate accepted bare tokens only — the saving gone on exactly the tick it exists for.
  - ⚠️ **The delta is the sweep's, passed in — never recomputed here.** `agents/goal-sweep-reader.md` step 1 item 3 already computes it against the prior snapshot, and this step is not a second classifier (see the read-only clause below).
  - Measured 2026-10-16 on the Recurring Operator Gates manager, session `beac5fd0`: a tick whose sweep reported `Delta: no change` dispatched 15 coverage agents — 14 `task-manager-agent` plus 1 `goal-manager-agent` — at 17,516 output tokens and 770,459 counting cache reads. Making that tick dispatch 0 is this gate's whole job.

- **Record the stall digest every tick — even when the gate above exited 0.** The goal round's stall detector `claude-wrapper goal-stall` (`pkg/goalstall`) reads the subject page's open closure boxes and its coverage rows, records this round's outcome-measurement digest into `~/.claude/state/goal-stall/<slug>.json`, and exits **10** when the digest has been identical for N consecutive rounds (default 3) or an open criterion's probe is invalid. Run it after the coverage dispatch below has returned — or immediately, when the gate exited 0 or the sweep reported no change, so a stalled goal's unchanged counter still advances on a quiet tick:
  - **Persist the subject page's rows.** When the coverage agent returns the subject page's rows, write them verbatim to `~/.claude/state/goal-coverage/<subject-slug>.rows` (`mkdir -p ~/.claude/state/goal-coverage`) — the same rows the reconciliation line counts, one per closure box. `<subject-slug>` is the subject name lowercased with every run of characters outside `[a-z0-9]` replaced by `-` and leading/trailing `-` trimmed (the same `goalstall.Slug` the subcommand uses — `My Goal!` → `my-goal`; a name with no ASCII alphanumerics hashes instead).
  - **Record a probe-invalid criterion before the call.** When an open criterion's probe cannot run — the command named in its proof exits non-zero or names a missing target — rewrite that row's evidence cell in the persisted rows file to `probe-invalid(<the probe's own error>)`. ⚠️ **A valid probe that returns a failing reading is NOT probe-invalid** — it stays `measured` / `asserted` / `none`, and only the N-round path applies.
  - **Call it:**
    ```bash
    claude-wrapper goal-stall \
      --goal-file "<absolute path to the subject page>" \
      --coverage "$HOME/.claude/state/goal-coverage/<subject-slug>.rows"
    ```
    It prints one line: `trigger: <goal> — unchanged <n> round(s) (threshold <N>)`, `trigger: <goal> — probe-invalid <criterion>: <error>`, or `no-trigger: <goal> — unchanged <n> round(s) (threshold <N>)`. **Exit 10 → the trigger fired: read `commands/steps/goal-recheck.md` (router row 4e) now.** Exit 0 → nothing to recheck this tick. Exit 2 → the coverage rows do not match the page's open criteria, or no rows file exists yet — report the refusal verbatim; never fabricate a reading.

- **Map every closure box to its driving subtask and its evidence rating — dispatch the coverage mode, never re-derive it.** The round's job is to report which Success Criterion moved; a table of busy sessions answers a different question. One dispatch per owner the gate emits:

```
Task tool with:
  subagent_type: 'vault-cli:task-manager-agent'
  prompt: 'Action: coverage. TASK_PATH: <absolute path to the tracked task file>. MODE: tool.'
```

  - **The owner picks the agent, and the two kinds are never merged into one call** — each agent parses its own file's sections. A tracked task's boxes belong to `vault-cli:task-manager-agent`; the subject page's own boxes (a goal's, or a topic's) belong to `vault-cli:goal-manager-agent` with the same `Action: coverage`. A per-task map never reaches the subject page's boxes, and a subject-page map never reaches a task's.
  - ⚠️ **One dispatch per owner per round, not per box and not per criterion.** The mode already emits one row per box; a second call for the same file is the same answer bought twice, and it is the counter-risk the token guardrail in `the topic's Impact` names.

- **Each dispatch returns a row per box — quote it, do not summarise it.** The shape is `<box> | <driving subtask or none> | <evidence: measured(<source>) | asserted | none> | <proposal>`, closed by the agent's own reconciliation line:

```
Coverage: {boxes} boxes · driving: {driven} driven · {undriven} none · evidence: {measured} measured · {asserted} asserted · {unrated} none
```

  - ⚠️ **The row format and the evidence rating rule have ONE home — the agent** (`agents/task-manager-agent.md` § coverage in the vault-cli plugin). This file routes the call and says what the round does with the result; it never restates the rating rule, because a second copy drifts the moment the agent's changes.
  - ⚠️ **Carry the reconciliation line verbatim, including its two partitions.** `driven + undriven = boxes` and `measured + asserted + unrated = boxes` are two cuts of one set, and the two `none` counters are different quantities — a line that does not reconcile is an incomplete run, not a shorter report.

- **A `none` driving cell is this round's *unfinishable by construction* signal — surface it, never decide it.** The round carries the box, its proposal (`create` / `re-scope` / `split` / `diagnosis-task`) and the quoted evidence into the round's decisions. ⚠️ **A box with no driving subtask cannot be closed by keeping a worker busy on it**, which is the exact failure this step exists to make visible: the old round could report every session progressing while no criterion moved. Deciding the proposal is the operator's or the drive leg's, not this step's.

- **A `none` driving cell for a manager-measurable box is legitimate, not a gap.** When the box's proof is one read-only command or vault read the manager runs itself (a count, a measurement, "All Success Criteria checked", "Goal page synced"), the round carries that row in its own table as `manager-ticks` — the manager's own read-and-tick, decided and ticked in row 4d (`commands/steps/goal-plan-undriven.md`) — instead of surfacing it as a gap. ⚠️ **The coverage agent's row format is the agent's and stays unchanged**; the `manager-ticks` annotation is the round's own rendering, and the reconciliation line is unchanged (`driven + undriven = boxes`). A box that is neither driven nor manager-measurable keeps today's gap treatment.

- **A box rated `asserted` is the met-looking box, and it is the reason the column exists.** `asserted` means a ticked box or a prose claim with no quoted result behind it — it looks done and proves nothing. ⚠️ **Never round it up to `measured` by reading the box's own wording**: the rating rule requires a source *outside the row*, and a box whose text quotes a result does not rate itself. A `measured` rating carrying no named source is a defect in the return, not a pass.

- **Persist the reconciliation line so the fleet ranks managers without re-deriving it.** After this round's dispatches, `mkdir -p ~/.claude/state/goal-coverage` and write `~/.claude/state/goal-coverage/<session-id>.json` — `{"session": "<id>", "subject": "<subject name>", "boxes": n, "measured": n, "asserted": n, "none": n, "at": "<ISO8601 UTC>"}` — carrying the coverage lines verbatim. `commands/steps/output-shape.md` reads these files to rank managers by closeness to their SCs; a manager with no file renders `unranked`, never last by default.

- ⚠️ **Read-only, and never a second classifier.** The mode reports; it never ticks, re-links, edits or reclassifies — the sweep owns the buckets and the drive leg owns the acts. Do not widen this step to act on what it finds.

- ⚠️ **This is the manager tier's only copy of the dispatch.** The worker tier dispatches the same mode in `commands/worker-drive.md` and the verify leg in `commands/goal-verify.md`; all three call the one agent implementation, so the coverage rule has a single home rather than a copy per tier. ⚠️ **The gate above belongs to THIS site alone.** It saves a dispatch that a *repeating* round would otherwise buy every tick; the worker tier dispatches once per run and the verify leg once per verify, so neither has a repetition to suppress and neither should gain a no-op gate.
