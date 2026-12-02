---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Flagged drive — the blocked rows

When: every tick — after the flagged batch card

One card per round naming every open blocker that gates a flagged row the census reports as
`blocked`, each with the one action it needs. The card is an ask: on an **unanswered** card this
step writes nothing and opens nothing. Only once the operator has **answered** it does the step
approve the `approve` rows the answer confirms and hand every confirmed `approve` and `open` row to
the manager's round tail (`commands/steps/fleet-round-tail.md` § Open the rows the blocker card
confirmed), which opens them with `/supervisor:open`. That mirrors the goal round, which approves
and opens on an answered waiting-approval card (`commands/steps/goal-gates.md`).

⚠️ **Never clear a `blocked_by` here.** The census already drops a blocker the index reports
`completed` (`openBlockersOf`, `pkg/flagged_rows_vaultapi.go:245` in `bborbe/claude-wrapper`), so a
row reads `reason: blocked` only while a blocker is genuinely open. A step that also wrote the field
would be a second reader of the same predicate, and it would race `vault-cli` and git-ai-sync. An
`aborted` blocker is therefore shown as `drop blocker` — a suggestion the operator acts on.

⚠️ **The census decides which rows are blocked; the pages only decide the action.** `GET
/api/1.0/openable` (`pkg/openable.go`) runs the flagged tick's own decision, so the population cannot
drift from the classifier. The census carries no `status` or `approved_at` and lists flagged rows
only, so `scripts/flagged-blockers.py` reads each blocker's page through vault-api, and the wrapper's
liveness endpoint for its recorded session, to choose the action and to follow the blocker's own
`blocked_by` to the end of its chain. That is not a second reader of the blocked predicate: nothing
here re-decides whether a flagged row is blocked.

⚠️ **A `blocked` row is the only population.** Every other hold — `not-absent`, `deferred`,
`progress-stalled`, `parked-until`, `foreign-vault`, `awaiting-approval` — is already named by its
own reason and its own `waiting_on`. The approval of a **flagged** row awaiting approval belongs to
`flagged-batch-card.md`: when such a row is a blocker it is listed here as `approval card`, pointing
there, and this step never approves it. This step approves only **unflagged** blockers, so the two
steps' approve sets stay disjoint.

⚠️ **A blocker somebody is already working is not escalated.** A blocker with a live session — by
the census (`reason: not-absent`) or by the liveness endpoint for its recorded session — is dropped
from the card.

## The actions

One per listed blocker, chosen by `scripts/flagged-blockers.py` (`action_for`):

| Action | When | Acted on after an answer |
|---|---|---|
| `approve` | an unflagged task at `phase: todo` with no `approved_at` | approved (`vault-cli task approve --by operator`), then opened by the tail |
| `open` | an approved task with no live session, not `progress-stalled` | opened by the tail |
| `approval card` | a flagged task awaiting approval | never — `flagged-batch-card.md` owns it |
| `stalled` | a flagged blocker whose census reason is `progress-stalled` | never — the wrapper's stall card owns it |
| `drop blocker` | an `aborted` task | never — the operator removes the edge |
| `decide` | a task at `hold`, `backlog` or `next` | never — scheduling is the operator's |
| `goal` | a goal page | never — its own manager drives it |
| `check` | a name vault-api cannot resolve open, or an approved row still at `todo` | never — read it by hand |

A blocker that is itself blocked is replaced by the end of its chain; a cycle is named on the card
with no action.

## Steps

`$P` is `${CLAUDE_PLUGIN_ROOT}/scripts`. ⚠️ **Run steps 0–4 as ONE Bash invocation** — they share
`$P`, `$STATE_DIR`, `$KEY` and `$STEM`, and shell variables do not survive between separate calls.
Each `exit 0` below ends that invocation, i.e. this step, never the round.

0. **Act on every answered card — before anything else.**

   ```bash
   STATE_DIR="${XDG_STATE_HOME:-$HOME/.claude/state}/flagged-drive"
   mkdir -p "$STATE_DIR"
   python3 "$P/flagged-blockers.py" act --state-dir "$STATE_DIR" --attention-ask "$P/attention-ask.py"
   ```

   Every card this step posted is stored as `<stem>.item` beside the plan it was posted from
   (`<stem>.plan.json`). `act` polls each one without a `<stem>.acted`, and matches an answer
   against **that card's own plan** — so a card answered after its blocker set changed still acts,
   and its row numbers are the ones the operator saw. It runs first because it needs neither the
   census nor this round's classify: a census blip or an emptied blocker set must not hold an
   answer back.

   - `ANSWERED:` → `interpret` the answer (`poll` prints it as `<kind>: <value>`, e.g. `text: y`,
     possibly on several lines). **Confirmed** rows: each `approve` row is approved with
     `vault-cli task approve --by operator` (no `--assignee`: vault-cli then keeps the task's
     current assignee) and, only if that succeeded, appended to `to-open.txt`; each `open` row is
     appended. **Declined** (`skip`, or a negation such as `no`/`not` outside the rows' own names)
     → nothing written. Both write `<stem>.acted`, so the card acts once. **Unmatched** (nothing
     recognised, e.g. `yes please`) → the stored card is removed, so step 4 asks again.
   - `DECLINED:` / `HIDDEN` → `<stem>.acted`; the set is not re-asked, and nothing is written.
   - `FAILED: no such item` → `<stem>.acted` (`gone`); the card is no longer polled.
   - An open card, `NOT_OPERATOR_ANSWERED:` and an unreadable poll write nothing.

   ⚠️ **Only `approve` and `open` rows are ever written.** An `approval card`, `stalled`,
   `drop blocker`, `decide`, `goal` or `check` row is never approved or handed back, whatever the
   answer says. This step never opens: the delegate holds no open path, and `/supervisor:open` is
   manager-tier — the round tail opens `to-open.txt`.

1. **Read the census.**

   ```bash
   WRAPPER="${SUPERVISOR_WRAPPER_URL:-http://127.0.0.1:18090}"
   curl -fsS --max-time 60 --retry 1 "$WRAPPER/api/1.0/openable" -o /tmp/flagged-openable.json \
     || { echo "flagged drive: census unreadable"; exit 0; }
   ```

   ⚠️ **An unreadable census posts nothing** — a card built from it names blockers nobody checked.
   ⚠️ **`--max-time 60`:** the census answers in 3–9 s on a loaded machine (measured 2026-12-02);
   without a bound a hung read stalls the round.

2. **Classify the blockers.**

   ```bash
   rm -f /tmp/flagged-plan.json
   python3 "$P/flagged-blockers.py" classify --census /tmp/flagged-openable.json --out /tmp/flagged-plan.json \
     || { echo "flagged drive: classify failed — no card"; exit 0; }
   ```

   ⚠️ **Remove the old plan first and stop on a non-zero exit.** `classify` writes no plan when a
   read fails, so a plan left by an earlier round would otherwise be keyed and posted as this one's.

   It prints the round's own line — `flagged drive: R blocked row(s), U unclaimed blocker(s), E
   end-of-chain blocker(s), C cycle(s)` — where `U` counts the census's direct blockers nobody runs
   and `E` the distinct blockers the card lists after following chains. If `E` and `C` are both
   `0`, stop here. No card.

3. **Dedup by the set, not the row.** The key hashes every listed blocker with its action, so an
   unchanged set re-posts nothing, and a blocker that appears, leaves or changes action changes the
   key exactly once.

   ```bash
   python3 "$P/flagged-blockers.py" card --plan /tmp/flagged-plan.json --part set > /tmp/flagged-blocked-set.txt
   KEY="flagged-blocked-batch:$(shasum -a 256 /tmp/flagged-blocked-set.txt | cut -c1-16)"
   STEM="$STATE_DIR/$(printf '%s' "$KEY" | shasum -a 256 | cut -c1-16)"
   if [ -f "$STEM.acted" ]; then
     printf 'flagged drive: set already decided (%s) — no card\n' "$(cut -c1-8 "$STEM.item")"
     exit 0
   fi
   ```

   ⚠️ **Suppression is open-scoped** (`attention-card-lookup.py:6-8`): the key suppresses a second
   card only while the card is open. Once it is answered, declined or hidden, `<stem>.acted` is what
   stops the same set being asked again.

4. **Post ONE card naming every blocker and its action.**

   ```bash
   TASK_ARGS=()
   while IFS= read -r line; do
     TASK_ARGS+=(--task "$line")
   done < <(python3 "$P/flagged-blockers.py" card --plan /tmp/flagged-plan.json --part tasks)

   OUT=$(python3 "$P/attention-ask.py" post-batch \
     --producer-kind manager \
     --dedup-key "$KEY" \
     --intro "$(python3 "$P/flagged-blockers.py" card --plan /tmp/flagged-plan.json --part intro)" \
     "${TASK_ARGS[@]}" \
     --context "Flagged rows gated by a blocker nobody is working. Answering approves and opens only the approve and open rows you confirm; the fleet never clears a blocked_by." \
     --risk routine)
   printf '%s\n' "$OUT"
   ID=$(printf '%s\n' "$OUT" | sed -n 's/^ITEM_ID: //p')
   if [ -n "$ID" ]; then
     printf '%s\n' "$ID" > "$STEM.item"
     cp /tmp/flagged-plan.json "$STEM.plan.json"
   fi
   printf 'flagged drive: card %s…\n' "$(printf '%s' "${ID:-$(cat "$STEM.item" 2>/dev/null)}" | cut -c1-8)"
   ```

   ⚠️ **Record the item id and the plan together.** Step 0 matches the answer's numbers against the
   plan the card was posted from; a plan rewritten by a later round would renumber the rows under the
   operator's answer. A suppressed post prints no new id, so the stored pair stays the open card's.

   ⚠️ **`--intro`, never the default body.** `post-batch`'s default sentence says every row is
   unapproved at `phase: todo`, which is false here; the goal round's waiting-approval card keeps it.
   ⚠️ **One `--task` per line — `action="append"`.** Each line starts with the blocker's name
   verbatim, so the operator can find it and `confirm` can match it.
   ⚠️ **`--producer-kind manager`, and no `--liveness-ref` override** — the card is the fleet's own
   ask, not a relay of a worker's question.
