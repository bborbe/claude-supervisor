---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Approve the work this subject's criteria need

When: an unflagged `phase: todo` row, before row 5

A goal manager approves tasks, a topic manager goals and tasks, when the row closes a named open closing item of its own subject (operator, 2026-12-24). A row that is refused stays at `phase: todo` and waits for the operator as before.

**The decision has ONE home — `claude-wrapper manager-approval decide`.** It reads phase, flag, membership, the open items and the approval baseline from the vault. Never re-derive its verdict, never approve a row it did not return, and never run `vault-cli … approve --by manager` anywhere else.

## 1. Decide

```bash
claude-wrapper manager-approval decide --vault "<vault>" --vault-root "<vault root>" \
  --tier <goal|topic> --subject "$SUBJECT" <<'PAYLOAD'
{"cap": {"live": 0, "soft": 0}, "candidates": [{"name": "", "kind": "task", "owner": "", "item": "", "door": "", "door_reason": "", "one_way_steps": [], "covered_by": "<answer below>"}]}
PAYLOAD
```

⚠️ **The heredoc delimiter is QUOTED**: names and items are vault prose. Read `SUBJECT`, and every other name below, into a variable through a quoted heredoc too.

- **`cap`** — `live` is `claude-wrapper worker-sessions --count` plus the approved rows still waiting to be opened, `soft` is `claude-wrapper worker-target`.
- **`candidates`** — ranked, most important first; an item approved for one row counts as covered for the next.
  - goal tier: the goal's unflagged `phase: todo` tasks, whoever filed them.
  - topic tier: declared goals at `phase: todo`, topic-direct tasks, and tasks of a declared goal this tier keeps (`claude-wrapper takeover-leg --vault "<vault root>" --tier topic --goal "<goal>"` answers `act`). Name that goal in `owner`. A goal with a live manager of its own approves its own tasks.
  - **`item`** — the closing item the row closes, copied verbatim from the owner's page, with the lines that belong to it below joined by spaces (a raw line break is not valid JSON): `# Success Criteria` or `# Definition of Done` on a goal, `# Success Criteria` or `# Completion Gate` on a topic. Take it from the row's own `— closes SC<n>` trace or its body; a row you cannot tie to an item gets `""` and is refused. Never pick the nearest-sounding one.
  - **`door`**, **`door_reason`** — classified as in `commands/steps/goal-plan-undriven.md` § 1, over everything the row will do. A production, irreversible or credential step makes the door `one-way-self-contained`, and `one_way_steps` then decides whether you may approve it. **One exception, for this decision only** (operator, 2026-12-24): a pull request to an existing repo of the operator's own, merged through that repo's normal review and checks, and the release that merge cuts by itself, does not make a row one-way, although the vault's checklist counts a release as publishing outward. Creating a repo or making it public, a push without review, a deploy, a restart, deleting data and a message to a person stay one-way.
  - **`one_way_steps`** — every production, irreversible or credential step of a `one-way-self-contained` task, each copied verbatim from its open `# Tasks` line. The approval covers the task; each of these steps still waits for an answer on its own card just before it runs (operator, 2026-12-29; `docs/attention-and-delegation.md` § 8). The decision checks that the page marks each one with a leading `production-touching`, and refuses the row as `one-way-step-not-marked` otherwise, also when the list is empty. ⚠️ **List every such step, marked or not** — the check sees only what you list, so a step you leave out is a risk nobody is asked about. Add a missing marker to the page first, then decide again. `unsure`, `one-way-wide` and a goal with a one-way step stay the operator's.
  - **`covered_by`** — the open task or goal, approved or running, that already covers the item, whoever approved it; or `""` after you looked. Leaving it out refuses the row.

## 2. Act on the answer

- **`approve[]`** — per row, record the reason first, so no approved row exists without one; `<type>` is the row's `kind`:

  ```bash
  vault-cli --vault "<vault>" <type> set "$NAME" approved_for "$APPROVED_FOR"
  vault-cli --vault "<vault>" <type> set "$NAME" approved_for_item "$APPROVED_FOR_ITEM"
  vault-cli --vault "<vault>" <type> approve "$NAME" --by manager
  ```

  A failed command stops that row: set both fields back to `""`, report it and go on with the next. Do not spawn here: the row reaches the drive leg like any approved row, and its readiness audit still applies.
- **`refused[]`** — print `<name> — <reason>` in the round's table. Every one stays the operator's. `item-changed-since-approval`: the item was reworded since the subject was approved. `subject-approval-not-recorded`: the subject has no approval to compare with. `operator-answered`: the operator already answered a card naming the row, and `card` is its id. `attention-ask poll` it: an answer that approves the row by name is acted on as `commands/steps/goal-gates.md` acts on `ANSWERED:`, any other turned it down. `operator-answer-unreadable`: a card naming the row cannot be read; report it, never treat it as unanswered. When the store no longer holds the card, only the operator's own approval moves the row.
- **`confirm[]`** — the subject's changed closing items (or a subject with no recorded approval) need the operator's one-time confirmation. Each entry carries the subject, its `kind`, the changed `items` verbatim, `hashes`, `key` (this kind, subject and exact list), `dedup_key`, `state`, `card`, `append` and `record`; `<kind>` and `$SUBJECT_NAME` below are the entry's `kind` and `subject` (the subject page title). The decision reads the stored card itself; **never poll it with `attention-ask poll`** — that prints `ANSWERED` for a manager's answer too, and only an operator answer counts. Act on `state`:
  - `confirmed` — the operator chose `confirm` on the card stored for this `key`. Write the record; the rows are decided on the next tick:

    ```bash
    vault-cli --vault "<vault>" <kind> set "$SUBJECT_NAME" criteria_confirmed_items "<record>"
    ```
  - `declined` — the operator chose another option, dismissed or hid the card. Record it so the same list is not asked again:

    ```bash
    vault-cli --vault "<vault>" <kind> set "$SUBJECT_NAME" criteria_declined_key "<key>"
    ```
  - `post` — no live card names this `key` (never posted, or the stored card expired or was answered by a manager). Post ONE card, then save its id at once:

    ```bash
    attention-ask post --producer-kind manager --dedup-key "<dedup_key>" \
      --payload "$PAYLOAD" --option confirm --option "not now" --recommend confirm
    vault-cli --vault "<vault>" <kind> set "$SUBJECT_NAME" criteria_confirm_card "<append><the ITEM_ID: it printed>"
    ```

    `append` is the value so far with this list's entry replaced by `<key>:<hashes>:` (any earlier entry for the same key is dropped, so a re-posted card is the one the next round reads); the item id goes at its end, giving `<key>:<hashes>:<item id>`. Other keys' entries are kept, so an earlier confirmation stays verified while this card is open. `$PAYLOAD` names the subject and every string in `items` verbatim; read it through a QUOTED heredoc (an item can carry a backtick or a `$(…)`). No `ITEM_ID:` line → save nothing and report the output.
  - `waiting` — the card for this `key` is still open; write nothing.

  A confirmation is by content, never by time: `record` holds item hashes and keeps the earlier confirmations that still match an item, so never write `hashes` alone. The decision re-checks every written hash against the card the operator answered (the stored entry's hashes must hash to its key, and the card's dedup key must name that key with an operator `confirm` answer), so a hand-written `criteria_confirmed_items` confirms nothing. ⚠️ **Never write `criteria_confirmed_items` without the card's operator answer** — that is approving your own criteria. A changed list has a new `key` and is asked once more.

⚠️ **Exit 2 means no decision.** Print the stderr line and approve nothing this tick.
