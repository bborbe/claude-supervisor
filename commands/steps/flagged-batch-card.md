---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Flagged batch card

When: every tick — after the readings

One card per round for the flagged rows whose only missing action is the operator's approval.
Never approves.

⚠️ **Never approve.** No `vault-cli task approve`, no `approved_at` / `approved_by` write, no
`/supervisor:open` on a `phase: todo` row. The card asks; the operator's answer is the approval. A
`poll` here would make the fleet an approver, which is the boundary this step exists to hold.

⚠️ **This step reads the wrapper's census, not the vault.** `GET /api/1.0/openable`
(`pkg/openable.go`) runs the flagged tick's own decision, so the card cannot drift from the
classifier. A second reader of the flag/approval predicate would.

⚠️ **The approval population is the wrapper's `reason: awaiting-approval` token**, with
`decision == "open"` AND `phase == "todo"` kept as the fallback for a wrapper older than v0.78.0.
The tick would open such a row, but `commands/open.md` § P2 (approval) refuses it downstream, so
the approval is the only thing in its way. The token shipped in claude-wrapper v0.78.0
(`pkg/flagged_states.go`), so the token is the primary selector and the `phase` form only covers
an older daemon.

1. **Read the census.**

   ```bash
   WRAPPER="${SUPERVISOR_WRAPPER_URL:-http://127.0.0.1:18090}"
   curl -fsS "$WRAPPER/api/1.0/openable" -o /tmp/flagged-openable.json
   ```

   ⚠️ **An empty body or a non-zero exit means the wrapper is down.** Print
   `flagged card: census unreadable` and post nothing — a card built from an unreadable census
   names rows nobody checked.

2. **Select the approval rows.**

   ```bash
   jq -r '.rows[]
     | select(.reason=="awaiting-approval" or (.decision=="open" and .phase=="todo"))
     | "\(.vault)|\(.kind)|\(.name)"' \
     /tmp/flagged-openable.json | sort -u > /tmp/flagged-approval-rows.txt
   ```

   ⚠️ **The wrapper's own token is the primary selector.** Since claude-wrapper v0.78.0 the census
   reports a `phase: todo` row as `held` + `reason: awaiting-approval` (`pkg/flagged_states.go`),
   so a selection on `decision == "open"` alone selects **nothing** — measured 2026-11-29: 49 census
   rows, 1 `awaiting-approval`, 0 open-with-`phase: todo`. The `or` arm keeps an older wrapper
   working, where such a row still reads `open`.
   ⚠️ **`jq`, never a Python one-liner** — the fleet side stays script-free. ⚠️ **A `held` row is
   not this card's unless its reason is `awaiting-approval`** — every other hold is named by its own
   `reason` and `waiting_on`, and carding it would put a question the fleet already answered in
   front of the operator.

3. **Dedup by the set, not the row.** The key is a hash of the sorted row list, so an unchanged
   set re-posts nothing and one new row changes the key exactly once.

   ```bash
   KEY="flagged-approval-batch:$(shasum -a 256 /tmp/flagged-approval-rows.txt | cut -c1-16)"
   ```

   ⚠️ **A per-row key cannot express a batch** — one card carries one dedup key, so the set is the
   unit. A row already in an **open** batch produces no second card.
   ⚠️ **Suppression is open-scoped** (`attention-card-lookup.py:6-8`): the key suppresses a second
   card only while the batch is open. Once the operator answers, the same key writes a new row —
   which is correct here: an approved row leaves the census, so the set shrinks and the next round
   posts a new key; a dismissed batch re-asks, because the ask was never answered.

4. **Print the count before posting** — the round's own line, so a quiet round and a failed read
   never render the same.

   ```bash
   printf 'flagged card: %s approval row(s)\n' "$(wc -l < /tmp/flagged-approval-rows.txt | tr -d ' ')"
   ```

   If the count is `0`, stop here. No card.

5. **Consume the previous answer before posting.** An answered batch must not be re-asked:
   store the posted item id against the set key, and on a later round poll it. An `ANSWERED`
   result means the operator has already decided this exact set — print it and stop the step.
   ⚠️ **A `poll` here is a READ, never an approval** — it consumes the answer, it does not act
   on it; opening the row stays `commands/open.md`'s job.

   ```bash
   STATE_DIR="${XDG_STATE_HOME:-$HOME/.claude/state}/flagged-batch"
   mkdir -p "$STATE_DIR"
   ITEM_FILE="$STATE_DIR/$(printf '%s' "$KEY" | shasum -a 256 | cut -c1-16).item"
   if [ -f "$ITEM_FILE" ] && \
      attention-ask poll "$(cat "$ITEM_FILE")" 2>/dev/null | grep -q '^ANSWERED:'; then
     printf 'flagged card: set already answered (%s)\n' "$(cat "$ITEM_FILE")"
     exit 0
   fi
   ```

   ⚠️ **Match `^ANSWERED:` with the colon.** `poll` prints `ANSWERED_BY:` / `ANSWERED_CLIENT:` /
   `ANSWERED_AT:` lines under an accepted answer, so a bare `^ANSWERED` also matches them — but
   more importantly the loose form reads a `DECLINED` / `HIDDEN` / `NOT_OPERATOR_ANSWERED:` result
   as an answer and silently never re-asks. Only the `ANSWERED:` terminal releases the gate
   (the attention-ask terminal tokens); every other terminal leaves it un-released.

   ⚠️ **The key is the SET, so an approval that opens a row shrinks the set and mints a new key**
   — the next round cards whatever is left. A dismissed or declined batch keeps its key and
   **is re-asked** on the next round: a dismissal is not an answer, so the gate stays open and
   the open-scoped dedup no longer suppresses it.

6. **Post ONE card.**

   ```bash
   TASK_ARGS=()
   while IFS= read -r title; do
     TASK_ARGS+=(--task "$title")
   done < <(cut -d'|' -f3 /tmp/flagged-approval-rows.txt)

   OUT=$(attention-ask post-batch \
     --producer-kind manager \
     --dedup-key "$KEY" \
     "${TASK_ARGS[@]}" \
     --context 'Flagged rows waiting only on your approval. Approving opens each one; the fleet will not approve them for you.' \
     --risk routine)
   printf '%s\n' "$OUT"
   printf '%s\n' "$OUT" | sed -n 's/^ITEM_ID: //p' > "$ITEM_FILE"
   [ -s "$ITEM_FILE" ] && claude-wrapper waiting-approval-state log \
     --item-id "$(cat "$ITEM_FILE")" "${TASK_ARGS[@]/#--task/--row}"
   ```

   ⚠️ **The `log` line is what keeps a "no" standing**: `manager-approval decide` refuses a row
   on any answered card it finds there, and this card's item file names no rows. When it fails, print its error in the round.

   ⚠️ **Record the item id** — it is what the next round polls in step 5. Without it the batch has
   no answer to consume and re-posts every round.

   ⚠️ **One `--task` per row — it is `action="append"`, not a list argument.** Passing the rows
   joined by newlines as a single `--task` builds one entry containing every name, which breaks
   `post-batch`'s count and numbering; the loop above is the contract.
   ⚠️ **Name every row in its own words** — `cut -f3` keeps the page title; never summarise a
   name away. ⚠️ **`--producer-kind manager`, and no `--liveness-ref` override** — the batch is the
   fleet's own ask, not a relay of a worker's question, so the default `owner:<this session>` is
   correct.
