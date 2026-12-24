---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Approve the work this subject's criteria need

When: an unflagged `phase: todo` row, before row 5

A goal manager approves tasks, a topic manager goals and tasks, when the row closes a named open closing item of its own subject (operator, 2026-12-24). A row that is refused stays at `phase: todo` and rides the round's waiting-approval card as before.

**The decision has ONE home — `claude-wrapper manager-approval decide`.** It reads phase, flag, membership, the open items and the approval baseline from the vault. Never re-derive its verdict, never approve a row it did not return, and never run `vault-cli … approve --by manager` anywhere else.

## 1. Decide

```bash
claude-wrapper manager-approval decide --vault "<vault>" --vault-root "<vault root>" \
  --tier <goal|topic> --subject "$SUBJECT" <<'PAYLOAD'
{"cap": {"live": 0, "soft": 0}, "candidates": [{"name": "", "kind": "task", "owner": "", "item": "", "door": "", "door_reason": "", "covered_by": "<answer below>"}]}
PAYLOAD
```

⚠️ **The heredoc delimiter is QUOTED**: names and items are vault prose. Read `SUBJECT`, and every other name below, into a variable through a quoted heredoc too.

- **`cap`** — `claude-wrapper worker-sessions --count` and `claude-wrapper worker-target`.
- **`candidates`** — ranked, most important first; an item approved for one row counts as covered for the next.
  - goal tier: the goal's unflagged `phase: todo` tasks, whoever filed them.
  - topic tier: declared goals at `phase: todo`, topic-direct tasks, and tasks of a declared goal this tier keeps (`claude-wrapper takeover-leg` answers `act`). Name that goal in `owner`. A goal with a live manager of its own approves its own tasks.
  - **Leave out a row the operator already answered without approving it**: `attention-ask poll` on the waiting-approval card (`claude-wrapper waiting-approval-state read --topic "$SUBJECT"`, `card_item_id`) prints `DECLINED:`, `HIDDEN`, or an `ANSWERED:` that does not name the row. Report it as `<name> — declined by the operator`; the decision cannot see it. A row on a still-open card stays a candidate, and once approved it is off the next card.
  - **`item`** — the closing item the row closes, copied verbatim from the owner's page, with the lines that belong to it below: `# Success Criteria` or `# Definition of Done` on a goal, `# Success Criteria` or `# Completion Gate` on a topic. Take it from the row's own `— closes SC<n>` trace or its body; a row you cannot tie to an item gets `""` and is refused. Never pick the nearest-sounding one.
  - **`door`**, **`door_reason`** — classified as in `commands/steps/goal-plan-undriven.md` § 1, over everything the row will do. A production, irreversible or credential step makes the whole row one-way.
  - **`covered_by`** — the running task that already covers the item, or `""` after you looked. Leaving it out refuses the row.

## 2. Act on the answer

- **`approve[]`** — per row, record the reason first, so no approved row exists without one; `<type>` is the row's `kind`:

  ```bash
  vault-cli --vault "<vault>" <type> set "$NAME" approved_for "$APPROVED_FOR"
  vault-cli --vault "<vault>" <type> set "$NAME" approved_for_item "$APPROVED_FOR_ITEM"
  vault-cli --vault "<vault>" <type> approve "$NAME" --by manager
  ```

  A failed command stops that row; report it and go on with the next. Do not spawn here: the row reaches the drive leg like any approved row, and its readiness audit still applies.
- **`refused[]`** — print `<name> — <reason>` in the round's table.
- **`confirm[]`** — criteria changed since the operator approved the subject, or it has no approval date. The operator confirms once per changed list. Each entry carries the subject, its `kind`, the changed `items`, their `hashes`, `key` (names exactly this list) and `record` (the complete value to write). Per entry, in this order:
  1. **Already declined** — `vault-cli --vault "<vault>" <kind> get "$SUBJECT_NAME" criteria_declined_key` equals `key`: stop.
  2. **Read the answer before you post.** `criteria_confirm_card` on the subject holds `<key>:<item id>` of the last card. When its key is this entry's `key`, run `attention-ask poll "<item id>"`, act on the first line that matches, and never post again for this `key`:
     - `ANSWERED: option: confirm` — the key proves the card showed exactly these items. Write `record`; the rows are decided on the next tick:

       ```bash
       vault-cli --vault "<vault>" <kind> set "$SUBJECT_NAME" criteria_confirmed_items "<record>"
       ```
     - `ANSWERED: option: not now`, `DECLINED:` or `HIDDEN` — `vault-cli --vault "<vault>" <kind> set "$SUBJECT_NAME" criteria_declined_key "<key>"`. A changed list has a new key and is asked once more.
     - anything else (`OPEN`, `NOT_OPERATOR_ANSWERED:`, an error) — still waiting, write nothing.
  3. **No card for this `key`** — post ONE, then save its id at once. The store suppresses a repeat only while a card is open, so an unsaved id loses an answer given between two ticks:

     ```bash
     attention-ask post --producer-kind manager --dedup-key "criteria-confirm:<key>" \
       --payload "$PAYLOAD" --option confirm --option "not now" --recommend confirm
     vault-cli --vault "<vault>" <kind> set "$SUBJECT_NAME" criteria_confirm_card "<key>:<the ITEM_ID: it printed>"
     ```

     `$PAYLOAD` names the subject and every string in `items` verbatim; read it through a QUOTED heredoc, an item can carry a backtick or a `$(…)`. No `ITEM_ID:` line → save nothing and report the output.

  A confirmation is by content, never by time: `record` holds item hashes, and keeps the earlier confirmations that still match an item, so never write `hashes` alone. ⚠️ **Never write `criteria_confirmed_items` without the card's answer** — that is approving your own criteria.

⚠️ **Exit 2 means no decision.** Print the stderr line and approve nothing this tick.
