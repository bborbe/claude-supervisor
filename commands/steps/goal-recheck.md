---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Recheck

When: the `claude-wrapper goal-stall` trigger fired (exit 10), or a criterion's probe is invalid

Rationale: `How Topics, Goals and Tasks Finish` § When an item stalls — *"On a stall the manager rechecks every criterion against the intent sentence — keep (with a concrete next step), relax, drop, merge or reframe — and either closes on the approved rule or puts one question to the operator."* The trigger is the outcome measurement, never an unticked box: a goal with open `[ ]` boxes whose reading moved this round does not trigger; a goal whose reading is identical for N consecutive rounds (default 3), or whose criterion's probe is invalid, does.

## 1. Read the trigger

The trigger line came from `claude-wrapper goal-stall` (router row 4b):

- `trigger: <goal> — unchanged <n> round(s) (threshold <N>)` — the open criteria's labels, evidence ratings and quoted values were identical for N consecutive rounds.
- `trigger: <goal> — probe-invalid <criterion>: <error>` — the criterion's probe cannot run; the probe's own error is quoted.
- `no-trigger: <goal> — unchanged <n> round(s) (threshold <N>)` — **stop: no recheck line, no close, no card.**

Read the subject goal page fresh from disk (its intent sentence — the Summary / `# Impact` outcome — and every open criterion with its acceptance class: `hard invariant`, or `optimization target` with its `stopping rule`). The acceptance rule is the criterion's own as the operator approved it when the goal was written — never a rule you invent here.

## 2. Recheck every open criterion against the intent sentence

For each open criterion of the trigger's verdict (`id`, `label`, `rating`, `value`), name exactly one verdict:

| Verdict | When | What the round records |
|---|---|---|
| **KEEP** | the criterion still serves the intent and the measurement is valid | a concrete next intervention — what changes the reading next round |
| **RELAX** | the threshold is unreachable as written | the exact proposed wording |
| **DROP** | the criterion no longer serves the intent | the exact proposed wording |
| **MERGE** | the criterion restates another | the criterion it merges into and the exact proposed wording |
| **REFRAME** | the probe is invalid or the criterion measures the wrong thing | the exact proposed wording; for `probe-invalid` quote the probe's own error |

A `probe-invalid` criterion names **REFRAME** or **RELAX** — never KEEP.

## 3. Apply the acceptance rule to a fresh reading

Take a fresh reading this tick — run the criterion's proof / probe read-only and quote its command and result in the round output. Then record one of the three results the rule defines:

- **pass** — the operator-approved acceptance rule passes on the fresh reading you quote → **close the goal in this round.** First tick each open box the fresh reading satisfies through `commands/steps/goal-closure.md` § Step 0 using its `recheck reading` evidence type — `- [x] <unchanged box text> — evidence: recheck reading: <command> → <quoted result> (recheck, YYYY-MM-DD)` — and never tick a box the reading does not satisfy. Then run the verb as `commands/steps/goal-closure.md` § Step 1 does: `claude-wrapper closure-name-safe '<goal>'` first (single-quoted; exit 1 holds the close), then
  ```bash
  vault-cli goal complete "<goal>" --vault "<vault>"
  ```
  Exit 0 is the verdict — report `closure: <goal> — goal complete → closed`. Honour a `## Final measurement` block and never pass `--force` (goal-closure.md § Step 1).
- **fail** — work continues; the KEEP verdict carries the concrete next intervention.
- **unknown** — missing evidence, broken probe, ambiguous exception → the manager repairs the measurement (REFRAME / RELAX), never closes on unknown.

## 4. When the decision exceeds the manager's authority — one card

**Only the operator relaxes a threshold, changes an exclusion, waives evidence or redefines the intent.** When any criterion's verdict is RELAX, DROP, MERGE or REFRAME — a decision that needs one of those — post **exactly ONE** attention card for the round, carrying the exact proposed wording:

```bash
claude-wrapper closure-name-safe '<goal>' && \
claude-wrapper goal-stall card \
  --subject '<goal>' --criterion "<SCn|DoDn>" \
  --payload '<the exact proposed wording, verbatim>' \
  --context '<goal> recheck: <verdict> — <the stalled reading>' \
  --option "adopt the wording" --option "keep as written" \
  --recommend "adopt the wording" \
  --producer-id "$CLAUDE_CODE_SESSION_ID"
```

⚠️ **Single-quote the goal name and the payload; a literal `'` is a name you do not card.** `closure-name-safe '<goal>'` is the gate (single quotes; exit 1 holds the card) and `--subject '<goal>'` carries the same name. `closure-name-safe` rejects `$`, a backtick, `"` and `\` but **not `'`** — a literal `'` closes the single-quoting during shell parsing before the gate runs, so escape it as `'\''` (the same rule as `commands/steps/goal-closure.md` § Step 1) and treat a goal name needing that as one you do not card: report it instead. The same single-quoting applies to `--payload` and `--context`, which carry goal-page text — never double-quote them, or a `$` or backtick in a criterion would expand.

- The dedup key is `goal-recheck-<goal-slug>-<criterion>` and the subcommand owns it: it reads the attention store's open cards first — an open card with that key prints `card: <key> — open <item_id>` and posts nothing; otherwise it posts one card and prints `card: <key> — posted <item_id>`. ⚠️ **Never post with `attention-ask post` directly here** — a hand-rolled post can stack a second card while the first is unanswered.
- **At most one card per round, keyed on the first decision-needing criterion.** When several criteria need an operator decision, the one card carries them all in `--payload`, and `--criterion` is the first of them in page order (lowest `SCn`/`DoDn` id) — so the same set of open decisions computes the same dedup key every round and the next round finds the card open instead of stacking a second one. Never key the round's card on a later criterion while the first one is still open.
- ⚠️ **The manager never rewrites the criterion, threshold, exclusion, evidence requirement or intent itself.** The card carries the exact proposed wording; the operator decides and lands it.

## Reporting

One `recheck:` line per open criterion, then exactly one outcome line — the close or the card:

```
recheck: <goal> — SC1: KEEP — next: <concrete intervention> · SC2: RELAX — proposed: "<exact wording>"
closure: <goal> — goal complete → closed            → exit 0 from vault-cli goal complete
card: goal-recheck-<goal-slug>-<sc2> — posted <item_id>   → or: open <item_id>, posted nothing
```

## What this step must never do

- **Never reword** a criterion, relax a threshold, change an exclusion, waive evidence or redefine the intent — that is the operator's, through the card.
- **Never close on unknown** or on a stale reading; the fresh reading is quoted in this round's output.
- **Never tick a box to make `goal complete` pass** — the verb's exit is the verdict, and a refusal is reported verbatim.
- **Never post a second card for the same criterion while its card is open.**
- **Never run on a `no-trigger` line** — a changed reading triggers nothing and emits no recheck line.
