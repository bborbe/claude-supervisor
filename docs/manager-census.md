# The manager census

`GET /api/1.0/managers` and the MCP tool `manager_census` answer one question about every live
manager session: which lifecycle bucket is it in. Each manager gets exactly one bucket, the
sentence that explains it, and the task counts it was decided from.

The census reads. It writes no state, wakes no session, types into no pane and closes nothing.
The code is `pkg/managerfleet`; both faces serve the same value, so they return the same JSON.

## Which sessions are rows

A row is a **live manager with a subject page**:

- the session is in Claude Code's session registry (`~/.claude/sessions`) and its pid is running;
- the session wrote a manager registration, `<worker-manager dir>/<session>.json`, with the
  fields `subject`, `branch` and `vault`;
- `branch` is `goal` or `topic`.

The fleet manager (`branch: fleet`) has no subject page and a `task` registration belongs to a
worker, so neither is a row. A session with no registration is a worker or a hand-opened tab and
is skipped. A session listed under two registry entries is one row.

A registration that exists and cannot be parsed is still a row — `UNRESOLVED`, with an empty
`kind`. Its tier is unknown, so it cannot be filtered out, and an invisible manager is the worse
error.

## Response

```json
{
  "generated_at": "2026-11-29T12:00:00+01:00",
  "managers": [
    {
      "session_id": "11111111-1111-4111-8111-111111111111",
      "name": "Ship It Goal Manager",
      "kind": "goal",
      "subject": "Ship It",
      "vault": "private-personal",
      "bucket": "WORKING",
      "reason": "1 live worker, 2 runnable tasks",
      "counts": {"runnable": 2, "operator": 0, "external": 1, "terminal": 4, "live_workers": 1, "parked_workers": 0}
    }
  ],
  "counts": {"working": 1, "wait_operator": 0, "wait_external": 0, "ready_close": 0, "unresolved": 0}
}
```

| Field | Meaning |
|---|---|
| `generated_at` | the instant the census read the clock, RFC3339; every row is classified at this one instant |
| `managers` | one row per live manager, sorted by `subject`, then `session_id`; `[]` when there are none |
| `session_id` | the manager's session id |
| `name` | the name the session registered under — its tab title |
| `kind` | `goal` or `topic`; empty only when the registration is unreadable |
| `subject` | the page name the registration names |
| `vault` | the registration's vault, folded to the live vault's name (a path, another case or a retired name all fold) |
| `bucket` | `WORKING` · `WAIT-OPERATOR` · `WAIT-EXTERNAL` · `READY-CLOSE` · `UNRESOLVED` |
| `reason` | one short sentence saying why the row is in its bucket |
| `counts` (row) | the manager's tracked tasks per class — `runnable`, `operator`, `external`, `terminal` — plus `live_workers` and `parked_workers` |
| `counts` (top) | how many managers each bucket holds |

Errors use the `{"error": {"code", "message"}}` shape. A method other than `GET` is `405`. A
failure of a source the whole census stands on — the session registry, the state directories —
is `500`, never an empty list: an empty list would read as "no managers".

## Bucket rules

`BucketFor` is a pure function of facts already read. The first rule that matches wins.

| # | Bucket | When |
|---|---|---|
| 1 | `UNRESOLVED` | an input could not be read |
| 2 | `READY-CLOSE` | the subject page's own `status` is `completed` or `aborted` |
| 3 | `WAIT-OPERATOR` | a stand-down marker exists **and** at least one task is runnable |
| 4 | `WORKING` | at least one live worker under the subject, **or** at least one runnable task |
| 5 | `WAIT-OPERATOR` | nothing runnable, and at least one task waits on the operator |
| 6 | `WAIT-EXTERNAL` | nothing runnable, and nothing waits on the operator |

Notes on the rules:

- **`UNRESOLVED` is checked first.** With an unread input every other rule would be answering
  from a guess. That includes rule 2: a page that says `completed` over a tasks directory that
  cannot be listed is `UNRESOLVED`, not `READY-CLOSE`.
- **Rule 3 needs both halves.** A stand-down marker over runnable work is a deliberate stop that
  only the operator releases. A marker with nothing runnable falls through to rules 4–6 and is
  bucketed by what its tasks say.
- **A live worker counts whatever its row's class is.** A worker still live on a finished or
  held task is a session the manager has to deal with, so the manager is `WORKING`.
- **Rule 6 is the remainder.** It covers a subject whose open tasks are all deferred, blocked,
  held or in the backlog, and also a subject with no open task at all. The `reason` tells the
  two apart (`all 3 open tasks are deferred, blocked or held` · `no open task: all 5 are done and
  the goal page is not` · `no tracked tasks`).
- **A drained subject is a wait row on purpose.** A subject with no open task whose page is not
  `completed` or `aborted` is `WAIT-EXTERNAL`, not `WORKING`. Reading it as `WORKING` would hide
  an idle manager for good; as a wait row it is driven, and the drive is where the goal gets
  completed or its next tasks get filed.
- **A parked worker decides no bucket.** Rule 4 reads `live_workers` only. `parked_workers` is
  reported beside it and changes no verdict.

`UNRESOLVED` reasons name the read that failed: an unreadable registration, a registration with
no subject, a vault that is not configured or has no readable directory, a vault whose
`25 Tasks/` cannot be listed, a subject that does not resolve to a page, a subject registered
under one tier whose page is the other, an unreadable subject page or stand-down marker, and a
tracked set that could not be prepared.

## Task classes

A manager's tracked tasks are the sweep gate's tracked set for its subject, resolved and
enriched by the gate's own pipeline (`sweepgate.PrepareShared`). The census re-derives no task
rule: it takes the bucket key `sweepgate.Bucket` returns for each task and folds it into one of
four classes.

| Sweep-gate key | Class | Why |
|---|---|---|
| `progressing` | runnable | an agent is on it, or it is in progress with nobody on it |
| `ready` | runnable | approved and not started |
| `problem` | runnable | a stalled worker is the manager's to nudge, respawn or escalate |
| `unregistered` | runnable | a live worker parked on a gate nobody registered — the manager has to go and look |
| `other` | runnable | a status or phase the sweep gate itself could not place |
| `waiting` | operator | a raised review gate (`phase: human_review`) |
| `approval` | operator | `phase: todo` without the operator's flag — the approval boundary |
| `yours` | operator | a `role: human` task: the operator's own work |
| `external` | external | a stopped worker with a machine-watched wait |
| `declared` | external | a wait the task page declares (`declared_wait`) |
| `hold` | external | `status: hold` — parked, with no ask outstanding |
| `backlog` | external | `status: backlog` |
| `upstream` | external | an unmet `blocked_by` |
| `done` | terminal | `status: completed` or `aborted` |

Overlays and narrowed keys, applied in this order after the key is read:

1. A **terminal** row stays terminal.
2. A row whose session is in the **hold store** is external, whatever its key — the sweep gate
   renders it `HELD` the same way.
3. A row the sweep gate renders **deferred** (a future `defer_date`) is external. The gate does
   not defer a `done`, `hold`, `backlog` or `waiting` row, and neither does the census: a raised
   review is never hidden by a defer date.
4. **`waiting` carries two facts.** A raised review is the operator's. A *parked worker* — a
   live session sitting on an open gate — also reads `waiting`, and its gate may be its
   manager's to answer, so it is **runnable**.
5. **`yours` carries two facts.** `role: human` is the operator's. `role: manager` is a
   manager's own work, so it is **runnable**.

Two consequences worth knowing:

- **A completed blocker no longer blocks.** `upstream` comes from the gate's
  `ApplyBlockedUpstream`, which counts a blocker as unmet until it is `completed`. A task whose
  blockers are all completed reads `ready` and is runnable.
- **Only a not-yet-started task reads `upstream`.** The sweep gate applies the blocker to the
  offer arm (`status: next`, or `in_progress` with `phase: planning`). A task already in
  `phase: execution` with an unmet `blocked_by` keeps the key `progressing` and is runnable here.

`live_workers` counts the tracked tasks whose liveness reads `live`, of any class.
`parked_workers` counts the tracked tasks whose liveness reads `parked` — a session that is
alive and sitting on an open gate — also of any class. The two never overlap: a task's liveness
is one of `live`, `parked` or `none`.

Only `live_workers` enters a bucket rule. A parked worker reaches the bucket through its task's
class instead: runnable when its gate may be the manager's (point 4), the operator's when the
task is in `phase: human_review`. `parked_workers` is a fact for a consumer: a parked worker is
still a session, so a manager's workers are all closed only when
`live_workers + parked_workers == 0`.

## The census fails toward WORKING

A consumer that parks or closes managers acts on the buckets that are **not** `WORKING`. So the
safe misreading of anything uncertain is "there is still work":

- a bucket key this page does not list is **runnable**;
- a task class the reduction does not know is counted as **runnable**;
- both narrowed keys narrow toward **runnable**.

A key added to the sweep gate therefore cannot move a manager out of `WORKING` by accident. The
spec that restates the table above (`pkg/managerfleet/bucket_test.go`) fails until the new key is
placed deliberately, and a second spec checks this page's table against the code.

Failing toward `WORKING` is about uncertainty in a *classification*. An input that could not be
*read* is not classified at all: it is `UNRESOLVED`.

## Cost

One census lists and reads each vault's `25 Tasks/` **once**, however many managers that vault
holds. The sweep gate's per-subject pipeline reads it twice per subject (the tracked set and the
vault-wide blocker statuses), so the census prepares its subjects over one shared snapshot
(`sweepgate.SharedReads`): the task pages, the session registry, the attention feed, the hold
store and one listing of the transcript folders are each read once per census. Each manager adds
only small reads: its registration, its subject page, its stand-down marker, its cadence record
and its stored sweep state — and, for each tracked task that names a session, that session's
tool marker and a stat of its transcripts.

Measured 2026-11-29 on a vault of 14,034 task pages with 16 live managers tracking about 2,400
tasks: 3.5 s per census, 2.4 s of it the one task scan. The census is computed per request and
not cached.

## What the census does not do

- It does not wake, drive, park or close a manager, and it does not open or resume a session.
- It does not write a state file, a card or a ledger row.
- It does not report managers that are not live. A subject whose manager has exited has no row.
- It does not report a date-gated sleep. A `.sleeping` marker is not read; a sleeping manager is
  bucketed by its tasks.
- It does not classify tasks itself. A disagreement with the sweep gate's table about a task is
  a disagreement to settle in `pkg/sweepgate/bucket.go`.
- It does not see a task page it cannot open or that has no frontmatter — the same blind spot
  the sweep gate has. A vault whose `25 Tasks/` cannot be listed at all is `UNRESOLVED`.
- It does not exclude the manager's own session from `live_workers`. A task page that records
  the manager's session id reads as a live worker for as long as the manager runs.
- It does not filter by vault. Both stores it enumerates are global to the machine, so a daemon
  serving one vault family also lists the managers of the others; `vault` says which is which.
