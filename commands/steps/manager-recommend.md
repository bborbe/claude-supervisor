---
# Read by the router, never invoked — without this key Claude Code
# registers this file as /<plugin>:steps:<name>.
user-invocable: false
---

# Recommend scope

When: every tick

A goal or topic manager recommends only the work an open closing item of its own subject
needs: a goal's `# Success Criteria` + `# Definition of Done`, a topic's `# Success Criteria`
+ `# Completion Gate` (operator, 2026-12-24). The full rule is `docs/manager-recommend.md`.

**The decision has ONE home — `claude-wrapper manager-recommend decide`.** It reads the
subject page and its tasks from the vault. Never re-derive the state by hand, and never
recommend a task it did not return.

## 1. Decide

```bash
claude-wrapper manager-recommend decide --vault "<vault>" --tier <goal|topic> \
  --subject "$SUBJECT" --today "$(date +%F)"
```

⚠️ **Read `SUBJECT` into a variable through a quoted heredoc** — it is vault prose. Exit 2
means no decision — an unknown subject, a page with no closing sections, or an unreadable
vault all exit 2: print the stderr line and recommend nothing this tick.

## 2. Act on the state

- **`close`** — every closing item is met. Recommend **no** task. If the round's closure row
  did not close the subject, report `close: <subject> — 0 open items; suggest closing`.
  When an operator asks what to do with the subject, the answer is "nothing to do — the goal
  is complete; suggest closing it".
- **`recommend`** — list **only** the `recommend[]` rows, each with its item and its task:
  `action: open-task` names the task that moves the item; `action: file-task` means no task
  covers the item yet — on the goal tier the round's plan-undriven row files it; on the
  topic tier the item is reported to the goal's own manager, or filed through the round's
  task-filing path, never hidden behind a `defer_date`. Items under `waiting[]` are
  reported as waiting, never offered as work.
- **`wait-operator`** — report the `waiting[]` rows (the operator question or the unapproved
  task). **Never set `defer_date`** — waiting on a decision is never hidden.
- **`wait-blocked`** — report the `waiting[]` rows. **Never set `defer_date`** — no date is
  known.
- **`defer`** — every open item waits on a known future date. Set the subject's `defer_date`
  to `defer.date` (the earliest date the work can start), and only when the subject does not
  already carry it:

  ```bash
  vault-cli --vault "<vault>" <goal|topic> defer "$SUBJECT" "$DEFER_DATE"
  ```

  Report `defer: <subject> — <defer.date> — <defer.reason>`. Never set a date the decision
  did not return, and never set one in any state other than `defer`.

## 3. Outside a round — an operator question

When the operator asks a manager what to recommend or what to work on next, run § 1 for the
manager's own subject and answer from its output only. A vault-wide question ("every open
sc/dod") is not the manager's subject: report that the manager answers for its own subject,
and name the state it is in.
