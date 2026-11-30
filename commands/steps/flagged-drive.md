---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Flagged drive — the blocked rows

When: every tick — after the flagged batch card

One card per round naming the open blockers that gate the flagged rows the census reports as
`blocked`. Never approves, never opens a session, never writes a vault field.

⚠️ **Never clear a `blocked_by` here.** The census already drops a blocker the index reports
`completed` (`openBlockersOf`, `pkg/flagged_rows_vaultapi.go:245` in `bborbe/claude-wrapper`), so a
row reads `reason: blocked` only while a blocker is genuinely open. A step that also wrote the field
would be a second reader of the same predicate, and it would race `vault-cli` and git-ai-sync.

⚠️ **This step reads the wrapper's census, not the vault.** `GET /api/1.0/openable`
(`pkg/openable.go`) runs the flagged tick's own decision, so the card cannot drift from the
classifier. A second reader of the blocker predicate would.

⚠️ **A `blocked` row is the only population.** Every other hold — `not-absent`, `deferred`,
`progress-stalled`, `parked-until`, `foreign-vault`, `awaiting-approval` — is already named by its
own reason and its own `waiting_on`, and carding it would put a question the fleet already answered
in front of the operator. The approval population belongs to `flagged-batch-card.md`; this step
never touches it.

⚠️ **A blocker somebody is already working is not escalated.** A blocker that appears in the same
census with a live session (`reason: not-absent`) is being driven by its own worker; carding it
would ask the operator to chase work that is already in flight. The selector drops those.

1. **Read the census.**

   ```bash
   WRAPPER="${SUPERVISOR_WRAPPER_URL:-http://127.0.0.1:18090}"
   curl -fsS "$WRAPPER/api/1.0/openable" -o /tmp/flagged-openable.json
   ```

   ⚠️ **An empty body or a non-zero exit means the wrapper is down.** Print
   `flagged drive: census unreadable` and post nothing — a card built from an unreadable census
   names blockers nobody checked.

2. **Select the blocked rows and their unclaimed blockers.**

   ```bash
   jq -r '
     ([.rows[] | select(.reason=="not-absent") | .name] | unique) as $live
     | .rows[]
     | select(.reason=="blocked")
     | . as $r
     | ($r.waiting_on.blockers // [])[]
     | gsub("^\\[\\[|\\]\\]$"; "")
     | select(. as $b | ($live | index($b)) == null)
     | "\($r.vault)|\($r.kind)|\($r.name)|\(.)"
   ' /tmp/flagged-openable.json | sort -u > /tmp/flagged-blocked-rows.txt
   ```

   Each line is `vault|kind|blocked-row|blocker`.

   ⚠️ **`jq`, never a Python one-liner** — the fleet side stays script-free.
   ⚠️ **A blocker is a wikilink** (`[[Name]]`) in the census; the `gsub` strips the brackets so the
   name matches a task title. Never strip it from the card's own prose — the operator reads the name,
   not the markup.
   ⚠️ **A blocked row with no parseable blocker is reported, not carded.** Print
   `flagged drive: N blocked row(s) with no named blocker` so a census that lost its `waiting_on`
   cannot look like a quiet round.

3. **Dedup by the set, not the row.** The key is a hash of the sorted row list, so an unchanged set
   re-posts nothing and one new blocker changes the key exactly once.

   ```bash
   KEY="flagged-blocked-batch:$(shasum -a 256 /tmp/flagged-blocked-rows.txt | cut -c1-16)"
   ```

   ⚠️ **Suppression is open-scoped** (`attention-card-lookup.py:6-8`): the key suppresses a second
   card only while the batch is open. Once the operator answers, the same key writes a new row —
   correct here: a resolved blocker leaves the census, the set shrinks, and the next round posts a
   new key. A dismissed batch re-asks, because the ask was never answered.

4. **Print the count before posting** — the round's own line, so a quiet round and a failed read
   never render the same.

   ```bash
   printf 'flagged drive: %s blocked row(s), %s unclaimed blocker(s)\n' \
     "$(cut -d'|' -f3 /tmp/flagged-blocked-rows.txt | sort -u | wc -l | tr -d ' ')" \
     "$(cut -d'|' -f4 /tmp/flagged-blocked-rows.txt | sort -u | wc -l | tr -d ' ')"
   ```

   If the count is `0`, stop here. No card.

5. **Consume the previous answer before posting.** An answered batch must not be re-asked: store the
   posted item id against the set key, and on a later round poll it. An `ANSWERED` result means the
   operator has already decided this exact set — print it and stop the step.

   ```bash
   STATE_DIR="${XDG_STATE_HOME:-$HOME/.claude/state}/flagged-drive"
   mkdir -p "$STATE_DIR"
   ITEM_FILE="$STATE_DIR/$(printf '%s' "$KEY" | shasum -a 256 | cut -c1-16).item"
   if [ -f "$ITEM_FILE" ] && \
      python3 "$P/attention-ask.py" poll "$(cat "$ITEM_FILE")" 2>/dev/null | grep -q '^ANSWERED:'; then
     printf 'flagged drive: set already answered (%s)\n' "$(cat "$ITEM_FILE")"
     exit 0
   fi
   ```

   ⚠️ **Match `^ANSWERED:` with the colon.** `poll` prints `ANSWERED_BY:` / `ANSWERED_CLIENT:` /
   `ANSWERED_AT:` lines under an accepted answer, so a bare `^ANSWERED` also matches them — but more
   importantly the loose form reads a `DECLINED` / `HIDDEN` / `NOT_OPERATOR_ANSWERED:` result as an
   answer and silently never re-asks. Only the `ANSWERED:` terminal releases the gate.

   ⚠️ **A `poll` here is a READ, never an approval** — it consumes the answer, it does not act on it.

6. **Post ONE card naming the unclaimed blockers.**

   ```bash
   TASK_ARGS=()
   while IFS= read -r b; do
     TASK_ARGS+=(--task "$b")
   done < <(cut -d'|' -f4 /tmp/flagged-blocked-rows.txt | sort -u)

   ROWS=$(cut -d'|' -f3 /tmp/flagged-blocked-rows.txt | sort -u | wc -l | tr -d ' ')
   OUT=$(python3 "$P/attention-ask.py" post-batch \
     --producer-kind manager \
     --dedup-key "$KEY" \
     "${TASK_ARGS[@]}" \
     --context "Flagged rows gated by a blocker nobody is working — ${ROWS} row(s) waiting. Clearing the blocker lets the tick open them; the fleet will not clear a blocker for you." \
     --risk routine)
   printf '%s\n' "$OUT"
   printf '%s\n' "$OUT" | sed -n 's/^ITEM_ID: //p' > "$ITEM_FILE"
   ```

   ⚠️ **Record the item id** — it is what the next round polls in step 5. Without it the batch has no
   answer to consume and re-posts every round.

   ⚠️ **One `--task` per blocker — it is `action="append"`, not a list argument.** Passing the
   blockers joined by newlines as a single `--task` builds one entry containing every name, which
   breaks `post-batch`'s count and numbering; the loop above is the contract (`attention-ask.py:1531`).
   ⚠️ **Name every blocker in its own words** — the operator acts on the blocker, so a summarised
   name is a name they cannot find. ⚠️ **`--producer-kind manager`, and no `--liveness-ref`
   override** — the batch is the fleet's own ask, not a relay of a worker's question.
