---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Drive — the topic round's act leg

When: every tick, after the sweep — gated on the frozen-tree predicate

⚠️ **Read a task or goal page's state in-process — never an inline `awk`/`grep`/`sed` pipeline over the page.** A page's frontmatter fields, section headings, checkbox counts and a named section body are on `vault-cli task show <name>` / `vault-cli task get <name> <key>` / `vault-cli goal show <name>`; a raw page read is the `Read` tool. The ad-hoc shell pipeline is the topic round's largest inline cost (`inline/awk`+`inline/grep`+`inline/sed` = 37.5% of Bash, measured over 8 rounds of a topic-drive manager, `2026-12-08`). The drive commands keep `Bash(awk:*)` for the resolve step's own frontmatter read; a page's state is still read with `vault-cli task show` / `Read`. File mtimes are the one exception — one batched `stat`/`vault-cli task list --json` call, never a per-file loop.

Rationale and incident history: the Manager Session runbook § Command rationale — maintained.

⚠️ **Before dispatching, read the round's head verdict — a `FROZEN` topic tick skips the act leg. Never run `--predicate` here.** The sweep step (row 3) has already `--save`d the state a change tick produced, so a fresh `--predicate` at row 5 answers `FROZEN` for the state this round just saved and would skip the drive on every change tick. The round's gate is the verdict the sweep step (row 3) took before delegating: on a `FROZEN` tick it records `claude-wrapper manager-receipt --gate --topic "<subject>" --tier topic --step sweep` and saves nothing. Read that record: `claude-wrapper manager-receipt --gated --topic "<subject>"` lists the steps the frozen-tree predicate suppressed this round, one per line. **`sweep` in the list → the sweep step itself read `FROZEN` and saved nothing this tick → the tick is `FROZEN`:** record `claude-wrapper manager-receipt --gate --topic "<subject>" --tier topic --step drive` and **dispatch nothing** this tick: no `supervisor:topic-drive-act`, no nested goal sweep. **No `sweep` in the list → the sweep step ran this tick (it delegated and saved, or the round is by hand) → the tick is `NOT-FROZEN`:** dispatch the act leg as written. **Any other exit, unreadable output, or the `--gated` verb missing** (an older wrapper) — **dispatch anyway** and say so in the report; a missing read is never permission to skip the act leg. ⚠️ **The head verdict must come from a wrapper whose predicate carries the two retry inputs.** Run `claude-wrapper manager-predispatch --retry-inputs` first: exit 0 (it prints `retry-inputs: crash-loop-auto-resume,reap-notice-open`) means the predicate reads a tree with either the 30-minute crash-loop auto-resume or the repeated reap notice for a finished worker whose closer is still OPEN as `NOT-FROZEN`; any other exit means an older binary — **dispatch anyway** and say so in the report, because a `FROZEN` verdict from a predicate without the retry inputs could silence a due retry. ⚠️ **Never gate on a goal subject here** — the topic-level verdict answers for the whole topic's tracked set; the per-goal gate lives in `agents/topic-drive-act.md`. ⚠️ **A gated tick records the gate on the TOPIC receipt** (`--tier topic --step drive`), which the tail check honours for this round only; the round is still complete.

- Act:
  - **dispatch the act leg** — `Task(subagent_type: "supervisor:topic-drive-act", prompt: <topic name + the declared goal names the sweep read + the vault root + this tick's timestamp + this sweep's `ListAgents` roster verbatim + the park threshold (`2 ×` the clamped interval seconds) + the vault's tasks directory>)`. The plugin prefix is required. `agents/topic-drive-act.md` runs the **goal round's sweep → drive for each declared goal**: it dispatches `supervisor:goal-sweep-reader` (producing the tracked-set path and the bucket classification), saves the payload, then dispatches `supervisor:goal-drive` with them **and the `tier: topic` hand-down its gate needs** — `agents/goal-drive.md` § process states why. ⚠️ **The sweep is not optional** — a drive leg dispatched without a tracked-set path and classification has no population and drives nothing (the round-6 finding).
  - ⚠️ **The agent holds no spawn tool**: its `To resume` / `To open` lines are **yours to execute**, through `/supervisor:open`, never a second dispatch.
  - ⚠️ **Never perform the act inline** — reaping, nudging, messaging or resuming a worker from this round is the double-writer failure `agents/goal-drive.md` exists to prevent.
  - **record the act artifact on the TOPIC receipt** — write the agent's aggregate report to `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<topic-slug>.drive`, then:

    ```bash
    claude-wrapper manager-receipt \
      --record --topic "<topic>" --tier topic --step drive --path ${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<topic-slug>.drive
    ```

    ⚠️ **`--tier topic` is required** — the topic tail grades `TOPIC_STEPS`, which now carries `drive`; a goal-tier record would leave the topic round reporting `skipped: drive` while it drove. ⚠️ **The file must carry the leg's own headers** (`To open` / `To resume` / `Not resumed` / `Escalated` / `Nudged` / `Reaped`), not a summary; a leg that found nothing still reports. ⚠️ **No usable report → record nothing and let the tail say so**; a stub written to turn the check green is the defect.

- ⚠️ **Next: the tail (row 12), before the self-improvement row.** The drive report is the tail's input; a round that skipped this dispatch renders a complete-looking table while driving nothing.
