# What a manager may recommend — its own subject's open items

A goal manager and a topic manager recommend **only** the work an open closing item of their
own subject needs (operator, 2026-12-24):

> "goal managers are only allowed to approve work that are needed to reach their success
> criteria or definition of done."

> "check what is needed to complete the success criteria or definition of done. If all
> success criteria and definition of done are reached, then suggest closing the goal."

> "if success criteria and definition of done are not completed but nothing can start it
> right now, we should find out when they could be started and set defer date."

The closing items are a goal's `# Success Criteria` and `# Definition of Done`, and a topic's
`# Success Criteria` and `# Completion Gate`. No other goal's items, no vault-wide list, and
no task that closes none of them.

## The three states

| State of the subject | The manager's next step |
|---|---|
| Every closing item is met | Recommend nothing. Close the subject, or suggest closing it. |
| An open item can move now (a task can start or is running, or no task covers it yet) | Recommend only the work that item needs, naming the item. |
| Open items remain, but nothing can start now | Find when the work can start and set `defer_date` on the subject. |

The decision has **one home**: `claude-wrapper manager-recommend decide --vault <vault>
--tier goal|topic --subject <name> --today <YYYY-MM-DD>`. It reads the subject page and its
tasks from the vault and prints `state` (`close` / `recommend` / `wait-operator` / `defer` /
`wait-blocked`), `open_items`, `recommend`, `defer` and `waiting`. A manager never re-derives
the state by hand and never recommends a task the decision did not return.

## No false defer

A subject with any of these gets **no** `defer_date`; the manager reports the wait instead:

- work that can start now — a task that is approved or flagged, not deferred to a future
  date, and not blocked by an open task;
- an open operator question — a task at `phase: todo` without an operator flag or approval,
  or a task whose `phase` is empty;
- a missing task — no task covers the item yet (file one; do not hide it behind a date);
- a task with an invalid `defer_date`;
- a blocked task whose blockers carry no future date.

A `defer_date` is written only when **every** open item waits on a known future date, and it
is the earliest date the work can start.

## Where the rule is read

- Both arms carry it inline in their Manager contract and point here: `commands/goal-loop.md`,
  `commands/topic-loop.md`.
- Both rounds run the step every tick: `commands/steps/manager-recommend.md` (goal router
  `commands/goal-drive.md`, topic router `commands/topic-drive.md`).
- `/unblock` repairs one subject, and `/unblock --all` every managed goal and topic; a goal
  or topic manager session uses it only on that manager's own subject.
- What a manager may **approve** is a separate rule, owned by its own task and PR — not
  this one.
