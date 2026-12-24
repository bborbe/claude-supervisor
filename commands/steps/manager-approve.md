---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Approve the work this subject's criteria need

When: an unflagged `phase: todo` row, before row 5

A goal manager approves tasks, a topic manager goals and tasks, when the row closes a named open closing item of its own subject (operator, 2026-12-24). A row that is refused stays at `phase: todo` and rides the round's waiting-approval card as before.

**The decision has ONE home — `claude-wrapper manager-approval decide`.** It reads phase, flag, membership, the open items and the approval baseline from disk. Never re-derive its verdict, never approve a row it did not return, and never run `vault-cli … approve --by manager` anywhere else.

## 1. Decide

```bash
claude-wrapper manager-approval decide --vault-root "<vault root>" --tier <goal|topic> \
  --subject "$SUBJECT" --tasks-dir "<tasks_dir>" --goals-dir "<goals_dir>" --topics-dir "<topics_dir>" <<'PAYLOAD'
{"cap": {"live": 0, "soft": 0}, "candidates": [{"name": "", "kind": "task", "owner": "", "item": "", "door": "", "door_reason": "", "covered_by": ""}]}
PAYLOAD
```

⚠️ **The heredoc delimiter is QUOTED**: names and items are vault prose. Read `SUBJECT`, and every other name below, into a variable through a quoted heredoc too. The three directories come from `vault-cli config list --output json`.

- **`cap`** — `claude-wrapper worker-sessions --count` and `claude-wrapper worker-target`.
- **`candidates`** — ranked, most important first; an item approved for one row counts as covered for the next.
  - goal tier: the goal's unflagged `phase: todo` tasks, whoever filed them.
  - topic tier: declared goals at `phase: todo`, topic-direct tasks, and tasks of a declared goal this tier keeps (`claude-wrapper takeover-leg` answers `act`). Name that goal in `owner`. A goal with a live manager of its own approves its own tasks.
  - **`item`** — the closing item the row closes, copied verbatim from the owner's page: `# Success Criteria` or `# Definition of Done` on a goal, `# Success Criteria` or `# Completion Gate` on a topic. Take it from the row's own `— closes SC<n>` trace or its body; a row you cannot tie to an item gets `""` and is refused. Never pick the nearest-sounding one.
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
- **`confirm[]`** — criteria changed since the operator approved the subject, or it has no approval date. The operator confirms once per subject:
  1. Post ONE card per entry with `attention-ask post --producer-kind manager`, options `confirm` and `not now`, the payload naming the subject and every string in `items` verbatim. Dedup key: `criteria-confirm:<subject>:<first 12 characters of the sha256 of the items joined by newlines>`. Poll that key's card before posting; an open one is not posted again, and a `not now` is not asked again until the items change.
  2. On `ANSWERED: confirm`, run § 1 again. Only when `items` is still exactly the list on the card, write both fields on the subject:

     ```bash
     vault-cli --vault "<vault>" <goal|topic> set "$SUBJECT_NAME" criteria_confirmed_by operator
     vault-cli --vault "<vault>" <goal|topic> set "$SUBJECT_NAME" criteria_confirmed_at "$(date +%Y-%m-%dT%H:%M:%S%z)"
     ```

     A different list means the page moved after the card was posted: write nothing and post the new list. ⚠️ **Never write these fields without that answer** — they are the operator's record, and writing them yourself is approving your own criteria.
  3. The subject's rows are decided on the next tick, once the vault sync has committed the page.

⚠️ **Exit 2 means no decision.** Print the stderr line and approve nothing this tick.
