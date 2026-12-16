---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Sweep — the topic's goal rows

When: every tick

⚠️ **Read a task or goal page's state in-process — never an inline `awk`/`grep`/`sed` pipeline over the page.** A page's frontmatter fields, section headings, checkbox counts and a named section body are on `vault-cli task show <name>` / `vault-cli task get <name> <key>` / `vault-cli goal show <name>`; a raw page read is the `Read` tool. The ad-hoc shell pipeline is the topic round's largest inline cost (`inline/awk`+`inline/grep`+`inline/sed` = 37.5% of Bash, measured over 8 rounds of a topic-drive manager, `2026-12-08`). The drive commands keep `Bash(awk:*)` for the resolve step's own frontmatter read; a page's state is still read with `vault-cli task show` / `Read`. File mtimes are the one exception — one batched `stat`/`vault-cli task list --json` call, never a per-file loop.

Rationale: `agents/topic-sweep-reader.md` is the plugin's canonical procedure for this half.

1. **Take the readings first — before the dispatch, never batched with it.** ⚠️ **Goal
   managers exist and are an ownership source (2026-11-28)** — whether this tier or a goal's
   own manager acts is decided per goal by `takeover-leg.py` at the act leg, not by a blanket
   probe here, so a goal page's `claude_session_id` is **not** probed in this step. Read each
   declared goal's `status`, `phase` and `# Success Criteria` tally from its page, and probe
   **the topic manager's own session** from the topic page:

   ```bash
   python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/session-liveness.py --check <the topic page's claude_session_id>
   ```

   Record `<topic> → LIVE | ABSENT | UNKNOWN` — the reader's Manager cell and classification
   both consume it. ⚠️ **`UNKNOWN` is not `ABSENT`** — an unreadable source cannot prove a
   session dead, so it stays `UNKNOWN` and the row renders `UNVERIFIED`. (A goal page's
   `claude_session_id` is its own manager's anchor, not this slot's — the takeover gate
   resolves it per goal.)

2. **Take the cadence verdicts the same way, and before the dispatch for the same reason.**

   ```bash
   claude-wrapper manager-liveness \
     --state --subject "<topic>" --branch topic --vault "<vault-root>"
   ```

   ⚠️ **`--vault` is what makes `UNARMED` mean "never armed" rather than "not found here".** Without
   it the page test runs against the process cwd, and a topic whose page lives in another vault is
   refused (exit 3) instead of read as a never-armed loop.

   Record `<topic> → OK | STALE | STOPPED | SLEEPING | UNARMED | INVALID | WRONG-BRANCH`; a non-zero
   exit (exit 3: the name resolves no page and no record) is no verdict — leave the slot unstated,
   never `UNARMED`. ⚠️ **`--branch topic` is not optional** —
   the state slug carries the tier (`topic--<base>`). ⚠️ **Goal managers exist; the takeover
   gate decides per goal which tier acts.** This slot carries the topic manager's cadence only.

   ⚠️ **Write no reading into this dispatch that you have not taken this tick.** A prompt
   written in the same message as its own input has no output to quote and fills the slot
   from the previous tick instead — and a stale value has the same shape, position and
   confidence as a fresh one, so it silently disables the check it feeds. **When a read has
   not completed, leave the slot unstated.**

⚠️ **Before delegating, evaluate the frozen-tree predicate.** `python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-predispatch.py --vault "<vault root>" --subject "<subject>" --predicate`. **Exit 0 = frozen:** all four conjuncts hold — no tracked file's mtime has moved for ≥2 cadence intervals, the tick's content has already left the machine, the stored sweep's live inputs (liveness death, stuck, hold, parked, membership) are unchanged, **and** the stored render postdates every tracked write. ⚠️ **No settle is needed:** the predicate is keyed on the action-relevant digest, so a FROZEN verdict already means the stored digest equals the live one; a stale digest is NOT-FROZEN (one sweep, self-healed by `--save`). Record `manager-receipt.py --gate --topic "<subject>" --tier topic --step sweep`, dispatch **no** reader this tick, and **still print the table**: `manager-receipt.py --render-cached --topic "<subject>" --tier topic`, which replays the cached `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<slug>.sweep` payload under a **fresh timestamped marker for this tick** — the operator's 2026-09-15 (*"I like this table every time"*) and 2026-09-20 (*"moves to a FILE, not to stdout"*) rulings are about the render, and this gate touches the leg, never the render. The cached payload's own first line is stale and must be rewritten or suppressed; a tick whose header claims a time it did not run makes a dead loop and a gated one look identical. **Exit 1 = not frozen:** delegate as written. ⚠️ **Never gate on the mtime half alone** — the second conjunct is what stops the gate hiding an unpublished `asked-of-you`. The predicate's home is `scripts/manager-predispatch.py --predicate`; this step cites it and does not restate its logic.

⚠️ **Snapshot the sweep payload before the leg rewrites it.** `python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-receipt.py --snapshot --topic "<subject>" --tier topic`. This copies `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<slug>.sweep` to `<payload>.prev`; the head's `--count` (`commands/steps/round-readings.md` step 1b) diffs the new payload against that copy. ⚠️ **The order is load-bearing: snapshot → sweep → diff.** A snapshot taken after the sweep copies the new payload onto itself and makes the denominator `0` forever, so the criterion could never fail. On a gated tick the sweep rewrites nothing, so the diff is `0` — correct, because a gated tick moved nothing.

3. **Delegate the computation to `supervisor:topic-sweep-reader`.**

   `Task(subagent_type: "supervisor:topic-sweep-reader", prompt: <topic page path + the declared goal names + vault + mode: tick + timestamp + the liveness verdicts + the cadence verdicts + today + payload path>)`

   ⚠️ **Pass the payload path — the reader is required to write the rendered table and has nowhere to put it otherwise.** Its constraint says *"Your one write is the rendered payload, at the path the caller's gate reads"*, but this step passed no path, so the write had no destination and the leg's only artifact could not exist. Name `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<slug>.sweep`, where `<slug>` is the receipt's own slug (`scripts/manager-receipt.py`), so the file sits beside the receipt it belongs to.

   ⚠️ **Read `today` at dispatch, never at round start, and guard the midnight crossing.** A round that starts before local midnight and finishes after it classifies every bare-date `defer_date` for that day as still-future (measured 2026-12-04T23:58 → 2026-12-05T00:02). Compute `today` (`date +%F`) immediately before this dispatch; after the reader returns, re-read `date +%F` and, if it differs from the value passed, re-dispatch the reader once with the fresh date before you act on its classification.

   ⚠️ **The `supervisor:` prefix is required** — a bare name resolves to a personal
   `~/.claude/agents/` copy, never the plugin agent. The agent owns the goal-row read, the
   per-goal classification and the table render; it returns one compact report.

4. **Never sweep a task here.** The goal tier's `agents/goal-sweep-reader.md` classifies a
   goal's **task set** into buckets. A task row reaching this step is a tier violation: report
   it to the topic manager that owns it, and render no row for it.

5. **Render the table** — from the agent, or with
   `claude-wrapper box-table` reading `${CLAUDE_PLUGIN_ROOT}/docs/sweep-output.md`
   for the frame. **Never hand-draw the box.** Say so in the tick when the fallback fires: a
   table rendered through it is one whose delegation failed.
   **Then run the pane-less report for this round's subject session** —
   `claude-wrapper pane-less-report --session <sid> --pane "<the pane this row resolved, empty when none>" --state-dir "$HOME/.claude/state/pane-less"` — and print its line verbatim
   when it emits one. ⚠️ **Deterministic on purpose:** the `↪️ no branch — no pane` line is
   the manager's own prose, so a pane-less manager repeats it every round with nothing
   turning it into an operator-visible condition. The script resets on a round that carries
   a pane and emits `pane-less manager <sid> — remedy: /supervisor:restart <sid>` at the
   third consecutive pane-less round.

6. **Record the sweep on the round's receipt — the leg's own payload, not a copy you wrote.**

   ```bash
   python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-receipt.py \
     --record --topic "<subject>" --step sweep --path ${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<slug>.sweep
   ```

   ⚠️ **Without this call the topic tuple cannot honestly carry `sweep`.** The topic round sweeps every tick (router row 3), so dropping the step from the tuple would let a round that skipped its sweep report complete — the very defect the receipt exists to catch. The record call is what makes keeping it honest. ⚠️ **A delegation that failed leaves no payload** — record nothing and let the tail print `skipped: sweep`; a table rendered through the `box-table.py` fallback is still the leg's output and is recorded normally.

7. **Persist the record — it is what makes the next tick free.** The topic tier renders into `${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<slug>.sweep`, which is **not** the gate's own `<slug>.table`, so `--save` must be told where the payload is:

   ```bash
   python3 ${CLAUDE_PLUGIN_ROOT:-$HOME/.claude/plugins/marketplaces/claude-supervisor}/scripts/manager-predispatch.py \
     --vault "<vault root>" --subject "<subject>" --save \
     --payload ${XDG_STATE_HOME:-$HOME/.local/state}/claude-supervisor/manager-receipts/<slug>.sweep < /dev/null
   echo "SAVE_EXIT=$?"
   ```

   ⚠️ **Never pipe this call through `tail`/`head` (no `| tail -1`) — print its full output and exit code in the round's transcript.** `SAVED digest differs` is the line a successful changed save prints and it is **not** the last line (the provenance lines follow it), so `| tail -1` drops it; the pipe also replaces the script's exit code with `tail`'s 0, so a failed save reads as a silent success. Run the block as written and keep `SAVE_EXIT=$?`: `SAVED digest differs` at exit **10** is a successful save, `SAVED no-change …` at exit **0** is a no-change tick, and any other exit (2/3) is a failed save to report.

   ⚠️ **Without this call the topic tier has no record at all**, and the frozen-tree gate cannot ever fire: `load_state` returns `{}`, the predicate's deferred diff runs against an absent list, and every tick answers NOT-FROZEN naming every future-dated row as movement. Measured 2026-12-12 on the topic "Trading Strategy Factory" — 11 rows, rounds 29–31 each ~210–350 k subagent tokens with zero acts. ⚠️ **`--save` exits 10 on a changed save and 0 on `SAVED no-change` — both are success**, so do not retry on either. ⚠️ **A failed delegation leaves no payload: skip this step**, the same rule step 6 applies to the receipt — `--save` would read nothing and exit on the empty-table refusal, which reads as a failure when the real cause is the missing render. ⚠️ **Never hand it a table on stdin and never leave its stdin open** — a non-empty stdin is refused (exit 2) and an open one is abandoned after 5 s (exit 3); run it with `< /dev/null`. ⚠️ **Order: after step 5's render, before the next tick's `--snapshot` copies the payload to `.prev`** — `recorded_at` is the payload's own mtime, so saving a payload a later snapshot has replaced records a stale render. ⚠️ **A gated tick saves nothing, and that is correct** — `recorded_at` marks the last tree *change*, not the last gate run.
