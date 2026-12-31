---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Flagged drive — the blocked rows

When: every tick — after the flagged batch card

⚠️ **One card per operator decision, never one card naming every blocker.** The step used to post a
single card listing all of them, 21 rows on 2026-12-04, of which only 8 were the operator's call:
a free-text reply over seven kinds of row, and a blast radius the board derived from one quoted
task title. Each row now goes to whoever owns it, and the operator gets one small card per
`approve` row with selectable options; a `decide` row is two-way and the round starts it itself.

The step reads the census, sorts every unclaimed blocker into one action, and routes it:

| Kind | Goes to | How |
|---|---|---|
| `approve` | the operator | one card each, with options — the only operator cards |
| `decide` | the round tail | set `status: in_progress`, then `to-open.txt` — the fleet tier's `start now`; two-way, no card |
| `open` | the round tail | `to-open.txt`, opened under the standing spawn mandate — no card |
| `goal`, `drop blocker` | that row's manager | one `SendMessage`; **escalated to the Fleet Manager** when no manager is live — never an operator card |
| `needs manager` | the Fleet Manager | one `SendMessage` — the row's own subjects resolve no live manager, so no approval can land and there is no operator card to post |
| `stalled`, `approval card` | already carded elsewhere | nothing — no second mention |
| `parked` | nobody — not due yet | nothing, but one `parked:` line in the render |
| `check` | the render | reported, carded only after a second unresolved round |

On an **answered** card the step approves a confirmed `approve` row (`vault-cli task approve --by
operator`) or promotes a confirmed `decide` row to `in_progress`, then hands it to the manager's
round tail (`commands/steps/fleet-round-tail.md` § Open the rows the blocker card confirmed),
which opens it with `/supervisor:open`. That mirrors the goal round, which approves and opens on
an answered waiting-approval card (`commands/steps/goal-gates.md`).

⚠️ **The `open` rows are opened without asking.** `action_for` returns `open` for a row that is
already approved with no live session, and the wrapper's flagged tick never sees it: its
eligibility query is `flag=true&status=in_progress&due=now` (`pkg/vaultapi_client.go:148` in
`bborbe/claude-wrapper`), so an unflagged blocker is invisible to it. Asking the operator to open
it was asking for work the fleet's own spawn mandate already covers.

⚠️ **Never clear a `blocked_by` here.** The census already drops a blocker the index reports
`completed` (`openBlockersOf`, `pkg/flagged_rows_vaultapi.go:245` in `bborbe/claude-wrapper`), so a
row reads `reason: blocked` only while a blocker is genuinely open. A step that also wrote the field
would be a second reader of the same predicate, and it would race `vault-cli` and git-ai-sync. An
`aborted` blocker is therefore shown as `drop blocker` — a suggestion the operator acts on.

⚠️ **The census decides which rows are blocked; the pages only decide the action.** `GET
/api/1.0/openable` (`pkg/openable.go`) runs the flagged tick's own decision, so the population cannot
drift from the classifier. The census carries no `status` or `approved_at` and lists flagged rows
only, so `claude-wrapper flagged-blockers` reads each blocker's page through vault-api, and the wrapper's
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

One per listed blocker, chosen by `claude-wrapper flagged-blockers` (`action_for`):

| Action | When | What the round does |
|---|---|---|
| `approve` | an unflagged task at `phase: todo` with no `approved_at`, whose manager subjects resolve a live manager | one operator card; on `approve and open` → approved (`vault-cli task approve --by operator`), then opened by the tail |
| `needs manager` | an unflagged task at `phase: todo` with no `approved_at`, whose manager subjects (`managed_by`, then each `goals:` entry, `(no goal)` when it has neither) **all resolve no live manager** | one `SendMessage` to the Fleet Manager; **never an operator card** — `vault-cli task approve` refuses such a row under `require_manager_on_approve`, so an `approve and open` card would spend the answer on nothing |
| `open` | an approved task with no live session, not `progress-stalled`, not deferred | opened by the tail from `to-open.txt` — **no card, no answer needed** |
| `parked` | a row whose `defer_date` is still in the future, which would otherwise be `open` or `approve` | nothing — no card, no open, no message; one `parked: <name> — deferred until <date>` line in the render |
| `decide` | a task at `hold`, `backlog` or `next`, or one parked at `ai_review` / `human_review` | the fleet tier decides — two-way: the round sets `status: in_progress` and opens it via `to-open.txt` (`.decide[]`); **no operator card** |
| `goal` | a goal page | one `SendMessage` to its own manager; **escalated to the Fleet Manager** when no manager is live — never an operator card |
| `drop blocker` | an `aborted` task | one `SendMessage` to the managers of the rows it holds; **escalated to the Fleet Manager** when none is live — never an operator card |
| `approval card` | a flagged task awaiting approval | nothing — `flagged-batch-card.md` owns it |
| `stalled` | a flagged blocker whose census reason is `progress-stalled` | nothing — the wrapper's stall card owns it |
| `check` | a name vault-api cannot resolve open, or an approved row still at `todo` | reported in the render; carded only after a second unresolved round |

⚠️ **`needs manager` assumes `require_manager_on_approve` is on.** That is a top-level
vault-cli setting (`pkg/config/config.go:26`), off by default and on for the vaults this fleet
drives; `vault-cli config list` does not expose it, so the round cannot read it and does not
guess at it. Where the flag is off the vault would have accepted the approval and the row is
escalated instead of carded — a false escalation, never a spent answer.

A blocker that is itself blocked is replaced by the end of its chain; a cycle is named in the
render with no action.

## Steps

`$P` is `${CLAUDE_PLUGIN_ROOT}/scripts`. ⚠️ **Run steps 0–4 as ONE Bash invocation** — they share
`$P`, `$STATE_DIR` and `$STEM`, and shell variables do not survive between separate calls.
Each `exit 0` below ends that invocation, i.e. this step, never the round.

0. **Act on every answered card — before anything else.**

   ```bash
   STATE_DIR="${XDG_STATE_HOME:-$HOME/.claude/state}/flagged-drive"
   mkdir -p "$STATE_DIR"
   claude-wrapper flagged-blockers act --state-dir "$STATE_DIR" --attention-ask "$P/attention-ask"
   ```

   Every card this step posted is stored as `<stem>.item` beside the plan it was posted from
   (`<stem>.plan.json`) — and for a per-row card that plan holds **one row**, so the answer can
   only ever be applied to the row it was asked about. `act` polls each card without a
   `<stem>.acted`. It runs first because it needs neither the census nor this round's classify:
   a census blip or an emptied blocker set must not hold an answer back.

   - `ANSWERED:` → `interpret` the answer (`poll` prints it as `<kind>: <value>`, e.g.
     `option: approve and open`). **Confirmed:** an `approve` row is approved with `vault-cli task
     approve --by operator` (no `--assignee`: vault-cli then keeps the task's current assignee)
     and, only if that succeeded, appended to `to-open.txt`; a `decide` row is set to `status
     in_progress` the same way and then appended. **Declined** (the card's own second option, or a
     negation) → nothing written. Both write `<stem>.acted`, so the card acts once.
     **Unmatched** (nothing recognised) → the stored card is removed, so the next round asks again.
   - `DECLINED:` / `HIDDEN` → `<stem>.acted`; the row is not re-asked, and nothing is written.
   - `FAILED: no such item` → `<stem>.acted` (`gone`); the card is no longer polled.
   - An open card, `NOT_OPERATOR_ANSWERED:` and an unreadable poll write nothing.
   - **An answered row is re-read before anything is written.** If it moved since the card was
     posted — already approved, now flagged, now at another phase, now live, its `hold`/`next`/
     `backlog` status gone, or no longer resolvable open — the answer is recorded as `stale` and
     nothing is written, because the state it asked about no longer exists. If the row cannot be
     read at all, nothing is written and no `.acted` is set, so the next round polls it again.

   ⚠️ **Only the row the card named is ever written.** A per-row card cannot approve, start or hand
   back any other row, whatever the answer says. This step never opens: the delegate holds no open
   path, and `/supervisor:open` is manager-tier — the round tail opens `to-open.txt`.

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
   claude-wrapper flagged-blockers classify --census /tmp/flagged-openable.json --out /tmp/flagged-plan.json \
     || { echo "flagged drive: classify failed — no card"; exit 0; }
   ```

   ⚠️ **Remove the old plan first and stop on a non-zero exit.** `classify` writes no plan when a
   read fails, so a plan left by an earlier round would otherwise be keyed and posted as this one's.

   It prints the round's own line — `flagged drive: R blocked row(s), U unclaimed blocker(s), E
   end-of-chain blocker(s), C cycle(s)` — where `U` counts the census's direct blockers nobody runs
   and `E` the distinct blockers the card lists after following chains. If `E` and `C` are both
   `0`, stop here. No card.

3. **Route every non-operator row, then dedup each operator row on its own.**

   ```bash
   claude-wrapper flagged-blockers card --plan /tmp/flagged-plan.json --part routing --state-dir "$STATE_DIR" > /tmp/flagged-routing.json
   claude-wrapper flagged-blockers card --plan /tmp/flagged-plan.json --part render --state-dir "$STATE_DIR"
   ```

   ⚠️ **`--state-dir` drops every open row already in `to-open.txt` or in the newest taken
   `to-open.txt.<UTC>` file when that file is no older than one round window (60 minutes)** — the
   rows the previous round's tail took to open. A row the round just opened is not listed again:
   its session can exit before the next classify, and re-listing it would reopen it every round.
   An older taken file is history and its rows are listed again, so a row whose session ended long
   ago is never hidden. Both the routing `.open[]` and the render's open count are filtered, and
   the dropped rows are counted in the render (`already opened: N row(s) opened last round, not
   listed`) — never dropped silently.

   The `render` part prints the round's one line — `flagged drive: N operator card(s), O open
   request(s), M message(s), F fallback card(s), C check row(s)` — followed by one line per `check`
   row, per `fallback` row (a `goal` / `drop blocker` with no live manager), per cycle and the
   `already opened:` line when any row was dropped.

   **Route from `routing.json`, in this order:**

   - `.open[]` — append each to `$STATE_DIR/to-open.txt` as `<vault>|<name>`. The round tail opens
     them. No card, and no answer needed: this is the standing spawn mandate.
   - `.decide[]` — a two-way `decide` row the fleet tier starts itself: `vault-cli --vault <vault> task set <name> status in_progress`, then append `<vault>|<name>` to `$STATE_DIR/to-open.txt`. **No operator card.** Undo: set the status back and close the session.
   - `.message[]` — one `mcp__supervisor__send_agent_message` per row, to **every** session in its
     `to[]`, naming the row, its action and what it frees. A `goal` row goes to that goal's own
     manager; a `drop blocker` row goes to the managers of the rows it holds, because they own the
     edge it asks them to remove. Read-only from the row's side: the message asks, it does not act.
   - `.fallback[]` — a `goal` / `drop blocker` row with **no live manager**, or a `needs manager`
     row whose own subjects all resolve none. Escalate it to the Fleet Manager: one
     `mcp__supervisor__send_agent_message` naming the row, its action and that no manager
     resolved it. ⚠️ **No operator card.** There is no answer the operator could give that this
     step can act on — the fleet manager is the one who can own or spawn the row — so a card
     here would be a click that changes nothing. Never fold these into one card either. For a
     `needs manager` row the card is worse than useless: `vault-cli task approve` refuses it
     under `require_manager_on_approve`, so the answer would be spent on a write that cannot land.
   - `.silent[]` — nothing. `stalled` is the wrapper's stall card, `approval card` is
     `flagged-batch-card.md`, and `parked` is not due yet (its one `parked:` render line is the
     whole mention).
   - `.render_only[]` — nothing on the first round; **carded on the second**. One marker per row,
     written on first sight, keyed on the row itself:

     ```bash
     claude-wrapper flagged-blockers card --plan /tmp/flagged-plan.json --part checks > /tmp/flagged-checks.txt
     # The marker is keyed on `vault|name` ONLY — never on the `why` text. The reason is a
     # classification detail that can change between rounds while the row is still unresolved,
     # and keying on it would reset the two-round count every time the wording moved.
     cut -d'|' -f1,2 /tmp/flagged-checks.txt > /tmp/flagged-check-keys.txt
     # Drop markers for rows that are no longer `check`, so a row that resolves and later returns
     # starts a fresh two-round count rather than carding on its first sight.
     if [ -d "$STATE_DIR" ]; then
       for m in "$STATE_DIR"/check-*.seen; do
         [ -e "$m" ] || continue
         grep -qxF "$(cat "$m")" /tmp/flagged-check-keys.txt || rm -f "$m"
       done
     fi
     while IFS='|' read -r vault name why; do
       [ -n "$name" ] || continue
       MARK="$STATE_DIR/check-$(printf '%s|%s' "$vault" "$name" | shasum -a 256 | cut -c1-16).seen"
       if [ -f "$MARK" ]; then
         OUT=$(attention-ask post --producer-kind manager \
           --dedup-key "flagged-check-row:$(printf '%s|%s' "$vault" "$name" | shasum -a 256 | cut -c1-16)" \
           --payload "$name — check: $why. This row has been unresolved for two rounds; read it by hand and resolve it." \
           --risk routine)
         printf '%s\n' "$OUT"
       else
         printf '%s|%s\n' "$vault" "$name" > "$MARK"
       fi
     done < /tmp/flagged-checks.txt
     ```

     ⚠️ **`IFS='|'`, never `for row in $(...)`.** A task name routinely contains spaces, and a
     word-split loop keys the marker on a fragment — marking one row while carding another. The
     `checks` part emits `vault|name|why` precisely so the name survives intact.
     ⚠️ The second-round card carries **no options**: a `check` row is "read it by hand", and
     offering a choice would be inventing one. It is a message card, answered by doing the work.

   ⚠️ **Dedup is per row, not per set.** Each operator card carries its own `dedup_key`
   (`flagged-row-card:<hash>`), so an unchanged row re-posts nothing while its card is open, and a
   row whose card was answered is asked again only if it is still a blocker. There is no set key
   and no set file: a changed set no longer re-asks every row.

4. **Post ONE card per `approve` row.**

   ```bash
   claude-wrapper flagged-blockers card --plan /tmp/flagged-plan.json --part rowcards > /tmp/flagged-rowcards.jsonl
   while IFS= read -r row; do
     # ONE interpreter per row, not six: every field the loop needs — key, liveness ref,
     # recommendation, payload, the stored one-row plan and the option labels — comes back in a
     # single NUL-separated read.
     # ⚠️ Read into named variables, never an indexed array: this step runs under bash AND under
     # zsh (a manager session's Bash tool is zsh on macOS), and zsh indexes arrays from 1 while
     # bash indexes from 0 — `${F[0]}` silently reads the wrong field in one of them. `read -d ''`
     # and `OPT+=(...)` behave identically in both.
     OPT=()
     {
       IFS= read -r -d '' KEY
       IFS= read -r -d '' LREF
       IFS= read -r -d '' REC
       IFS= read -r -d '' PAY
       IFS= read -r -d '' SUBJ
       IFS= read -r -d '' PLAN
       IFS= read -r -d '' NAME
       while IFS= read -r -d '' o; do OPT+=(--option "$o"); done
     } < <(printf '%s' "$row" | python3 -c '
import json, sys
r = json.load(sys.stdin)
fields = [r["dedup_key"], r["liveness_ref"], r["recommend"], r["payload"],
          r.get("subject_page", ""),
          json.dumps({"row_card": True, "blockers": [r]}), r["name"]] + list(r["options"])
sys.stdout.write("\0".join(fields) + "\0")')
     STEM="$STATE_DIR/$(printf '%s' "$KEY" | shasum -a 256 | cut -c1-16)"
     [ -f "$STEM.acted" ] && continue
     OUT=$(attention-ask post \
       --producer-kind manager \
       --dedup-key "$KEY" \
       --payload "$PAY" \
       "${OPT[@]}" --recommend "$REC" \
       ${LREF:+--liveness-ref "$LREF"} \
       ${SUBJ:+--subject-page "$SUBJ"} \
       --risk routine)
     printf '%s\n' "$OUT"
     ID=$(printf '%s\n' "$OUT" | sed -n 's/^ITEM_ID: //p')
     if [ -n "$ID" ]; then
       printf '%s\n' "$ID" > "$STEM.item"
       printf '%s' "$PLAN" > "$STEM.plan.json"
       claude-wrapper waiting-approval-state log --item-id "$ID" --row "$NAME"
     fi
   done < /tmp/flagged-rowcards.jsonl
   ```

   ⚠️ **The `log` line keeps the operator's answer when the two files do not.** Step 0 removes
   them after an answer it could not match, and the next card overwrites them after a dismissal;
   `manager-approval decide` refuses the row by the logged card. When it fails, print its error
   in the round.

   ⚠️ **Record the item id and its one-row plan together.** Step 0 matches the answer against the
   plan the card was posted from; a one-row plan cannot be renumbered by a later round, which is
   the whole reason the batch card's shared plan had to be frozen.

   ⚠️ **`--liveness-ref` names the blocked row's session, not the producer's.** It is passed only
   when a manager is live on the row this answer unblocks, so the board can say who it helps.

   ⚠️ **`--producer-kind manager`** — the card is the fleet's own ask, not a relay of a worker's
   question.

   ⚠️ **At most one spoken line per round.** The `render` part of step 3 is the whole notification
   budget: no per-card speech, no count repeated per row.
